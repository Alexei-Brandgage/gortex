package languages

import (
	"strings"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
	sitter "github.com/zzet/gortex/internal/parser/tsitter"
)

// csharpStringValueMetaKey is the node Meta key carrying the single
// string a C# field or property can hold, when its declaring type
// proves it holds only one. Interpolation holes are rendered `${expr}`,
// so a consumer can tell a template hole from literal text.
//
// The HTTP contract extractor reads it to resolve a URL argument that
// names a member declared in another file
// (`new UnityWebRequest(config.StatusUrl)`), the way the constant
// store resolves a const identifier. Unlike a Java field's Meta["value"]
// it is not the declared initializer: it is the one value written to the
// member anywhere in its type, which may be an assignment in a method.
const csharpStringValueMetaKey = "string_value"

// csharpMaxStringValueLen bounds a stamped value; URLs are far shorter.
const csharpMaxStringValueLen = 2048

// csharpMemberString tracks one field, auto-property or getter-backed
// property of a type while its writes are collected.
type csharpMemberString struct {
	decl     *sitter.Node // field_declaration or property_declaration
	eligible bool         // no outside writer can reach the storage
	writes   []*sitter.Node
	poisoned bool // a write that is not a plain `=` of one expression
	// For a property whose getter reads another member or returns a
	// literal: the member name it reads, or the literal it returns.
	getterMember  string
	getterLiteral *sitter.Node
	isGetterProp  bool
}

// stampCSharpMemberStringValues stamps csharpStringValueMetaKey on the
// field / property nodes whose value is a single, URL-shaped string
// literal or interpolated string, provable from the declaring type alone.
//
// The rules are deliberately conservative — when anything is uncertain
// the member is left unstamped rather than guessed:
//
//   - the type must not be `partial` (other parts may write the member);
//   - a field must be private (the C# default), `readonly` or `const`, and
//     carry no attribute: `[SerializeField]`, `[JsonProperty]` and the
//     like mean a serializer or an inspector writes it;
//   - an auto-property must have no public setter and no `init`
//     accessor, and carry no attribute;
//   - across the type's own code the member must be written exactly once
//     (initializer or `=` assignment to `X` / `this.X`), and that write
//     must be a string literal, verbatim string or interpolated string;
//   - any compound assignment, `ref`/`out` argument, write through
//     another instance, or a local / parameter sharing the member's name
//     disqualifies it;
//   - a getter-backed property (`=> _x`, `get => _x`, `get { return _x; }`)
//     takes the value of the member it reads, or the literal it returns;
//   - the value must contain a `/` (it reads as a URL or path).
func stampCSharpMemberStringValues(root *sitter.Node, src []byte, filePath string, result *parser.ExtractionResult) {
	if root == nil || result == nil {
		return
	}
	var byID map[string]*graph.Node
	walkNodes(root, func(n *sitter.Node) {
		switch n.Type() {
		case "class_declaration", "struct_declaration", "record_declaration":
		default:
			return
		}
		if csharpHasModifier(n, src, "partial") {
			return
		}
		body := n.ChildByFieldName("body")
		if body == nil {
			return
		}
		values := csharpTypeMemberStrings(body, src)
		if len(values) == 0 {
			return
		}
		if byID == nil {
			byID = make(map[string]*graph.Node, len(result.Nodes))
			for _, node := range result.Nodes {
				if node != nil && node.Language == "csharp" &&
					(node.Kind == graph.KindField || node.Kind == graph.KindConstant) {
					byID[node.ID] = node
				}
			}
		}
		for name, mv := range values {
			owner := csharpDirectMemberOwner(mv.decl, src, "class_declaration", "struct_declaration", "record_declaration")
			if owner.kind == "" {
				continue
			}
			node := byID[filePath+"::"+owner.name+"."+name]
			if node == nil {
				continue
			}
			if node.Meta == nil {
				node.Meta = map[string]any{}
			}
			node.Meta[csharpStringValueMetaKey] = mv.value
		}
	})
}

type csharpResolvedMember struct {
	decl  *sitter.Node
	value string
}

