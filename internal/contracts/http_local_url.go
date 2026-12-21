package contracts

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
)

// localURLVarCallRe matches a JS/TS HTTP client call whose URL argument is a
// bare identifier rather than a literal:
//
//	fetch(url, { method: 'POST' })
//	axios.get(apiUrl, { params })
//
// Group 1 is the callee (`fetch` or `axios.<verb>`), group 2 the axios verb
// (empty for fetch), group 3 the identifier. The identifier must be followed
// by `,` or `)` so member chains (`fetch(cfg.url)`) and calls
// (`fetch(buildUrl())`) are left alone.
var localURLVarCallRe = regexp.MustCompile(`(?:^|[^\w$.])(fetch|axios\.(get|post|put|delete|patch|head|options))\(\s*([A-Za-z_$][\w$]*)\s*[,)]`)

// localURLFetchMethodRe pulls an explicit `method: 'VERB'` out of a fetch
// options object.
var localURLFetchMethodRe = regexp.MustCompile(`\bmethod\s*:\s*["'](\w+)["']`)

// detectLocalURLVarConsumers emits consumer contracts for JS/TS fetch/axios
// calls whose URL is a local variable bound exactly once, earlier in an
// enclosing block, to a string or template literal:
//
//	const url = `${env.baseUrl}/api/items/${id}/tags`;
//	const res = await fetch(url, { method: 'POST' });
//
// The literal is then treated exactly as if it had been written inline, so
// the leading `${base}` placeholder is dropped and the remaining path is
// normalised. A variable that is re-assigned, declared more than once in the
// visible scope, or bound to anything but a literal is skipped rather than
// guessed.
func detectLocalURLVarConsumers(
	filePath string,
	text string,
	lines []string,
	fileNodes []*graph.Node,
	lang string,
	tree *parser.ParseTree,
	fileConsts *sameFileURLConsts,
) []Contract {
	if lang != "typescript" && lang != "javascript" {
		return nil
	}
	if !strings.Contains(text, "fetch(") && !strings.Contains(text, "axios.") {
		return nil
	}
	if fileConsts == nil {
		fileConsts = &sameFileURLConsts{text: text}
	}

	var out []Contract
	for _, m := range localURLVarCallRe.FindAllStringSubmatchIndex(text, -1) {
		ident := text[m[6]:m[7]]
		callStart := m[2]

		raw, ok := resolveLocalURLLiteral(text, ident, callStart)
		if !ok {
			continue
		}

		method := "GET"
		framework := "fetch"
		if m[4] >= 0 {
			method = strings.ToUpper(text[m[4]:m[5]])
			framework = "axios"
		} else if args, ok := balancedCallArgs(text, m[3]); ok {
			if mm := localURLFetchMethodRe.FindStringSubmatch(args); mm != nil {
				method = strings.ToUpper(mm[1])
			}
		}

		path, unresolvedBase := resolveLeadingTemplateURL(simplifyTemplateURL(raw), fileConsts)
		if strings.HasPrefix(path, "/") &&
			(!IsLikelyHTTPRouteLiteral(path, "") || IsStaticAssetPath(path)) {
			continue
		}
		host := extractHTTPURLHost(path)
		if hasUnresolvedURLHost(path) {
			unresolvedBase = true
		}
		normPath, origNames := NormalizeHTTPPathWithParams(path)
		if shouldDropUnresolvedDynamicConsumer(host, normPath, unresolvedBase) {
			continue
		}
		// A variable holding only a bare origin or a lone placeholder
		// carries no route identity; unlike an inline `${base}${path}`
		// template it is not a wrapper signature either.
		if !hasLiteralPathSegment(normPath) {
			continue
		}

		lineNum := lineAtOffset(lines, callStart)
		meta := map[string]any{
			"method":    method,
			"path":      normPath,
			"framework": framework,
			"url_var":   ident,
		}
		stampHTTPClientHost(meta, host)
		if len(origNames) > 0 {
			meta["path_param_names"] = origNames
		}
		c := Contract{
			ID:         fmt.Sprintf("http::%s::%s", method, normPath),
			Type:       ContractHTTP,
			Role:       RoleConsumer,
			SymbolID:   findEnclosingSymbol(fileNodes, lineNum),
			FilePath:   filePath,
			Line:       lineNum,
			Meta:       meta,
			Confidence: 0.8,
		}
		EnrichHTTPContractWithTree(&c, lines, fileNodes, lang, tree)
		out = append(out, c)
	}
	return out
}

