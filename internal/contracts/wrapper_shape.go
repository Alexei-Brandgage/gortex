package contracts

import (
	"regexp"
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// wrapperShape records which of a wrapper's parameters carry the request URL
// and the HTTP method, so a caller's arguments are read by position instead
// of assuming "first argument = path, method from a method: property".
//
//	call(method, path, token, body)   → fetch(base + path, { method })
//	call(path, body, bearer, method = 'POST')
//
// Both are common in scripts and service clients. Reading the first argument
// of `call('POST', '/x')` as the path minted `GET /POST`; ignoring a method
// parameter's default minted `GET /x` for what is really a POST.
type wrapperShape struct {
	PathIdx       int    // caller argument that becomes the URL (default 0)
	MethodIdx     int    // caller argument that becomes the method; -1 when none
	MethodDefault string // the method parameter's default verb, if a literal
}

func defaultWrapperShape() wrapperShape { return wrapperShape{PathIdx: 0, MethodIdx: -1} }

// wrapperParam is one parameter of a wrapper's signature.
type wrapperParam struct {
	Name    string
	Default string // unquoted default literal, "" when none / not a literal
}

var httpVerbs = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true,
	"DELETE": true, "HEAD": true, "OPTIONS": true,
}

// analyzeWrapperShape inspects a JS/TS wrapper: its parameter list and the
// call at callLine (the fetch, or the next wrapper in the chain). inner is
// the shape of the function called at callLine; for a seeded fetch wrapper
// it is the default shape (URL first, options second). Anything it cannot
// prove falls back to the default shape, i.e. the previous behaviour.
func analyzeWrapperShape(src []byte, node *graph.Node, callLine int, inner wrapperShape) wrapperShape {
	out := defaultWrapperShape()
	if node == nil || !isJSFamilyLang(node.Language) || len(src) == 0 {
		return out
	}
	params := wrapperParams(src, node)
	if len(params) == 0 {
		return out
	}
	args := callArgsAtLine(src, callLine)
	if len(args) == 0 {
		return out
	}

	// URL: the parameter whose name appears last in the URL argument
	// (`base + path`, `${cfg.api}${path}`: the path comes after the base).
	if inner.PathIdx < len(args) {
		urlArg := args[inner.PathIdx]
		best, bestAt := -1, -1
		for i, p := range params {
			if at := lastIdentIndex(urlArg, p.Name); at > bestAt {
				best, bestAt = i, at
			}
		}
		if best >= 0 {
			out.PathIdx = best
		}
	}

	// Method: forwarded either as the inner call's method argument (a hop)
	// or through the fetch options object (`{ method }`, `{ method: m }`).
	methodName := ""
	if inner.MethodIdx >= 0 {
		if inner.MethodIdx < len(args) && isSimpleParamIdent(args[inner.MethodIdx]) {
			methodName = args[inner.MethodIdx]
		}
	} else if inner.PathIdx+1 < len(args) {
		methodName = methodOptionIdent(args[inner.PathIdx+1])
	}
	if methodName != "" {
		for i, p := range params {
			if p.Name == methodName && i != out.PathIdx {
				out.MethodIdx = i
				if v := strings.ToUpper(p.Default); httpVerbs[v] {
					out.MethodDefault = v
				}
				break
			}
		}
	}
	if out.MethodIdx < 0 && inner.MethodDefault != "" {
		out.MethodDefault = inner.MethodDefault
	}
	return out
}

var (
	methodShorthandRE = regexp.MustCompile(`(?:^|[{,])\s*method\s*(?:[,}]|$)`)
	methodIdentRE     = regexp.MustCompile(`\bmethod\s*:\s*([A-Za-z_$][\w$]*)\s*(?:[,}]|$)`)
)

// methodOptionIdent returns the identifier a fetch options object takes its
// method from: `{ method }` → "method", `{ method: verb }` → "verb".
func methodOptionIdent(opts string) string {
	if methodShorthandRE.MatchString(opts) {
		return "method"
	}
	if m := methodIdentRE.FindStringSubmatch(opts); m != nil {
		return m[1]
	}
	return ""
}

