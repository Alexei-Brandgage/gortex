package contracts

import "regexp"

// jsRouteTypeArgsRE finds a route registration whose verb is followed
// directly by a TypeScript type-argument list, as in Fastify's
// `app.get<{ Params: { id: string } }>('/items/:id', ...)`. The receivers
// and verbs are the ones the TS/JS provider patterns recognise.
var jsRouteTypeArgsRE = regexp.MustCompile(`(?:app|router|fastify)\.(?:get|post|put|delete|patch|head|options|all|del)<`)

// maxJSTypeArgsLen bounds the scan for the closing '>'.
const maxJSTypeArgsLen = 4096

// blankJSRouteTypeArgs returns text with each balanced type-argument list
// that sits between a route verb and its '(' replaced by spaces. Offsets and
// line breaks are kept, so the provider patterns, which expect the path
// right after '(', see `app.get   ...   ('/items/:id'` on the same lines.
// A '<' that does not close into a '(' (a comparison such as
// `app.get<limit && ok`) is left as it is.
func blankJSRouteTypeArgs(text string) string {
	locs := jsRouteTypeArgsRE.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text
	}
	var out []byte
	for _, loc := range locs {
		open := loc[1] - 1
		end, ok := jsTypeArgsEnd(text, open)
		if !ok {
			continue
		}
		if out == nil {
			out = []byte(text)
		}
		for i := open; i <= end; i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
	}
	if out == nil {
		return text
	}
	return string(out)
}

// jsTypeArgsEnd returns the offset of the '>' that closes the type-argument
// list opened at text[open] == '<', when only whitespace separates it from a
// '('. Brackets and string literals inside the list are balanced; logical
// operators, statement ends and unbalanced closers mean it is an expression,
// not a type.
func jsTypeArgsEnd(text string, open int) (int, bool) {
	var stack []byte
	limit := min(len(text), open+maxJSTypeArgsLen)
	for i := open; i < limit; i++ {
		c := text[i]
		switch c {
		case '"', '\'', '`':
			j := i + 1
			for j < limit && text[j] != c {
				if text[j] == '\\' {
					j++
				}
				j++
			}
			if j >= limit {
				return 0, false
			}
			i = j
		case '<', '{', '(', '[':
			stack = append(stack, c)
		case '>':
			if i > open && text[i-1] == '=' {
				continue // an arrow in a function type
			}
			if len(stack) == 0 || stack[len(stack)-1] != '<' {
				return 0, false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				k := i + 1
				for k < len(text) && (text[k] == ' ' || text[k] == '\t' || text[k] == '\n' || text[k] == '\r') {
					k++
				}
				return i, k < len(text) && text[k] == '('
			}
		case '}', ')', ']':
			want := map[byte]byte{'}': '{', ')': '(', ']': '['}[c]
			if len(stack) == 0 || stack[len(stack)-1] != want {
				return 0, false
			}
			stack = stack[:len(stack)-1]
		case ';':
			if len(stack) == 0 || stack[len(stack)-1] == '<' {
				return 0, false
			}
		case '&', '|', '=', '!':
			// "&&", "||", "==", "!=", "&=", "|=": an expression. A single
			// '&' or '|' (intersection, union) and "=>" stay types.
			if i+1 < limit && (text[i+1] == '=' || (c != '=' && c != '!' && text[i+1] == c)) {
				return 0, false
			}
		}
	}
	return 0, false
}