// csharpTypeMemberStrings returns, by member name, the provable single
// string value of each member declared directly in one type body.
func csharpTypeMemberStrings(body *sitter.Node, src []byte) map[string]csharpResolvedMember {
	members := map[string]*csharpMemberString{}
	for i := 0; i < int(body.NamedChildCount()); i++ {
		decl := body.NamedChild(i)
		if decl == nil {
			continue
		}
		switch decl.Type() {
		case "field_declaration":
			csharpCollectFieldMembers(decl, src, members)
		case "property_declaration":
			csharpCollectPropertyMember(decl, src, members)
		}
	}
	if len(members) == 0 {
		return nil
	}
	csharpCollectMemberWrites(body, src, members)

	out := map[string]csharpResolvedMember{}
	storageValue := func(name string) (string, bool) {
		mv := members[name]
		if mv == nil || mv.isGetterProp || !mv.eligible || mv.poisoned || len(mv.writes) != 1 {
			return "", false
		}
		return csharpStringLiteralValue(mv.writes[0], src)
	}
	for name, mv := range members {
		var (
			v  string
			ok bool
		)
		switch {
		case !mv.isGetterProp:
			v, ok = storageValue(name)
		case mv.getterLiteral != nil:
			v, ok = csharpStringLiteralValue(mv.getterLiteral, src)
		case mv.getterMember != "" && mv.getterMember != name:
			v, ok = storageValue(mv.getterMember)
		}
		if !ok || !strings.Contains(v, "/") || len(v) > csharpMaxStringValueLen {
			continue
		}
		out[name] = csharpResolvedMember{decl: mv.decl, value: v}
	}
	return out
}

// csharpCollectFieldMembers registers each declarator of a field
// declaration, recording its initializer as a write.
func csharpCollectFieldMembers(decl *sitter.Node, src []byte, members map[string]*csharpMemberString) {
	eligible := !csharpHasAttribute(decl) &&
		(csharpHasModifier(decl, src, "const") || csharpHasModifier(decl, src, "readonly") || csharpIsPrivateMember(decl, src))
	vd := findChildOfTypeShallow(decl, "variable_declaration")
	if vd == nil {
		return
	}
	for i := 0; i < int(vd.NamedChildCount()); i++ {
		d := vd.NamedChild(i)
		if d == nil || d.Type() != "variable_declarator" {
			continue
		}
		nameNode := d.ChildByFieldName("name")
		if nameNode == nil {
			continue
		}
		name := nameNode.Content(src)
		mv := csharpRegisterMember(members, name, decl, eligible)
		for j := 0; j < int(d.NamedChildCount()); j++ {
			c := d.NamedChild(j)
			if c == nil || c.StartByte() == nameNode.StartByte() || c.Type() == "bracketed_argument_list" {
				continue
			}
			if c.Type() == "equals_value_clause" {
				c = lastNamedChild(c)
			}
			if c != nil {
				mv.writes = append(mv.writes, c)
			}
		}
	}
}

// csharpCollectPropertyMember registers a property: an auto-property is its
// own storage; a property with an expression body or a getter body takes
// the value of what its getter reads.
func csharpCollectPropertyMember(decl *sitter.Node, src []byte, members map[string]*csharpMemberString) {
	nameNode := decl.ChildByFieldName("name")
	if nameNode == nil {
		return
	}
	name := nameNode.Content(src)
	attributed := csharpHasAttribute(decl)
	initializer := decl.ChildByFieldName("value")

	// Expression-bodied property: `string X => expr;`
	if initializer != nil && initializer.Type() == "arrow_expression_clause" {
		mv := csharpRegisterMember(members, name, decl, !attributed)
		mv.isGetterProp = true
		csharpSetGetterTarget(mv, lastNamedChild(initializer), src)
		return
	}

	accessors := decl.ChildByFieldName("accessors")
	if accessors == nil {
		return
	}
	var getter *sitter.Node
	hasBody := false
	outsideWritable := false
	for i := 0; i < int(accessors.NamedChildCount()); i++ {
		acc := accessors.NamedChild(i)
		if acc == nil || acc.Type() != "accessor_declaration" {
			continue
		}
		if acc.ChildByFieldName("body") != nil {
			hasBody = true
		}
		switch csharpAccessorKeyword(acc) {
		case "get":
			getter = acc
		case "init":
			outsideWritable = true
		case "set":
			if !csharpAccessorIsPrivate(acc, src) {
				outsideWritable = true
			}
		}
	}
	if !hasBody {
		// Auto-property: the property itself is the storage.
		mv := csharpRegisterMember(members, name, decl, !attributed && !outsideWritable)
		if initializer != nil {
			mv.writes = append(mv.writes, initializer)
		}
		return
	}
	if getter == nil {
		return
	}
	mv := csharpRegisterMember(members, name, decl, !attributed)
	mv.isGetterProp = true
	switch b := getter.ChildByFieldName("body"); {
	case b == nil:
	case b.Type() == "arrow_expression_clause":
		csharpSetGetterTarget(mv, lastNamedChild(b), src)
	case b.Type() == "block":
		// Only a getter whose whole body is `return expr;`.
		if b.NamedChildCount() == 1 {
			if ret := b.NamedChild(0); ret != nil && ret.Type() == "return_statement" {
				csharpSetGetterTarget(mv, lastNamedChild(ret), src)
			}
		}
	}
}