// lastIdentIndex returns the offset of the last whole-identifier occurrence
// of name in s that is not a property access (`x.path` doesn't count), or -1.
func lastIdentIndex(s, name string) int {
	re := regexp.MustCompile(`(^|[^\w$.])` + regexp.QuoteMeta(name) + `($|[^\w$])`)
	last := -1
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		last = m[3] // end of the leading boundary group = start of name
	}
	return last
}

var callOnLineRE = regexp.MustCompile(`([A-Za-z_$][\w$.]*)\s*(?:<[^<>()]*>\s*)?\(`)

var notCallees = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "return": true,
	"await": true, "function": true, "catch": true, "typeof": true, "new": true,
}

// callArgsAtLine returns the top-level arguments of the first call
// expression that starts on the given 1-based line.
func callArgsAtLine(src []byte, line int) []string {
	start, end := lineBounds(src, line)
	if start < 0 {
		return nil
	}
	for _, m := range callOnLineRE.FindAllSubmatchIndex(src[start:end], -1) {
		name := string(src[start+m[2] : start+m[3]])
		if notCallees[name] {
			continue
		}
		open := start + m[1] - 1
		close := balancedCloseParen(src, open)
		if close < 0 {
			return nil
		}
		return splitWrapperArgs(string(src[open+1 : close]))
	}
	return nil
}

// wrapperParams parses the parameter list of the function node starts.
func wrapperParams(src []byte, node *graph.Node) []wrapperParam {
	start, _ := lineBounds(src, node.StartLine)
	if start < 0 {
		return nil
	}
	text := src[start:]
	// The parameter list opens at the first '(' after the function's name
	// (or after `=` for `const f = async (a, b) =>`).
	from := 0
	if node.Name != "" {
		if i := strings.Index(string(text[:min(len(text), 400)]), node.Name); i >= 0 {
			from = i + len(node.Name)
		}
	}
	rel := strings.IndexByte(string(text[from:min(len(text), from+400)]), '(')
	if rel < 0 {
		return nil
	}
	open := start + from + rel
	close := balancedCloseParen(src, open)
	if close < 0 {
		return nil
	}
	var out []wrapperParam
	for _, raw := range splitWrapperArgs(string(src[open+1 : close])) {
		p := parseWrapperParam(raw)
		if p.Name == "" {
			return nil // destructuring or something we can't name: give up
		}
		out = append(out, p)
	}
	return out
}

var paramNameRE = regexp.MustCompile(`^(?:\.\.\.)?([A-Za-z_$][\w$]*)\??`)

func parseWrapperParam(raw string) wrapperParam {
	raw = strings.TrimSpace(raw)
	m := paramNameRE.FindStringSubmatch(raw)
	if m == nil {
		return wrapperParam{}
	}
	p := wrapperParam{Name: m[1]}
	if eq := lastTopLevelAssign(raw); eq >= 0 {
		def := strings.TrimSpace(raw[eq+1:])
		if isQuoted(def) {
			p.Default = unquote(def)
		}
	}
	return p
}

// lastTopLevelAssign returns the index of the default-value '=' in a
// parameter (skipping '=>', '==', and anything inside brackets or quotes).
func lastTopLevelAssign(s string) int {
	depth, at := 0, -1
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '(', '{', '[', '<':
			depth++
		case ')', '}', ']', '>':
			if c == '>' && i > 0 && s[i-1] == '=' {
				continue
			}
			depth--
		case '"', '\'', '`':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '=':
			next := byte(0)
			if i+1 < len(s) {
				next = s[i+1]
			}
			prev := byte(0)
			if i > 0 {
				prev = s[i-1]
			}
			if depth == 0 && next != '>' && next != '=' && prev != '=' && prev != '!' && prev != '<' && prev != '>' {
				at = i
			}
		}
	}
	return at
}

// splitWrapperArgs splits an argument list on top-level commas.
func splitWrapperArgs(args string) []string {
	var out []string
	for rest := strings.TrimSpace(args); rest != ""; {
		first, tail := splitFirstArg(rest)
		out = append(out, first)
		rest = tail
	}
	return out
}
