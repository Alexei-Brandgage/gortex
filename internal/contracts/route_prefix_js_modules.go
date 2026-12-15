package contracts

import (
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// JS/TS module-aware route-prefix joining.
//
// The receiver-name join (jsUseMountRE + jsRouteReceiverRE) links a mount to
// a route only through matching variable names. Real Node servers split the
// two across files and connect them with an import:
//
//	// server.ts
//	import { userRoutes } from './routes/users';
//	await app.register(userRoutes, { prefix: '/api' });
//
//	// routes/users.ts
//	export async function userRoutes(app: FastifyInstance) {
//	  app.get('/users/:id', handler);        // served at /api/users/:id
//	}
//
// RouterFileFacts records, per JS/TS file, the module bindings (static and
// dynamic import, require), the named function spans, the default export and
// every Fastify `register(plugin, { prefix })` mount. jsModulePluginPrefixes
// then resolves each mount through its import to a (file, function) plugin
// key and chains nested registers, so a route declared inside a mounted plugin
// function -- whatever its receiver is called -- is joined to its full prefix.

// JSModuleBinding is a local name bound to another module's export:
// `import { a as b } from './x'` binds b -> {Spec: "./x", Export: "a"};
// a default import or `const b = require('./x')` binds Export "default".
type JSModuleBinding struct {
	Spec   string
	Export string
}

// JSFuncSpan is a named function's one-based line span. Name "*" marks an
// anonymous default export (`export default async function (app) {...}`,
// `module.exports = async (app) => {...}`); "@<line>" marks an inline plugin
// function passed straight to register.
type JSFuncSpan struct {
	Name  string
	Start int
	End   int
}

// JSPluginMount is one Fastify `register(plugin, { prefix })` or Express
// `use('/prefix', ..., router)` call. Spec is the module the mounted
// plugin/router comes from ("" for one in the same file) and Export its
// name there ("default" for a default export). Receiver is the object the
// call is made on (`app` in app.use), which is how a mount made at the top
// level of an Express router file chains onto that router's own mount.
type JSPluginMount struct {
	Spec     string
	Export   string
	Prefix   string
	Line     int
	Receiver string
}

// jsModuleFacts is the JS/TS module portion of RouterFacts.
type jsModuleFacts struct {
	bindings map[string]JSModuleBinding
	funcs    []JSFuncSpan
	defExp   string
	mounts   []JSPluginMount
}

var (
	// import X from 'm' / import X, { a, b as c } from 'm' / import { a } from 'm'
	jsImportFromRE = regexp.MustCompile(`(?m)^\s*import\s+(?:type\s+)?([^'"\x60;]*?)\s+from\s+["'\x60]([^"'\x60]+)["'\x60]`)
	// const X = require('m')  /  const X = await import('m')
	jsRequireDefaultRE = regexp.MustCompile(`\b(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*(?:await\s+)?(?:require|import)\(\s*["'\x60]([^"'\x60]+)["'\x60]\s*\)`)
	// const { a, b: c } = require('m')  /  const { a } = await import('m')
	jsRequireDestructRE = regexp.MustCompile(`\b(?:const|let|var)\s*\{([^}]*)\}\s*=\s*(?:await\s+)?(?:require|import)\(\s*["'\x60]([^"'\x60]+)["'\x60]\s*\)`)
	// function NAME( / export async function NAME( / export default function NAME(
	jsFuncDeclRE = regexp.MustCompile(`(?m)(?:^|[^\w$.])(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)\s*(?:<[^>(]*>)?\s*\(`)
	// const NAME = async (app) => {  /  exports.NAME = function (app) {
	jsFuncAssignRE = regexp.MustCompile(`(?m)(?:\b(?:const|let|var)\s+|\b(?:module\.)?exports\.)([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:function\b[^(]*\(|\(|[A-Za-z_$][\w$]*\s*=>)`)
	// export default async function (app) {  /  module.exports = async (app) => {
	jsAnonDefaultRE = regexp.MustCompile(`(?m)(?:\bexport\s+default|\bmodule\.exports\s*=)\s*(?:async\s+)?(?:function\s*\*?\s*\(|\(|[A-Za-z_$][\w$]*\s*=>)`)
	// export default NAME;  /  module.exports = NAME;
	jsNamedDefaultRE = regexp.MustCompile(`(?m)(?:\bexport\s+default|\bmodule\.exports\s*=)\s*(?:async\s+function\s+|function\s+)?([A-Za-z_$][\w$]*)\s*(?:[;(\n]|$)`)
	// X.register(
	jsRegisterCallRE = regexp.MustCompile(`\b[A-Za-z_$][\w$]*\.register\s*\(`)
	// X.use('/prefix', ...)
	jsUseCallRE = regexp.MustCompile(`\b([A-Za-z_$][\w$]*)\.use\s*\(\s*["'\x60]`)
	// a leading string-literal argument (the Express mount path)
	jsLeadingStringRE = regexp.MustCompile(`^["'\x60]([^"'\x60$]*)["'\x60]$`)
	// factory(...) -- a router built by calling a function
	jsFactoryCallRE = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\s*\(`)
	// prefix: '/api'
	jsPrefixPropRE = regexp.MustCompile(`\bprefix\s*:\s*["'\x60]([^"'\x60$]*)["'\x60]`)
	// require('m') / import('m') as a register argument
	jsInlineModuleRE = regexp.MustCompile(`^(?:await\s+)?(?:require|import)\(\s*["'\x60]([^"'\x60]+)["'\x60]\s*\)(?:\.default)?$`)
	jsModIdentRE     = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
)

// isJSModuleFile reports whether a file path is JS/TS source.
func isJSModuleFile(filePath string) bool {
	switch path.Ext(strings.ToLower(filePath)) {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".mts", ".cts":
		return true
	}
	return false
}

// extractJSModuleFacts gathers the module facts of one JS/TS source file.
func extractJSModuleFacts(text string) jsModuleFacts {
	var f jsModuleFacts
	f.bindings = map[string]JSModuleBinding{}

	for _, m := range jsImportFromRE.FindAllStringSubmatch(text, -1) {
		clause, spec := strings.TrimSpace(m[1]), m[2]
		if open := strings.Index(clause, "{"); open >= 0 {
			if def := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(clause[:open]), ",")); jsModIdentRE.MatchString(def) {
				f.bindings[def] = JSModuleBinding{Spec: spec, Export: "default"}
			}
			if closeIdx := strings.Index(clause[open:], "}"); closeIdx > 0 {
				jsBindNamed(f.bindings, clause[open+1:open+closeIdx], spec, " as ")
			}
			continue
		}
		if jsModIdentRE.MatchString(clause) {
			f.bindings[clause] = JSModuleBinding{Spec: spec, Export: "default"}
		}
	}
	for _, m := range jsRequireDefaultRE.FindAllStringSubmatch(text, -1) {
		f.bindings[m[1]] = JSModuleBinding{Spec: m[2], Export: "default"}
	}
	for _, m := range jsRequireDestructRE.FindAllStringSubmatch(text, -1) {
		jsBindNamed(f.bindings, m[1], m[2], ":")
	}

	for _, m := range jsFuncDeclRE.FindAllStringSubmatchIndex(text, -1) {
		if span, ok := jsFuncSpanAt(text, text[m[2]:m[3]], m[1]-1); ok {
			f.funcs = append(f.funcs, span)
		}
	}
	for _, m := range jsFuncAssignRE.FindAllStringSubmatchIndex(text, -1) {
		if span, ok := jsFuncSpanAt(text, text[m[2]:m[3]], m[1]-1); ok {
			f.funcs = append(f.funcs, span)
		}
	}
	if m := jsAnonDefaultRE.FindStringIndex(text); m != nil {
		if span, ok := jsFuncSpanAt(text, "*", m[1]-1); ok {
			f.funcs = append(f.funcs, span)
			f.defExp = "*"
		}
	}
	if f.defExp == "" {
		if m := jsNamedDefaultRE.FindStringSubmatch(text); m != nil && m[1] != "async" && m[1] != "function" {
			f.defExp = m[1]
		}
	}

	src := []byte(text)
	for _, loc := range jsRegisterCallRE.FindAllStringIndex(text, -1) {
		open := loc[1] - 1
		closeIdx := balancedCloseParen(src, open)
		if closeIdx < 0 {
			continue
		}
		plugin, opts := splitFirstArg(text[open+1 : closeIdx])
		pm := jsPrefixPropRE.FindStringSubmatch(opts)
		if pm == nil {
			continue
		}
		mount := JSPluginMount{Prefix: cleanPrefix(pm[1]), Line: lineOfOffset(text, loc[0])}
		switch {
		case jsModIdentRE.MatchString(plugin):
			if b, ok := f.bindings[plugin]; ok {
				mount.Spec, mount.Export = b.Spec, b.Export
			} else {
				mount.Export = plugin
			}
		case jsInlineModuleRE.MatchString(plugin):
			mount.Spec, mount.Export = jsInlineModuleRE.FindStringSubmatch(plugin)[1], "default"
		default:
			// An inline plugin function: register(async (child) => {...}, {prefix}).
			body := strings.Index(text[open:closeIdx], "{")
			if body < 0 || !strings.Contains(plugin, "=>") && !strings.HasPrefix(strings.TrimSpace(plugin), "async function") && !strings.HasPrefix(strings.TrimSpace(plugin), "function") {
				continue
			}
			name := "@" + strconv.Itoa(mount.Line)
			if span, ok := jsFuncSpanAt(text, name, open+1); ok {
				f.funcs = append(f.funcs, span)
				mount.Export = name
			} else {
				continue
			}
		}
		f.mounts = append(f.mounts, mount)
	}
	// Express: app.use('/api/users', auth, userRoutes). The last argument
	// is the mounted router: an imported binding, require('./x') inline, a
	// same-file router variable, or a router factory call.
	for _, loc := range jsUseCallRE.FindAllStringSubmatchIndex(text, -1) {
		open := strings.IndexByte(text[loc[0]:], '(') + loc[0]
		closeIdx := balancedCloseParen(src, open)
		if closeIdx < 0 {
			continue
		}
		var args []string
		for rest := text[open+1 : closeIdx]; strings.TrimSpace(rest) != ""; {
			var a string
			a, rest = splitFirstArg(rest)
			args = append(args, a)
		}
		if len(args) < 2 {
			continue
		}
		pm := jsLeadingStringRE.FindStringSubmatch(args[0])
		if pm == nil {
			continue
		}
		mount := JSPluginMount{
			Prefix:   cleanPrefix(pm[1]),
			Line:     lineOfOffset(text, loc[0]),
			Receiver: text[loc[2]:loc[3]],
		}
		ref := args[len(args)-1]
		if m := jsInlineModuleRE.FindStringSubmatch(ref); m != nil {
			mount.Spec, mount.Export = m[1], "default"
		} else {
			if m := jsFactoryCallRE.FindStringSubmatch(ref); m != nil && strings.HasSuffix(ref, ")") {
				ref = m[1]
			}
			if !jsModIdentRE.MatchString(ref) {
				continue
			}
			if b, ok := f.bindings[ref]; ok {
				mount.Spec, mount.Export = b.Spec, b.Export
			} else {
				mount.Export = ref
			}
		}
		f.mounts = append(f.mounts, mount)
	}

	sort.Slice(f.funcs, func(i, j int) bool {
		if f.funcs[i].Start != f.funcs[j].Start {
			return f.funcs[i].Start < f.funcs[j].Start
		}
		return f.funcs[i].End > f.funcs[j].End
	})
	return f
}

// jsBindNamed records `a, b as c` (import) or `a, b: c` (destructuring)
// specifiers as bindings into spec.
func jsBindNamed(into map[string]JSModuleBinding, list, spec, renameSep string) {
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "type "))
		if part == "" {
			continue
		}
		exported, local := part, part
		if i := strings.Index(part, renameSep); i >= 0 {
			exported = strings.TrimSpace(part[:i])
			local = strings.TrimSpace(part[i+len(renameSep):])
		}
		if i := strings.Index(local, "="); i >= 0 { // destructuring default
			local = strings.TrimSpace(local[:i])
		}
		if jsModIdentRE.MatchString(exported) && jsModIdentRE.MatchString(local) {
			into[local] = JSModuleBinding{Spec: spec, Export: exported}
		}
	}
}

// jsFuncSpanAt finds the body of the function whose header starts scanning at
// from (at or before its parameter list) and returns its line span. Only
// brace bodies count: an expression-bodied arrow cannot declare routes.
func jsFuncSpanAt(text, name string, from int) (JSFuncSpan, bool) {
	if from < 0 || from >= len(text) {
		return JSFuncSpan{}, false
	}
	// A header regex that ended on `x =>` leaves from on the '>'.
	if text[from] == '>' && from > 0 && text[from-1] == '=' {
		from--
	}
	open := strings.IndexByte(text[from:], '(')
	arrow := strings.Index(text[from:], "=>")
	i := from
	if open >= 0 && (arrow < 0 || open < arrow) {
		closeIdx := balancedCloseParen([]byte(text), from+open)
		if closeIdx < 0 {
			return JSFuncSpan{}, false
		}
		i = closeIdx + 1
	}
	// Skip a return-type annotation and the arrow up to the body brace;
	// give up at a statement end.
	for ; i < len(text); i++ {
		c := text[i]
		if c == '{' {
			break
		}
		if c == ';' {
			return JSFuncSpan{}, false
		}
		if c == '=' && i+1 < len(text) && text[i+1] == '>' {
			j := i + 2
			for j < len(text) && (text[j] == ' ' || text[j] == '\t' || text[j] == '\n' || text[j] == '\r') {
				j++
			}
			if j >= len(text) || text[j] != '{' {
				return JSFuncSpan{}, false
			}
			i = j
			break
		}
	}
	if i >= len(text) {
		return JSFuncSpan{}, false
	}
	end := jsModMatchBrace(text, i)
	if end < 0 {
		return JSFuncSpan{}, false
	}
	return JSFuncSpan{Name: name, Start: lineOfOffset(text, from), End: lineOfOffset(text, end)}, true
}

// jsModMatchBrace returns the offset of the `}` closing the `{` at open,
// skipping string, template and comment bodies.
func jsModMatchBrace(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch c := text[i]; c {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		case '"', '\'', '`':
			for i++; i < len(text) && text[i] != c; i++ {
				if text[i] == '\\' {
					i++
				} else if c != '`' && text[i] == '\n' {
					break
				}
			}
		case '/':
			if i+1 < len(text) && text[i+1] == '/' {
				for i < len(text) && text[i] != '\n' {
					i++
				}
			} else if i+1 < len(text) && text[i+1] == '*' {
				if end := strings.Index(text[i+2:], "*/"); end >= 0 {
					i += end + 3
				} else {
					return -1
				}
			}
		}
	}
	return -1
}