func csharpRegisterMember(members map[string]*csharpMemberString, name string, decl *sitter.Node, eligible bool) *csharpMemberString {
	if prev, ok := members[name]; ok {
		// Two same-named members (a field and a property, or an
		// unparsable twin): never guess which one a read refers to.
		prev.poisoned = true
		return prev
	}
	mv := &csharpMemberString{decl: decl, eligible: eligible}
	members[name] = mv
	return mv
}

// csharpSetGetterTarget records what a getter returns: a member read
// (`_x` / `this._x`) or a string literal. Anything else leaves the
// property unresolved.
func csharpSetGetterTarget(mv *csharpMemberString, expr *sitter.Node, src []byte) {
	if expr == nil {
		return
	}
	if _, ok := csharpStringLiteralValue(expr, src); ok {
		mv.getterLiteral = expr
		return
	}
	if name, ok := csharpSelfMemberName(expr, src); ok {
		mv.getterMember = name
	}
}

// csharpCollectMemberWrites walks the type body (not nested types) for
// writes to the registered members and for same-named locals / params.
func csharpCollectMemberWrites(body *sitter.Node, src []byte, members map[string]*csharpMemberString) {
	var walk func(n *sitter.Node)
	walk = func(n *sitter.Node) {
		if n == nil {
			return
		}
		switch n.Type() {
		case "class_declaration", "struct_declaration", "record_declaration", "interface_declaration":
			if n != body.Parent() {
				return // a nested type's members are its own
			}
		case "assignment_expression":
			if left := n.ChildByFieldName("left"); left != nil {
				if name, self, ok := csharpAssignedMemberName(left, src); ok {
					if mv := members[name]; mv != nil {
						right := n.ChildByFieldName("right")
						if !self || csharpAssignmentOperator(n, left, right, src) != "=" || right == nil {
							mv.poisoned = true
						} else {
							mv.writes = append(mv.writes, right)
						}
					}
				}
			}
		case "argument":
			// `ref _x` / `out _x` hands the storage to a callee.
			text := strings.TrimSpace(n.Content(src))
			if strings.HasPrefix(text, "ref ") || strings.HasPrefix(text, "out ") {
				if v := lastNamedChild(n); v != nil {
					if name, _, ok := csharpAssignedMemberName(v, src); ok {
						if mv := members[name]; mv != nil {
							mv.poisoned = true
						}
					}
				}
			}
		case "parameter":
			if nn := n.ChildByFieldName("name"); nn != nil {
				if mv := members[nn.Content(src)]; mv != nil {
					mv.poisoned = true
				}
			}
		case "variable_declarator":
			// A local sharing the member's name makes a bare `X = …`
			// ambiguous; the member's own declarator is not a local.
			if p := n.Parent(); p != nil && p.Parent() != nil && p.Parent().Type() != "field_declaration" {
				if nn := n.ChildByFieldName("name"); nn != nil {
					if mv := members[nn.Content(src)]; mv != nil {
						mv.poisoned = true
					}
				}
			}
		}
		for i := 0; i < int(n.NamedChildCount()); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(body)
}

// csharpAssignedMemberName names the member an assignment target writes:
// `X` and `this.X` are self writes; `other.X` is a write through another
// instance (self=false), which disqualifies the member.
func csharpAssignedMemberName(left *sitter.Node, src []byte) (name string, self, ok bool) {
	switch left.Type() {
	case "identifier":
		return left.Content(src), true, true
	case "member_access_expression":
		nn := left.ChildByFieldName("name")
		if nn == nil {
			return "", false, false
		}
		_, isSelf := csharpSelfMemberName(left, src)
		return nn.Content(src), isSelf, true
	}
	return "", false, false
}

// csharpSelfMemberName reports the member a bare `X` or `this.X` reads.
func csharpSelfMemberName(expr *sitter.Node, src []byte) (string, bool) {
	switch expr.Type() {
	case "identifier":
		return expr.Content(src), true
	case "member_access_expression":
		nn := expr.ChildByFieldName("name")
		if nn == nil {
			return "", false
		}
		// `this` may surface as an anonymous child, so read the receiver
		// as the text before the member name.
		recv := strings.TrimSpace(string(src[expr.StartByte():nn.StartByte()]))
		if recv != "this." {
			return "", false
		}
		return nn.Content(src), true
	}
	return "", false
}

// csharpAssignmentOperator returns the operator token between an
// assignment's left and right operands (`=`, `+=`, `??=`, …).
func csharpAssignmentOperator(n, left, right *sitter.Node, src []byte) string {
	if op := n.ChildByFieldName("operator"); op != nil {
		return strings.TrimSpace(op.Content(src))
	}
	if left == nil || right == nil {
		return ""
	}
	return strings.TrimSpace(string(src[left.EndByte():right.StartByte()]))
}

// csharpStringLiteralValue renders a string literal, verbatim string or
// interpolated string. Interpolation holes become `${expr}`; a hole with
// an alignment or format clause keeps only its expression.
func csharpStringLiteralValue(n *sitter.Node, src []byte) (string, bool) {
	if n == nil {
		return "", false
	}
	text := n.Content(src)
	switch n.Type() {
	case "string_literal":
		if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
			return text[1 : len(text)-1], true
		}
	case "verbatim_string_literal":
		if strings.HasPrefix(text, `@"`) && strings.HasSuffix(text, `"`) && len(text) >= 3 {
			return strings.ReplaceAll(text[2:len(text)-1], `""`, `"`), true
		}
	case "interpolated_string_expression":
		var b strings.Builder
		for i := 0; i < int(n.NamedChildCount()); i++ {
			c := n.NamedChild(i)
			if c == nil {
				continue
			}
			switch c.Type() {
			case "string_content", "escape_sequence":
				b.WriteString(c.Content(src))
			case "interpolation":
				expr := ""
				for j := 0; j < int(c.NamedChildCount()); j++ {
					e := c.NamedChild(j)
					if e != nil && e.Type() != "interpolation_brace" {
						expr = strings.TrimSpace(e.Content(src))
						break
					}
				}
				if expr == "" {
					return "", false
				}
				b.WriteString("${" + expr + "}")
			}
		}
		return b.String(), true
	}
	return "", false
}