// resolveLocalURLLiteral finds the single declaration of ident that is in
// scope at offset callAt and returns its string/template literal value
// (without quotes). It refuses — ok=false — when:
//
//   - no declaration, or more than one, encloses the call;
//   - the in-scope declaration's value is not a lone string/template literal;
//   - ident is assigned again (`=`, `+=`, …) or re-declared anywhere in the
//     declaring block.
//
// Scope is approximated by brace balance: a declaration is visible at the
// call when no `}` between them closes the block the declaration lives in.
func resolveLocalURLLiteral(text, ident string, callAt int) (string, bool) {
	declRe := localDeclRe(ident)
	var visible [][]int
	for _, d := range declRe.FindAllStringSubmatchIndex(text[:callAt], -1) {
		if blockStaysOpen(text, d[1], callAt) {
			visible = append(visible, d)
		}
	}
	if len(visible) != 1 {
		return "", false
	}
	d := visible[0]
	valStart := d[1]
	lit, litEnd, ok := scanJSStringLiteral(text, valStart)
	if !ok {
		return "", false
	}
	// `'…' + '…'` chains of literals only (a long URL split over lines)
	// are still one literal value.
	for {
		k := skipJSSpace(text, litEnd)
		if k >= len(text) || text[k] != '+' {
			break
		}
		more, moreEnd, ok := scanJSStringLiteral(text, skipJSSpace(text, k+1))
		if !ok {
			return "", false
		}
		lit += more
		litEnd = moreEnd
	}
	// The literal must be the whole initializer: `const u = '/a' + x` is
	// an expression, not a literal.
	rest := strings.TrimLeft(text[litEnd:], " \t")
	if rest != "" && rest[0] != ';' && rest[0] != '\n' && rest[0] != '\r' && rest[0] != ',' {
		return "", false
	}

	// Any other binding of ident inside the declaring block makes the value
	// at the call site uncertain.
	blockEnd := blockCloseOffset(text, d[1])
	scope := text[d[0]:blockEnd]
	for _, o := range declRe.FindAllStringIndex(scope, -1) {
		if o[0] != 0 {
			return "", false
		}
	}
	if localAssignRe(ident).MatchString(text[litEnd:blockEnd]) {
		return "", false
	}
	return lit, true
}

// localDeclRe matches `const|let|var IDENT [: Type] =` and ends right after
// the `=` (plus whitespace), where the initializer begins.
func localDeclRe(ident string) *regexp.Regexp {
	q := regexp.QuoteMeta(ident)
	return regexp.MustCompile(`(?:^|[^\w$.])(?:const|let|var)\s+` + q + `\s*(?::\s*[\w$.<>\[\]| ]+)?=\s*`)
}

// localAssignRe matches a re-assignment of ident — `ident = …`, `ident += …`
// and friends, but not `ident ==`, `ident =>`, a property `obj.ident =` or a
// declaration (handled separately).
func localAssignRe(ident string) *regexp.Regexp {
	q := regexp.QuoteMeta(ident)
	return regexp.MustCompile(`(?:^|[^\w$.])` + q + `\s*(?:[-+*/%|&^?]|\?\?|\|\||&&)?=[^=>]|(?:^|[^\w$.])(?:const|let|var)\s*[{\[][^=]*\b` + q + `\b|(?:\+\+|--)` + q + `\b|\b` + q + `(?:\+\+|--)`)
}

// blockStaysOpen reports whether the block containing offset from is still
// open at offset to, i.e. no unmatched `}` appears between them.
func blockStaysOpen(text string, from, to int) bool {
	depth := 0
	for i := from; i < to && i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return true
}

// blockCloseOffset returns the offset of the `}` that closes the block
// containing offset from, or len(text) for top-level code.
func blockCloseOffset(text string, from int) int {
	depth := 0
	for i := from; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth < 0 {
				return i
			}
		}
	}
	return len(text)
}

