package contracts

import (
	"strings"

	"github.com/zzet/gortex/internal/graph"
	sitter "github.com/zzet/gortex/internal/parser/tsitter"
)

// memberStringValueMetaKey is the node Meta key the C# extractor stamps on
// a field / property whose declaring type proves it only ever holds one
// string (see stampCSharpMemberStringValues). Interpolation holes in the
// value are rendered `${expr}`.
const memberStringValueMetaKey = "string_value"

// memberURLConfidence is lower than a URL written at the call: the value
// was read from a member declared elsewhere, matched by name.
const memberURLConfidence = 0.8

// resolveMemberURLArg resolves a C# URL argument that reads a field or
// property — `config.EventsUrl`, `this._url`, `_url` — to the single
// string that member is known to hold, looked up graph-wide by name.
//
// A bare or `this.`-qualified name prefers a same-file member (it is the
// calling type's own). A name read through any other receiver is resolved
// repo-wide without knowing the receiver's type, so every C# field or
// property of that name in the repo must carry a value, and all values
// must agree; anything else is ambiguous and dropped rather than guessed.
//
// The value's leading interpolation hole (a runtime base URL) is dropped
// the way an inline template's `${base}` is, reported as unresolvedBase;
// later holes become `{name}` path parameters. A value with a leading hole
// must continue with `/`, so a hole that only supplies part of a path
// segment is never read as the base.
func resolveMemberURLArg(arg *sitter.Node, src []byte, filePath, repoPrefix string, store EndpointConstStore) (rawURL, member string, unresolvedBase, ok bool) {
	if arg == nil || store == nil {
		return "", "", false, false
	}
	var name string
	selfRead := false
	switch arg.Type() {
	case "identifier":
		name, selfRead = arg.Content(src), true
	case "member_access_expression":
		nn := arg.ChildByFieldName("name")
		if nn == nil {
			return "", "", false, false
		}
		name = nn.Content(src)
		recv := strings.TrimSpace(string(src[arg.StartByte():nn.StartByte()]))
		selfRead = recv == "this."
	default:
		return "", "", false, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", "", false, false
	}
	var cands []*graph.Node
	for _, n := range store.FindNodesByNames([]string{name})[name] {
		if n == nil || n.Language != "csharp" || !nodeInRepoScope(n, repoPrefix) {
			continue
		}
		if n.Kind != graph.KindField && n.Kind != graph.KindConstant {
			continue
		}
		cands = append(cands, n)
	}
	if selfRead {
		var same []*graph.Node
		for _, n := range cands {
			if n.FilePath == filePath {
				same = append(same, n)
			}
		}
		if len(same) > 0 {
			cands = same
		}
	}
	value, owner, agreed := agreedMemberStringValue(cands)
	if !agreed {
		return "", "", false, false
	}
	rawURL, unresolvedBase, ok = memberValueToURL(value)
	if !ok {
		return "", "", false, false
	}
	member = name
	if owner != "" {
		member = owner + "." + name
	}
	return rawURL, member, unresolvedBase, true
}

// agreedMemberStringValue returns the one value every candidate carries,
// with their shared declaring type when there is exactly one.
func agreedMemberStringValue(cands []*graph.Node) (value, owner string, ok bool) {
	if len(cands) == 0 {
		return "", "", false
	}
	owners := map[string]bool{}
	for _, n := range cands {
		v, _ := n.Meta[memberStringValueMetaKey].(string)
		if v == "" || (value != "" && v != value) {
			return "", "", false
		}
		value = v
		if r, _ := n.Meta["receiver"].(string); r != "" {
			owners[r] = true
		}
	}
	if len(owners) == 1 {
		for r := range owners {
			owner = r
		}
	}
	return value, owner, true
}

// memberValueToURL turns a stamped member value into the raw URL the
// consumer pipeline normalizes: a leading `${base}` is dropped (reported
// as unresolvedBase) and every later `${expr}` hole becomes `{name}`.
func memberValueToURL(value string) (string, bool, bool) {
	unresolvedBase := false
	if strings.HasPrefix(value, "${") {
		end := strings.Index(value, "}")
		if end < 0 {
			return "", false, false
		}
		value = value[end+1:]
		if !strings.HasPrefix(value, "/") {
			return "", false, false
		}
		unresolvedBase = true
	}
	var b strings.Builder
	for {
		i := strings.Index(value, "${")
		if i < 0 {
			b.WriteString(value)
			break
		}
		end := strings.Index(value[i:], "}")
		if end < 0 {
			return "", false, false
		}
		b.WriteString(value[:i])
		expr := strings.TrimSpace(value[i+2 : i+end])
		if dot := strings.LastIndex(expr, "."); dot >= 0 {
			expr = expr[dot+1:]
		}
		if !isSimpleParamIdent(expr) {
			expr = "param"
		}
		b.WriteString("{" + expr + "}")
		value = value[i+end+1:]
	}
	out := b.String()
	if out == "" || strings.Contains(out, "${") {
		return "", false, false
	}
	return out, unresolvedBase, true
}
