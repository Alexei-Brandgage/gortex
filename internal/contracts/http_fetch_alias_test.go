package contracts

import (
	"sort"
	"strings"
	"testing"
)

// consumerIDs runs the HTTP extractor and returns the sorted consumer IDs.
func consumerIDs(t *testing.T, filePath, src string) []string {
	t.Helper()
	h := &HTTPExtractor{}
	var ids []string
	for _, c := range h.Extract(filePath, []byte(src), nil, nil) {
		if c.Role == RoleConsumer {
			ids = append(ids, c.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// TestFetchAliasCalls covers calls made through a local name bound to the
// global fetch, the usual shape of an injectable fetch dependency. Each call
// yields exactly the contracts the same call written as fetch(...) yields.
func TestFetchAliasCalls(t *testing.T) {
	tests := []struct {
		name string
		file string
		src  string
		want []string
	}{
		{
			name: "factory with an injected fetch and a forwarding-arrow fallback",
			file: "src/itemsClient.js",
			src: `const createItemsClient = ({ fetchImpl, base } = {}) => {
  const doFetch = fetchImpl || ((...a) => fetch(...a));
  const list = () => doFetch(` + "`${base}/api/items`" + `);
  const create = (body) => doFetch(` + "`${base}/api/items`" + `, {
    method: 'POST',
    body: JSON.stringify(body),
  });
  return { list, create };
};
module.exports = { createItemsClient };
`,
			// A call with `method:` also yields the GET fallback, exactly
			// as the same call written as fetch(...) does.
			want: []string{"http::GET::/api/items", "http::GET::/api/items", "http::POST::/api/items"},
		},
		{
			name: "nullish fallback to fetch in TypeScript (no fetch( call in the file)",
			file: "src/token.ts",
			src: `export interface TokenOptions { fetchImpl?: typeof fetch }
export async function getToken(opts: TokenOptions) {
  const fetchImpl = opts.fetchImpl ?? fetch;
  const res = await fetchImpl('/oauth/token', { method: 'POST' });
  return res.json();
}
`,
			want: []string{"http::GET::/oauth/token", "http::POST::/oauth/token"},
		},
		{
			name: "plain alias of globalThis.fetch",
			file: "src/health.js",
			src:  "const httpFetch = globalThis.fetch;\nexport const ping = () => httpFetch('/api/health');\n",
			want: []string{"http::GET::/api/health"},
		},
		{
			name: "parameter default",
			file: "src/users.js",
			src:  "export async function loadUser(id, fetchFn = fetch) {\n  return fetchFn(`/api/users/${id}`);\n}\n",
			want: []string{"http::GET::/api/users/{p1}"},
		},
		{
			name: "destructured parameter default",
			file: "src/orders.ts",
			src:  "export const cancel = async (id: string, { fetcher = fetch }: Deps = {}) => {\n  return fetcher(`/api/orders/${id}`, { method: 'DELETE' });\n};\n",
			want: []string{"http::DELETE::/api/orders/{p1}", "http::GET::/api/orders/{p1}"},
		},

		// Negative cases.
		{
			name: "injected function without a fetch fallback",
			file: "src/probe.js",
			src:  "export async function probe({ url, fetchImpl }) {\n  return fetchImpl('/api/probe');\n}\n",
			want: nil,
		},
		{
			name: "alias re-assigned",
			file: "src/reassign.js",
			src:  "let doFetch = fetch;\nif (process.env.MOCK) doFetch = mockFetch;\nexport const go = () => doFetch('/api/x');\n",
			want: nil,
		},
		{
			name: "alias shadowed by an inner declaration",
			file: "src/shadow.js",
			src:  "function outer() {\n  const doFetch = fetch;\n  function inner() {\n    const doFetch = cache.get;\n    return doFetch('/api/y');\n  }\n}\n",
			want: nil,
		},
		{
			name: "call outside the alias's block",
			file: "src/scope.js",
			src:  "function a() {\n  const doFetch = fetch;\n}\nfunction b() {\n  return doFetch('/api/z');\n}\n",
			want: nil,
		},
		{
			name: "value is a fetch call result, not fetch itself",
			file: "src/result.js",
			src:  "async function f() {\n  const response = await fetch(url);\n  return response('/api/w');\n}\n",
			want: nil,
		},
		{
			name: "method call on another object with the alias's name",
			file: "src/member.js",
			src:  "const doFetch = fetch;\nexport const go = () => api.doFetch('/api/v');\n",
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := consumerIDs(t, tt.file, tt.src)
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("consumers = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestRewriteFetchAliasCallsKeepsOffsets pins that the rewrite keeps the
// text's length and line structure, so offsets and line numbers taken from
// the rewritten text still point at the original source.
func TestRewriteFetchAliasCallsKeepsOffsets(t *testing.T) {
	src := "const doFetch = impl || fetch;\nconst a = doFetch ('/one');\n\nconst b = doFetch(\n  '/two');\n"
	got, changed := rewriteFetchAliasCalls(src)
	if !changed {
		t.Fatal("expected a rewrite")
	}
	if len(got) != len(src) || strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Fatalf("rewrite changed length or lines:\n%q\n%q", src, got)
	}
	if !strings.Contains(got, "const a =    fetch('/one')") || !strings.Contains(got, "const b =   fetch(\n") {
		t.Errorf("unexpected rewrite: %q", got)
	}
	if !strings.HasPrefix(got, "const doFetch = impl || fetch;") {
		t.Errorf("declaration must be left alone: %q", got)
	}

	// Names shorter than "fetch" cannot be rewritten in place.
	if _, changed := rewriteFetchAliasCalls("const f = fetch;\nf('/x');\n"); changed {
		t.Error("short alias must be left alone")
	}
}

// TestFetchAliasParity pins that an alias call and the equivalent direct
// fetch call produce the same consumer contracts.
func TestFetchAliasParity(t *testing.T) {
	body := "  return CALL(`${base}/api/things/${id}`, { method: 'PATCH' });\n}\n"
	viaAlias := consumerIDs(t, "src/a.js", "export function patch(id, base, fetchImpl) {\n  const doFetch = fetchImpl || fetch;\n"+strings.ReplaceAll(body, "CALL", "doFetch"))
	direct := consumerIDs(t, "src/b.js", "export function patch(id, base) {\n"+strings.ReplaceAll(body, "CALL", "fetch"))
	if len(direct) == 0 || strings.Join(viaAlias, ",") != strings.Join(direct, ",") {
		t.Errorf("alias = %v, direct = %v", viaAlias, direct)
	}
}
