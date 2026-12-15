package contracts

import (
	"bytes"
	"regexp"
	"strings"
)

// Injected fetch: local names bound to the global fetch.
//
// Code that wants a testable HTTP client takes fetch as a dependency and
// falls back to the global one:
//
//	const createClient = ({ fetchImpl } = {}) => {
//	  const doFetch = fetchImpl || ((...a) => fetch(...a));
//	  …
//	  return doFetch(`${base}/items/${id}`, { method: 'POST' });
//	};
//
//	const fetchImpl = opts.fetchImpl ?? fetch;
//	async function load(url, fetchFn = fetch) { return fetchFn('/items'); }
//
// Every request then goes through the local name, so the fetch consumer
// patterns never see a `fetch(` call. rewriteFetchAliasCalls finds such
// names and rewrites their call sites in the scan text to the canonical
// `fetch(` (right-aligned, padded with spaces, so offsets and line numbers
// are unchanged). Every fetch-based pass — literal calls, wrapper seeds,
// URL-variable resolution — then treats them as the fetch calls they are.
//
// An alias is recognised only when its value certainly falls back to the
// global fetch:
//
//	const|let|var X = fetch                      (also globalThis/window/self.fetch, .bind(…))
//	const|let|var X = <expr> || fetch            (or ??)
//	const|let|var X = <expr> || ((...a) => fetch(...a))
//	const|let|var X = (...a) => fetch(...a)
//	parameter default:  X = fetch,  { X = fetch }
//
// It is skipped when X is re-assigned or declared again within its scope,
// or when X is shorter than "fetch" (the rewrite must fit in place). Calls
// are rewritten only inside the declaring block (or, for a parameter, the
// function body).

// fetchRefPattern matches a reference to the global fetch.
const fetchRefPattern = `(?:(?:globalThis|window|self)\.)?fetch`

// fetchAliasDeclRe matches `const|let|var X [: Type] =` and ends where the
// initializer begins.
var fetchAliasDeclRe = regexp.MustCompile(`(?:^|[^\w$.])(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*(?::\s*[^=;\n]+?)?=\s*`)

// fetchAliasValueRe matches a whole initializer whose value falls back to
// the global fetch. Group 1/2 are the spread names of a forwarding arrow
// (they must be equal; checked in code).
var fetchAliasValueRe = regexp.MustCompile(`^(?:[^;\n]*?(?:\|\||\?\?)\s*)?(?:` +
	fetchRefPattern + `(?:\.bind\([^()]*\))?` +
	`|\(?\s*\(\s*\.\.\.([A-Za-z_$][\w$]*)\s*\)\s*=>\s*` + fetchRefPattern + `\(\s*\.\.\.([A-Za-z_$][\w$]*)\s*\)\s*\)?` +
	`)\s*;?\s*$`)

// fetchAliasParamRe matches a parameter default `X = fetch` inside a
// parameter list or destructuring pattern.
var fetchAliasParamRe = regexp.MustCompile(`([(,{]\s*)([A-Za-z_$][\w$]*)\s*(?::\s*[^=,(){}]+?)?=\s*` + fetchRefPattern + `\s*([,)}])`)

// fetchAliasBodyStartRe matches what follows a parameter list up to the
// function body's opening brace: an optional TS return type and `=>`.
var fetchAliasBodyStartRe = regexp.MustCompile(`^\s*(?::\s*[^{=;]+?)?\s*(?:=>\s*)?\{`)

// srcMayHaveFetchAlias is the cheap gate for rewriteFetchAliasCalls.
func srcMayHaveFetchAlias(src []byte) bool {
	return bytes.Contains(src, []byte("fetch")) &&
		(fetchAliasDeclRe.Match(src) || fetchAliasParamRe.Match(src)) &&
		len(findFetchAliases(string(src))) > 0
}

// fetchAlias is one local name bound to the global fetch and the text
// range [from, to) in which its calls are rewritten.
type fetchAlias struct {
	name     string
	from, to int
}

