package contracts

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
)

// HTTP-client wrapper seeding for JS/TS. InlineWrappers (wrapper.go) treats a
// consumer contract whose path is a lone placeholder ("/{p1}") as the
// signature of a wrapper and inlines each caller's literal path. The regex
// consumer patterns only mint that seed for a template literal
// (fetch(`${base}${path}`)); a wrapper that hands its parameter to fetch
// directly -- the most common shape -- was never seeded:
//
//	export async function apiFetch(path, init = {}) {
//	  const send = (session) => fetch(path, { ...init, headers: withSession(init.headers, session) });
//	  ...
//	}
//
// detectFetchWrapperSeeds closes that gap, and jsWrapperParamOwner binds every
// seed to the function that owns the forwarded parameter, not to an inner
// closure that merely calls fetch.

// fetchCallOpenRe finds a free-standing fetch( call (not obj.fetch, not
// prefetch).
var fetchCallOpenRe = regexp.MustCompile(`(?:^|[^\w$.])fetch\s*\(`)

// fetchWrapperConcatArgRe matches `base + param` / `cfg.base + param` -- a
// wrapper that glues its base URL on with `+` instead of a template.
var fetchWrapperConcatArgRe = regexp.MustCompile(`^[A-Za-z_$][\w$.]*\s*\+\s*([A-Za-z_$][\w$]*)$`)

// fetchWrapperIdentRe is a bare, undotted JS identifier.
var fetchWrapperIdentRe = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)

// jsSingleParamArrowRe matches the parameter of a parenthesis-less arrow
// function header such as `const get = async path => ...`.
var jsSingleParamArrowRe = regexp.MustCompile(`(?:^|[=:(,]\s*)(?:async\s+)?([A-Za-z_$][\w$]*)\s*=>`)

// detectFetchWrapperSeeds emits one wrapper-seed consumer contract
// ("http::<METHOD>::/{p1}") per fetch call whose URL argument is a parameter
// of an enclosing function -- `fetch(path)` or `fetch(BASE + path)` -- so
// InlineWrappers can follow that function's callers. Template-literal
// arguments are left to the regex consumer patterns, which already seed them.
// A parameter re-assigned inside its function is skipped: the URL fetch sees
// is then no longer what the caller passed in.
func detectFetchWrapperSeeds(
	filePath string,
	text string,
	lines []string,
	fileNodes []*graph.Node,
	lang string,
	tree *parser.ParseTree,
) []Contract {
	if lang != "typescript" && lang != "javascript" {
		return nil
	}
	if len(fileNodes) == 0 || !strings.Contains(text, "fetch") {
		return nil
	}
	src := []byte(text)
	var out []Contract
	seen := make(map[string]bool)
	for _, loc := range fetchCallOpenRe.FindAllStringIndex(text, -1) {
		open := loc[1] - 1
		closeIdx := balancedCloseParen(src, open)
		if closeIdx < 0 {
			continue
		}
		first, rest := splitFirstArg(text[open+1 : closeIdx])
		param := ""
		if fetchWrapperIdentRe.MatchString(first) {
			param = first
		} else if m := fetchWrapperConcatArgRe.FindStringSubmatch(first); m != nil {
			param = m[1]
		}
		if param == "" {
			continue
		}
		lineNum := lineAtOffset(lines, open)
		owner, ownerNode := jsWrapperParamOwner(fileNodes, lines, lineNum, param)
		if owner == "" || jsParamReassigned(lines, ownerNode, param) {
			continue
		}
		method := findMethodProperty(rest)
		if method == "" {
			method = "GET"
		}
		id := fmt.Sprintf("http::%s::/{p1}", method)
		key := fmt.Sprintf("%s@%s@%d", id, owner, lineNum)
		if seen[key] {
			continue
		}
		seen[key] = true
		c := Contract{
			ID:       id,
			Type:     ContractHTTP,
			Role:     RoleConsumer,
			SymbolID: owner,
			FilePath: filePath,
			Line:     lineNum,
			Meta: map[string]any{
				"method":           method,
				"path":             "/{p1}",
				"framework":        "fetch",
				"path_param_names": []string{param},
				"wrapper_param":    param,
			},
			Confidence: 0.7,
		}
		EnrichHTTPContractWithTree(&c, lines, fileNodes, lang, tree)
		out = append(out, c)
	}
	return out
}

// jsWrapperParamOwner returns the innermost function or method enclosing line
// that declares param as one of its own parameters, walking outward through
// closures. It returns "" when no enclosing function owns param (a local
// variable, an import, a global).
func jsWrapperParamOwner(fileNodes []*graph.Node, lines []string, line int, param string) (string, *graph.Node) {
	var enclosing []*graph.Node
	for _, n := range fileNodes {
		if n == nil || (n.Kind != graph.KindFunction && n.Kind != graph.KindMethod) {
			continue
		}
		if n.StartLine <= line && n.EndLine >= line {
			enclosing = append(enclosing, n)
		}
	}
	// Innermost first: latest start, then the shortest span.
	sort.Slice(enclosing, func(i, j int) bool {
		if enclosing[i].StartLine != enclosing[j].StartLine {
			return enclosing[i].StartLine > enclosing[j].StartLine
		}
		return enclosing[i].EndLine < enclosing[j].EndLine
	})
	for _, n := range enclosing {
		for _, p := range jsFunctionParams(lines, n) {
			if p == param {
				return n.ID, n
			}
		}
	}
	return "", nil
}