// jsPluginKey identifies a plugin function: its file and name.
type jsPluginKey struct {
	file string
	fn   string
}

// isJSTestFile reports whether a path is a test/spec file, whose mounts
// rebuild a plugin under a throwaway app and say nothing about production
// paths.
func isJSTestFile(p string) bool {
	p = strings.ToLower(p)
	if strings.Contains(p, "/__tests__/") || strings.Contains(p, "/test/") || strings.Contains(p, "/tests/") {
		return true
	}
	base := path.Base(p)
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}

// resolveJSModule maps an import specifier in fromFile to a file in facts.
// Only relative specifiers resolve; packages and aliases do not.
func resolveJSModule(fromFile, spec string, facts map[string]RouterFacts) string {
	if !strings.HasPrefix(spec, ".") {
		return ""
	}
	base := path.Join(path.Dir(strings.ReplaceAll(fromFile, "\\", "/")), spec)
	var candidates []string
	if ext := path.Ext(base); ext != "" {
		candidates = append(candidates, base)
		// TS ESM imports name the emitted file: './users.js' is users.ts.
		stem := strings.TrimSuffix(base, ext)
		switch ext {
		case ".js", ".jsx", ".mjs", ".cjs":
			for _, e := range []string{".ts", ".tsx", ".mts", ".cts"} {
				candidates = append(candidates, stem+e)
			}
		}
	}
	for _, e := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts"} {
		candidates = append(candidates, base+e)
	}
	for _, e := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"} {
		candidates = append(candidates, base+"/index"+e)
	}
	for _, c := range candidates {
		if _, ok := facts[c]; ok {
			return c
		}
	}
	return ""
}