// rewriteFetchAliasCalls returns text with every call through a fetch
// alias rewritten to `fetch(`, and whether anything changed.
func rewriteFetchAliasCalls(text string) (string, bool) {
	aliases := findFetchAliases(text)
	if len(aliases) == 0 {
		return text, false
	}
	b := []byte(text)
	changed := false
	for _, a := range aliases {
		callRe := regexp.MustCompile(`(?:^|[^\w$.])(` + regexp.QuoteMeta(a.name) + `[ \t]*)\(`)
		for _, m := range callRe.FindAllStringSubmatchIndex(text[a.from:a.to], -1) {
			start, end := a.from+m[2], a.from+m[3]
			copy(b[start:end], strings.Repeat(" ", end-start-len("fetch"))+"fetch")
			changed = true
		}
	}
	return string(b), changed
}

// findFetchAliases lists the fetch aliases declared in text.
func findFetchAliases(text string) []fetchAlias {
	var out []fetchAlias
	for _, m := range fetchAliasDeclRe.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[2]:m[3]]
		if len(name) < len("fetch") || name == "fetch" {
			continue
		}
		valEnd := strings.IndexAny(text[m[1]:], ";\n")
		if valEnd < 0 {
			valEnd = len(text) - m[1]
		}
		v := fetchAliasValueRe.FindStringSubmatch(text[m[1] : m[1]+valEnd])
		if v == nil || v[1] != v[2] {
			continue
		}
		a := fetchAlias{name: name, from: m[1], to: fetchAliasBlockEnd(text, m[1])}
		if fetchAliasUnambiguous(text, a) {
			out = append(out, a)
		}
	}
	for _, m := range fetchAliasParamRe.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[4]:m[5]]
		if len(name) < len("fetch") || name == "fetch" {
			continue
		}
		from, to, ok := fetchAliasParamBody(text, m[6])
		if !ok {
			continue
		}
		a := fetchAlias{name: name, from: from, to: to}
		if fetchAliasUnambiguous(text, a) {
			out = append(out, a)
		}
	}
	return out
}

// fetchAliasUnambiguous reports whether a.name keeps its fetch value
// throughout its scope [a.from, a.to), which starts after the alias's own
// binding: no other declaration and no re-assignment.
func fetchAliasUnambiguous(text string, a fetchAlias) bool {
	q := regexp.QuoteMeta(a.name)
	declRe := regexp.MustCompile(`(?:^|[^\w$.])(?:const|let|var|function)\s+` + q + `\b`)
	if declRe.MatchString(text[a.from:a.to]) {
		return false
	}
	// `X = …`, `X ||= …` and friends, but not `X ==` or `X =>`.
	assignRe := regexp.MustCompile(`(?:^|[^\w$.])` + q + `\s*(?:[-+*/%|&^?]|\?\?|\|\||&&)?=[^=>]`)
	return !assignRe.MatchString(text[a.from:a.to])
}

// fetchAliasBlockEnd returns the offset of the `}` that closes the block
// containing offset from, or len(text) at top level.
func fetchAliasBlockEnd(text string, from int) int {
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

// fetchAliasParamBody returns the body range of the function whose
// parameter list contains offset at (at or before its closing paren). ok=false when the parameter list or
// a braced body cannot be found (an expression-bodied arrow, say).
func fetchAliasParamBody(text string, at int) (int, int, bool) {
	// Find the `)` closing the parameter list.
	depth := 0
	closeAt := -1
	for i := at; i < len(text) && closeAt < 0; i++ {
		switch text[i] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				closeAt = i
			}
			depth--
		case ';':
			return 0, 0, false
		}
	}
	if closeAt < 0 {
		return 0, 0, false
	}
	loc := fetchAliasBodyStartRe.FindStringIndex(text[closeAt+1:])
	if loc == nil {
		return 0, 0, false
	}
	open := closeAt + 1 + loc[1] // just past `{`
	return open, fetchAliasBlockEnd(text, open), true
}