// jsFunctionParams returns the parameter names declared in a function node's
// header: the first parenthesised list on its start line(s), or the lone
// parameter of a `name => ...` arrow. Default values and type annotations are
// dropped; destructured names are included.
func jsFunctionParams(lines []string, n *graph.Node) []string {
	if n.StartLine <= 0 || n.StartLine > len(lines) {
		return nil
	}
	// The header may wrap; a few lines are plenty for a parameter list.
	end := n.StartLine + 8
	if end > len(lines) {
		end = len(lines)
	}
	if n.EndLine > 0 && end > n.EndLine {
		end = n.EndLine
	}
	header := strings.Join(lines[n.StartLine-1:end], "\n")
	arrow := strings.Index(header, "=>")
	paren := strings.Index(header, "(")
	if arrow >= 0 && (paren < 0 || arrow < paren) {
		if m := jsSingleParamArrowRe.FindStringSubmatch(header[:arrow+2]); m != nil {
			return []string{m[1]}
		}
		return nil
	}
	if paren < 0 {
		return nil
	}
	closeIdx := balancedCloseParen([]byte(header), paren)
	if closeIdx < 0 {
		return nil
	}
	return jsParamNames(header[paren+1 : closeIdx])
}

// jsParamNames extracts the bound names from a parameter list body such as
// `path, opts = {}`, `path: string, init?: RequestInit` or `{ url, method }`.
func jsParamNames(list string) []string {
	var names []string
	for list != "" {
		first, rest := splitFirstArg(list)
		list = rest
		first = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(first), "..."))
		if first == "" {
			continue
		}
		if first[0] == '{' || first[0] == '[' {
			// Destructured: every identifier before a `:`-rename or `=`
			// default is a binding; good enough to recognise the name.
			inner := first[1:]
			depth := 1
			for i := 1; i < len(first); i++ {
				switch first[i] {
				case '{', '[':
					depth++
				case '}', ']':
					depth--
				}
				if depth == 0 {
					inner = first[1:i]
					break
				}
			}
			for inner != "" {
				part, more := splitFirstArg(inner)
				inner = more
				part = strings.TrimSpace(part)
				if i := strings.IndexAny(part, ":="); i >= 0 {
					part = strings.TrimSpace(part[:i])
				}
				if fetchWrapperIdentRe.MatchString(part) {
					names = append(names, part)
				}
			}
			continue
		}
		if i := strings.IndexAny(first, ":=?"); i >= 0 {
			first = strings.TrimSpace(first[:i])
		}
		if fetchWrapperIdentRe.MatchString(first) {
			names = append(names, first)
		}
	}
	return names
}

// jsParamReassigned reports whether param is assigned (`=`, `+=`, ...) or
// re-declared anywhere in the owning function's body.
func jsParamReassigned(lines []string, n *graph.Node, param string) bool {
	if n == nil || n.StartLine <= 0 || n.EndLine > len(lines) || n.EndLine < n.StartLine {
		return false
	}
	body := strings.Join(lines[n.StartLine-1:n.EndLine], "\n")
	q := regexp.QuoteMeta(param)
	re := regexp.MustCompile(`(?:^|[^\w$.])` + q + `\s*(?:[-+*/%|&^]|\?\?|\|\||&&)?=[^=>]|(?:const|let|var)\s+` + q + `\b|(?:\+\+|--)` + q + `\b|(?:^|[^\w$.])` + q + `(?:\+\+|--)`)
	// The header's own `param = default` is a default value, not an
	// assignment: look only past the parameter list.
	if open := strings.Index(body, "("); open >= 0 {
		if closeIdx := balancedCloseParen([]byte(body), open); closeIdx >= 0 {
			body = body[closeIdx+1:]
		}
	}
	return re.MatchString(body)
}

// rebindWrapperSeedOwner re-points a template-literal wrapper seed
// (fetch(`${base}${path}`)) at the function that owns the forwarded
// parameter when the fetch sits in an inner closure. Returns symbolID
// unchanged when no enclosing function declares the parameter.
func rebindWrapperSeedOwner(symbolID string, fileNodes []*graph.Node, lines []string, line int, lang, normPath string, origNames []string) string {
	if (lang != "typescript" && lang != "javascript") || len(origNames) != 1 || !isWrapperPath(normPath) {
		return symbolID
	}
	if owner, _ := jsWrapperParamOwner(fileNodes, lines, line, origNames[0]); owner != "" {
		return owner
	}
	return symbolID
}
