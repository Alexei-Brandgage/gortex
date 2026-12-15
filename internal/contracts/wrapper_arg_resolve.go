package contracts

import (
	"regexp"
	"strings"
)

// Wrapper call-site URL resolution for the JS/TS family.
//
// extractFirstCallArg classifies the first argument of a wrapper call
// (`apiRequest(<arg>, …)`) as a literal, a bare identifier or something
// else. Two common caller shapes put the URL one step away from the call:
//
//	const url = `${API}/items?owner=${owner}`;   // a local variable
//	return apiRequest(url);
//
//	const itemUrl = (id, suffix = '') => `${API}/items/${id}${suffix}`;
//	return apiRequest(itemUrl(id, '/tags'), { method: 'POST' });  // a URL builder
//
// Without resolution the first is read as "the caller is a wrapper too"
// (a bare identifier) and the second as a runtime expression, so neither
// produces a consumer contract. Both are resolved here only when the value
// is unambiguous: a variable bound once to literals (resolveLocalURLLiteral),
// or a same-file builder declared once whose body is a single literal. Any
// other shape keeps its original classification.

// isJSFamilyLang reports whether lang uses JS/TS call and literal syntax.
func isJSFamilyLang(lang string) bool {
	switch lang {
	case "javascript", "typescript", "jsx", "tsx":
		return true
	}
	return false
}

// resolveJSWrapperArg upgrades a non-literal first argument to a literal
// when its URL value can be read off the caller's source. callAt is the
// offset of the wrapper call in text. ok=false leaves the caller's
// classification unchanged.
func resolveJSWrapperArg(text, first string, callAt int) (string, bool) {
	if isSimpleParamIdent(first) {
		return resolveLocalURLLiteral(text, first, callAt)
	}
	return resolveURLBuilderCall(text, first)
}

