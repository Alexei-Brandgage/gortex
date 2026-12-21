package contracts

import (
	"slices"
	"strconv"
	"strings"
)

// CallSite is one call expression in a file: the callee's name as the call
// edge's target spells it, and the 1-based line the call starts on.
type CallSite struct {
	Target string
	Line   int
}

// WrapperCallSiteInputs lists what the wrapper walk would read from src at
// each call site whose first argument is a literal path: the line, the
// callee's short name, the method from a method: property, and the literal.
// A file's entry list changes exactly when an inlined wrapper consumer it
// owns could appear, move or disappear, without knowing which callees are
// wrappers. The list is sorted and free of duplicates.
func WrapperCallSiteInputs(src []byte, language string, calls []CallSite) []string {
	var out []string
	for _, call := range calls {
		name := WrapperCalleeName(call.Target)
		if name == "" || call.Line <= 0 {
			continue
		}
		arg := extractFirstCallArg(src, call.Line, name, language)
		// The wrapper may read its URL from a later argument (see
		// wrapperShape), so key on the whole argument list whenever any
		// argument is a literal, not only the first.
		args := callArgsAtLine(src, call.Line)
		anyLiteral := arg.Kind == argLiteral
		for _, a := range args {
			anyLiteral = anyLiteral || isQuoted(a)
		}
		if !anyLiteral {
			continue
		}
		out = append(out, strings.Join([]string{strconv.Itoa(call.Line), name, arg.Method, arg.Value, strings.Join(args, "\x01")}, "\x00"))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// WrapperCalleeName reduces a call edge target to the short name the wrapper
// walk matches at the call site: "unresolved::*.request", "pkg/a.ts::request"
// and "pkg/a.ts::client.request@2" all name "request".
func WrapperCalleeName(target string) string {
	name := target
	if i := strings.LastIndex(name, "::"); i >= 0 {
		name = name[i+2:]
	}
	if i := strings.LastIndex(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	if name == "*" {
		return ""
	}
	return name
}