// csharpHasAttribute reports whether a member declaration carries an
// attribute list.
func csharpHasAttribute(decl *sitter.Node) bool {
	for i := 0; i < int(decl.NamedChildCount()); i++ {
		if c := decl.NamedChild(i); c != nil && c.Type() == "attribute_list" {
			return true
		}
	}
	return false
}

// csharpIsPrivateMember reports whether a member is reachable only from its
// own type: no access modifier (private by default) or an explicit
// `private` without `protected`.
func csharpIsPrivateMember(decl *sitter.Node, src []byte) bool {
	for _, mod := range []string{"public", "internal", "protected"} {
		if csharpHasModifier(decl, src, mod) {
			return false
		}
	}
	return true
}

// csharpAccessorKeyword returns the accessor's keyword (get/set/init/add/remove).
func csharpAccessorKeyword(acc *sitter.Node) string {
	for i := 0; i < int(acc.ChildCount()); i++ {
		if c := acc.Child(i); c != nil {
			switch c.Type() {
			case "get", "set", "init", "add", "remove":
				return c.Type()
			}
		}
	}
	return ""
}

func csharpAccessorIsPrivate(acc *sitter.Node, src []byte) bool {
	return csharpHasModifier(acc, src, "private")
}

func lastNamedChild(n *sitter.Node) *sitter.Node {
	if n == nil || n.NamedChildCount() == 0 {
		return nil
	}
	return n.NamedChild(int(n.NamedChildCount()) - 1)
}

func findChildOfTypeShallow(n *sitter.Node, typ string) *sitter.Node {
	for i := 0; i < int(n.NamedChildCount()); i++ {
		if c := n.NamedChild(i); c != nil && c.Type() == typ {
			return c
		}
	}
	return nil
}