// builderCallRe splits `name(args)` into the callee and its argument text.
var builderCallRe = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\s*\(([\s\S]*)\)$`)

// resolveURLBuilderCall resolves `name(args)` when name is a URL builder
// declared exactly once in text as
//
//	const name = (a, b = '') => `…${a}…${b}`;
//	function name(a, b = '') { return `…${a}…${b}`; }
//
// and is never re-assigned. A `${param}` hole takes the call's argument:
// a string or template literal is spliced in as text, any other expression
// stays a `${param}` placeholder. A missing argument takes its literal
// default; a missing argument without one, extra arguments, spreads and
// destructured parameters refuse.
func resolveURLBuilderCall(text, expr string) (string, bool) {
	m := builderCallRe.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return "", false
	}
	name, argText := m[1], m[2]
	if balancedCloseParen([]byte(expr), strings.Index(expr, "(")) != len(strings.TrimRight(expr, " \t\r\n"))-1 {
		// `a(x) + b(y)` matches the regex but is not one call.
		return "", false
	}

	params, body, ok := findURLBuilder(text, name)
	if !ok {
		return "", false
	}
	args := splitCallArgs(argText)
	if len(args) > len(params) {
		return "", false
	}

	values := make(map[string]string, len(params))
	for i, p := range params {
		var v string
		switch {
		case i < len(args):
			a := args[i]
			if strings.HasPrefix(a, "...") {
				return "", false
			}
			if lit, end, ok := scanJSStringLiteral(a, 0); ok && end == len(a) {
				v = lit
			} else {
				v = "${" + p.name + "}"
			}
		case p.hasDefault:
			v = p.def
		default:
			return "", false
		}
		values[p.name] = v
	}
	return substituteTemplateParams(body, values), true
}

// builderParam is one parameter of a URL builder: a plain name with an
// optional string-literal default.
type builderParam struct {
	name       string
	def        string
	hasDefault bool
}

// findURLBuilder locates the single declaration of a URL builder named
// name and returns its parameters and its literal body (quotes stripped,
// holes verbatim).
func findURLBuilder(text, name string) ([]builderParam, string, bool) {
	q := regexp.QuoteMeta(name)
	declRe := regexp.MustCompile(`(?:^|[^\w$.])(?:(?:const|let|var)\s+` + q + `\s*=\s*(?:async\s+)?|function\s+` + q + `\s*)`)
	decls := declRe.FindAllStringIndex(text, -1)
	if len(decls) != 1 {
		return nil, "", false
	}
	// Re-assignment anywhere makes the builder's value uncertain.
	reassignRe := regexp.MustCompile(`(?:^|[^\w$.])` + q + `\s*=[^=>]`)
	for _, r := range reassignRe.FindAllStringIndex(text, -1) {
		if r[0] < decls[0][0] || r[0] >= decls[0][1] {
			return nil, "", false
		}
	}

	i := skipJSSpace(text, decls[0][1])
	var paramText string
	switch {
	case i < len(text) && text[i] == '(':
		end := balancedCloseParen([]byte(text), i)
		if end < 0 {
			return nil, "", false
		}
		paramText = text[i+1 : end]
		i = end + 1
	default:
		// Single unparenthesised arrow parameter: `id => …`.
		pm := regexp.MustCompile(`^[A-Za-z_$][\w$]*`).FindString(text[i:])
		if pm == "" {
			return nil, "", false
		}
		paramText = pm
		i += len(pm)
	}
	isFunc := strings.Contains(text[decls[0][0]:decls[0][1]], "function")

	i = skipJSSpace(text, i)
	if isFunc {
		// function name(…) { return `…`; }
		if i >= len(text) || text[i] != '{' {
			return nil, "", false
		}
		i = skipJSSpace(text, i+1)
		if !strings.HasPrefix(text[i:], "return") {
			return nil, "", false
		}
		i = skipJSSpace(text, i+len("return"))
	} else {
		if !strings.HasPrefix(text[i:], "=>") {
			return nil, "", false
		}
		i = skipJSSpace(text, i+2)
	}

	body, end, ok := scanJSStringLiteral(text, i)
	if !ok {
		return nil, "", false
	}
	// The literal must be the whole body.
	j := skipJSSpace(text, end)
	if isFunc {
		if j < len(text) && text[j] == ';' {
			j = skipJSSpace(text, j+1)
		}
		if j >= len(text) || text[j] != '}' {
			return nil, "", false
		}
	} else {
		k := end
		for k < len(text) && (text[k] == ' ' || text[k] == '\t') {
			k++
		}
		if k < len(text) && !strings.ContainsRune(";,)}\r\n", rune(text[k])) {
			return nil, "", false
		}
	}

	params, ok := parseBuilderParams(paramText)
	if !ok {
		return nil, "", false
	}
	return params, body, true
}

var builderParamRe = regexp.MustCompile(`^([A-Za-z_$][\w$]*)(?:\s*:\s*[\w$.<>\[\]| ]+?)?(?:\s*=\s*([\s\S]+))?$`)

// parseBuilderParams parses a parameter list of plain names, each with an
// optional TS type and an optional string-literal default.
func parseBuilderParams(paramText string) ([]builderParam, bool) {
	if strings.TrimSpace(paramText) == "" {
		return nil, true
	}
	var out []builderParam
	for _, raw := range splitCallArgs(paramText) {
		m := builderParamRe.FindStringSubmatch(raw)
		if m == nil {
			return nil, false // destructuring, rest parameter, …
		}
		p := builderParam{name: m[1]}
		if def := strings.TrimSpace(m[2]); def != "" {
			lit, end, ok := scanJSStringLiteral(def, 0)
			if !ok || end != len(def) {
				return nil, false
			}
			p.def, p.hasDefault = lit, true
		}
		out = append(out, p)
	}
	return out, true
}

// substituteTemplateParams replaces every `${name}` hole whose expression
// is exactly a key of values. Other holes are copied unchanged.
func substituteTemplateParams(body string, values map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(body); {
		if body[i] == '$' && i+1 < len(body) && body[i+1] == '{' {
			depth := 0
			j := i + 1
			for ; j < len(body); j++ {
				if body[j] == '{' {
					depth++
				} else if body[j] == '}' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j >= len(body) {
				b.WriteString(body[i:])
				break
			}
			if v, ok := values[strings.TrimSpace(body[i+2:j])]; ok {
				b.WriteString(v)
			} else {
				b.WriteString(body[i : j+1])
			}
			i = j + 1
			continue
		}
		b.WriteByte(body[i])
		i++
	}
	return b.String()
}

// splitCallArgs splits an argument or parameter list on top-level commas.
func splitCallArgs(s string) []string {
	var out []string
	rest := strings.TrimSpace(s)
	for rest != "" {
		first, tail := splitFirstArg(rest)
		if first == "" {
			// Trailing comma: `f(a, )`.
			break
		}
		out = append(out, first)
		rest = tail
	}
	return out
}

func skipJSSpace(text string, i int) int {
	for i < len(text) && (text[i] == ' ' || text[i] == '\t' || text[i] == '\n' || text[i] == '\r') {
		i++
	}
	return i
}