// scanJSStringLiteral reads a '…', "…" or `…` literal starting at text[at]
// and returns its body (quotes stripped) and the offset just past the
// closing quote. Template `${…}` holes are kept verbatim, with nested
// braces and quotes balanced so a `}` inside a hole does not end it early.
func scanJSStringLiteral(text string, at int) (string, int, bool) {
	if at >= len(text) {
		return "", 0, false
	}
	q := text[at]
	if q != '"' && q != '\'' && q != '`' {
		return "", 0, false
	}
	i := at + 1
	for i < len(text) {
		c := text[i]
		switch {
		case c == '\\':
			i += 2
			continue
		case c == q:
			return text[at+1 : i], i + 1, true
		case q != '`' && c == '\n':
			return "", 0, false
		case q == '`' && c == '$' && i+1 < len(text) && text[i+1] == '{':
			depth := 0
			j := i + 1
			for ; j < len(text); j++ {
				if text[j] == '{' {
					depth++
				} else if text[j] == '}' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j >= len(text) {
				return "", 0, false
			}
			i = j + 1
			continue
		}
		i++
	}
	return "", 0, false
}

// balancedCallArgs returns the text between the `(` at openParen and its
// matching `)`, bounded so an unbalanced call cannot run to end of file.
func balancedCallArgs(text string, openParen int) (string, bool) {
	if openParen >= len(text) || text[openParen] != '(' {
		return "", false
	}
	const maxSpan = 4096
	depth := 0
	for i := openParen; i < len(text) && i-openParen < maxSpan; i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return text[openParen+1 : i], true
			}
		}
	}
	return "", false
}

// templateHoleIdentRe finds identifier tokens inside a template hole.
var templateHoleIdentRe = regexp.MustCompile(`[A-Za-z_$][\w$]*`)

// queryTailHoleRe matches a template hole expression that yields a query
// string: it contains a string or template literal starting with `?`.
var queryTailHoleRe = regexp.MustCompile("[\"'`]\\?")

// simplifyTemplateURL rewrites a URL literal into the shape the path
// normaliser understands:
//
//   - the query string and fragment are dropped (`?status=${s}` is not part
//     of the route);
//   - a path hole holding an expression (`${encodeURIComponent(id)}`,
//     `${user.id}`) becomes a plain `${id}` named after its last identifier;
//   - a leading hole is the base URL and keeps its expression; one with
//     nested braces becomes `${base()}` so the base-prefix matcher still
//     drops it whole.
//
// Text outside holes is copied unchanged.
func simplifyTemplateURL(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); {
		c := raw[i]
		if c == '?' || c == '#' {
			break
		}
		if c == '$' && i+1 < len(raw) && raw[i+1] == '{' {
			depth := 0
			j := i + 1
			for ; j < len(raw); j++ {
				if raw[j] == '{' {
					depth++
				} else if raw[j] == '}' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j >= len(raw) {
				b.WriteString(raw[i:])
				break
			}
			expr := strings.TrimSpace(raw[i+2 : j])
			leading := strings.Trim(b.String(), "/") == ""
			if !leading && queryTailHoleRe.MatchString(expr) {
				// `${qs ? `?${qs}` : ''}` appends an optional query
				// string: the route ends here.
				break
			}
			switch {
			case isSimpleParamIdent(expr):
				b.WriteString("${" + expr + "}")
			case leading && !strings.ContainsAny(expr, "{}"):
				// Kept verbatim: a member chain like env.apiBase is
				// already dropped as the base URL downstream.
				b.WriteString("${" + expr + "}")
			case leading:
				// Not an identifier, so it can never be mistaken for a
				// same-file constant by resolveLeadingTemplateURL.
				b.WriteString("${base()}")
			default:
				name := "param"
				if ids := templateHoleIdentRe.FindAllString(expr, -1); len(ids) > 0 {
					if last := strings.Trim(ids[len(ids)-1], "$"); isSimpleParamIdent(last) {
						name = last
					}
				}
				b.WriteString("${" + name + "}")
			}
			i = j + 1
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}