// innermostJSFunc returns the innermost function span containing line,
// ignoring the span named skip, or nil. funcs is sorted by Start ascending.
func innermostJSFunc(funcs []JSFuncSpan, line int, skip string) *JSFuncSpan {
	var best *JSFuncSpan
	for i := range funcs {
		f := &funcs[i]
		if f.Name != skip && f.Start <= line && line <= f.End {
			if best == nil || f.Start >= best.Start {
				best = f
			}
		}
	}
	return best
}

// jsModulePluginPrefixes resolves every register mount across the snapshot
// to a plugin key and computes each plugin's full prefix, chaining a mount
// made inside another mounted plugin. A plugin mounted under two different
// prefixes in non-test code is ambiguous and left out.
func jsModulePluginPrefixes(paths []string, facts map[string]RouterFacts) map[jsPluginKey]string {
	type edge struct {
		prefix string
		parent jsPluginKey
	}
	edges := map[jsPluginKey][]edge{}
	for _, file := range paths {
		f := facts[file]
		if len(f.JSMounts) == 0 || isJSTestFile(file) {
			continue
		}
		for _, m := range f.JSMounts {
			target := file
			if m.Spec != "" {
				target = resolveJSModule(file, m.Spec, facts)
				if target == "" {
					continue
				}
			}
			fn := m.Export
			if fn == "default" {
				fn = facts[target].JSDefaultExport
				if fn == "" {
					continue
				}
			}
			// The function the register call sits in; an inline plugin's
			// own span starts on the mount line and is not its parent.
			var parent jsPluginKey
			if enc := innermostJSFunc(f.JSFuncs, m.Line, m.Export); enc != nil {
				parent = jsPluginKey{file: file, fn: enc.Name}
			} else if m.Receiver != "" {
				// A top-level router.use('/x', child) in a router file:
				// the child sits under wherever this file's router is
				// mounted.
				parent = jsPluginKey{file: file, fn: m.Receiver}
			}
			key := jsPluginKey{file: target, fn: fn}
			edges[key] = append(edges[key], edge{prefix: m.Prefix, parent: parent})
		}
	}

	out := map[jsPluginKey]string{}
	var resolve func(key jsPluginKey, seen map[jsPluginKey]bool) (string, bool)
	resolve = func(key jsPluginKey, seen map[jsPluginKey]bool) (string, bool) {
		if seen[key] {
			return "", false
		}
		seen[key] = true
		defer delete(seen, key)
		var found string
		ok := false
		for _, e := range edges[key] {
			full := e.prefix
			if _, mounted := edges[e.parent]; mounted && e.parent.fn != "" {
				parentPrefix, pok := resolve(e.parent, seen)
				if !pok {
					return "", false
				}
				full = joinPaths(parentPrefix, e.prefix)
			}
			if ok && full != found {
				return "", false
			}
			found, ok = full, true
		}
		return found, ok
	}
	for key := range edges {
		if p, ok := resolve(key, map[jsPluginKey]bool{}); ok && p != "" {
			out[key] = p
		}
	}
	return out
}

// jsPluginPrefixForRoute returns the prefix of the innermost mounted plugin
// function enclosing a route line, walking outward so a route nested in a
// helper inside the plugin still inherits it. Failing that, a route declared
// on a receiver that is itself a mounted router (`router.post(...)` in a file
// whose `module.exports = router` is mounted with app.use) takes that
// router's prefix.
func jsPluginPrefixForRoute(file string, line int, receiver string, f RouterFacts, plugins map[jsPluginKey]string) (string, bool) {
	if len(plugins) == 0 {
		return "", false
	}
	var enclosing []JSFuncSpan
	for _, fn := range f.JSFuncs {
		if fn.Start <= line && line <= fn.End {
			enclosing = append(enclosing, fn)
		}
	}
	for i := len(enclosing) - 1; i >= 0; i-- {
		if p, ok := plugins[jsPluginKey{file: file, fn: enclosing[i].Name}]; ok {
			return p, true
		}
	}
	if receiver != "" {
		if p, ok := plugins[jsPluginKey{file: file, fn: receiver}]; ok {
			return p, true
		}
	}
	return "", false
}
