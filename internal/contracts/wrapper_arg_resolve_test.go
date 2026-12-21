package contracts

import (
	"sort"
	"strings"
	"testing"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
)

// TestExtractFirstCallArg_ResolvesURLVarsAndBuilders covers wrapper call
// sites whose URL sits one step away from the call: a local variable bound
// to literals, or a same-file URL builder.
func TestExtractFirstCallArg_ResolvesURLVarsAndBuilders(t *testing.T) {
	tests := []struct {
		name       string
		src        string
		line       int
		wantKind   argKind
		wantValue  string
		wantMethod string
	}{
		{
			name:      "local template variable",
			src:       "async function getItem(id) {\n  const url = `${API}/items/${id}`;\n  return api.request(url);\n}\n",
			line:      3,
			wantKind:  argLiteral,
			wantValue: "${API}/items/${id}",
		},
		{
			name:      "local variable, query string dropped",
			src:       "async function listItems(owner) {\n  const url = `${API}/items?owner=${encodeURIComponent(owner)}`;\n  return api.request(url);\n}\n",
			line:      3,
			wantKind:  argLiteral,
			wantValue: "${API}/items",
		},
		{
			name:      "local variable built from a literal-only concatenation",
			src:       "async function listAssets(a, b) {\n  const url = `${API}/assets/list`\n    + `?a=${a}`\n    + `&b=${b}`;\n  return api.request(url);\n}\n",
			line:      5,
			wantKind:  argLiteral,
			wantValue: "${API}/assets/list",
		},
		{
			name:      "variable in the enclosing function, call in a closure",
			src:       "function useItems(filters) {\n  const url = `${API}/items${qs ? `?${qs}` : ''}`;\n  return useQuery({\n    queryFn: async () => {\n      const res = await api.request(url);\n      return res.json();\n    },\n  });\n}\n",
			line:      5,
			wantKind:  argLiteral,
			wantValue: "${API}/items",
		},
		{
			name:       "arrow builder with a default suffix",
			src:        "const itemUrl = (id, suffix = '') => `${API}/items/${id}/lock${suffix}`;\n\nexport const lock = async (id) => {\n  return api.request(itemUrl(id), { method: 'POST' });\n};\n",
			line:       4,
			wantKind:   argLiteral,
			wantValue:  "${API}/items/${id}/lock",
			wantMethod: "POST",
		},
		{
			name:       "arrow builder with a literal suffix argument",
			src:        "const itemUrl = (id, suffix = '') => `${API}/items/${id}/lock${suffix}`;\n\nexport const beat = async (itemId) => {\n  return api.request(itemUrl(itemId, '/heartbeat'), { method: 'PUT' });\n};\n",
			line:       4,
			wantKind:   argLiteral,
			wantValue:  "${API}/items/${id}/lock/heartbeat",
			wantMethod: "PUT",
		},
		{
			name:       "multi-line builder with a template argument",
			src:        "const jobsUrl = (id, suffix = '') =>\n  `${API}/items/${encodeURIComponent(id)}/jobs${suffix}`;\n\nexport async function start(id, jobId) {\n  return api.request(jobsUrl(id, `/${encodeURIComponent(jobId)}/start`), { method: 'POST' });\n}\n",
			line:       5,
			wantKind:   argLiteral,
			wantValue:  "${API}/items/${id}/jobs/${jobId}/start",
			wantMethod: "POST",
		},
		{
			name:      "function-declared builder",
			src:       "function userUrl(id) {\n  return `/users/${id}`;\n}\nexport function load(id) {\n  return api.request(userUrl(id));\n}\n",
			line:      5,
			wantKind:  argLiteral,
			wantValue: "/users/${id}",
		},
		{
			name:      "literal call arg keeps its simplified shape",
			src:       "function f(id) {\n  return api.request(`${API}/items/${encodeURIComponent(id)}?x=1`);\n}\n",
			line:      2,
			wantKind:  argLiteral,
			wantValue: "${API}/items/${id}",
		},

		{
			name:     "base plus forwarded path is a wrapper hop",
			src:      "const get = async (path) => {\n  return api.request(`${cfg.apiUrl}${path}`, { headers });\n};\n",
			line:     2,
			wantKind: argBareParam,
		},
		{
			name:      "base plus a literal segment and a param stays a literal",
			src:       "const get = async (id) => {\n  return api.request(`${cfg.apiUrl}/items/${id}`);\n};\n",
			line:      2,
			wantKind:  argLiteral,
			wantValue: "${cfg.apiUrl}/items/${id}",
		},
		{
			name:      "a single hole after a literal slash stays a literal",
			src:       "const get = async (id) => {\n  return api.request(`/${id}`);\n};\n",
			line:      2,
			wantKind:  argLiteral,
			wantValue: "/${id}",
		},

		// Negative cases: the original classification is kept.
		{
			name:     "the caller's own parameter stays a wrapper hop",
			src:      "async function get(path) {\n  return api.request(path);\n}\n",
			line:     2,
			wantKind: argBareParam,
		},
		{
			name:     "re-assigned variable is not resolved",
			src:      "async function getItem(id) {\n  let url = `${API}/items`;\n  if (id) url = `${API}/items/${id}`;\n  return api.request(url);\n}\n",
			line:     4,
			wantKind: argBareParam,
		},
		{
			name:     "variable bound to a non-literal expression",
			src:      "async function getItem(id) {\n  const url = `${API}/items` + suffix;\n  return api.request(url);\n}\n",
			line:     3,
			wantKind: argBareParam,
		},
		{
			name:     "builder declared twice",
			src:      "const itemUrl = (id) => `/items/${id}`;\nfunction other() {\n  const itemUrl = (id) => `/other/${id}`;\n}\nfunction f(id) {\n  return api.request(itemUrl(id));\n}\n",
			line:     6,
			wantKind: argUnknown,
		},
		{
			name:     "builder whose body is not a single literal",
			src:      "const itemUrl = (id) => API + '/items/' + id;\nfunction f(id) {\n  return api.request(itemUrl(id));\n}\n",
			line:     3,
			wantKind: argUnknown,
		},
		{
			name:     "builder called without a required argument",
			src:      "const itemUrl = (id, suffix) => `/items/${id}${suffix}`;\nfunction f(id) {\n  return api.request(itemUrl(id));\n}\n",
			line:     3,
			wantKind: argUnknown,
		},
		{
			name:     "builder with a destructured parameter",
			src:      "const itemUrl = ({ id }) => `/items/${id}`;\nfunction f(id) {\n  return api.request(itemUrl({ id }));\n}\n",
			line:     3,
			wantKind: argUnknown,
		},
		{
			name:     "two builder calls combined are not one call",
			src:      "const a = (id) => `/a/${id}`;\nconst b = (id) => `/b/${id}`;\nfunction f(id) {\n  return api.request(a(id) + b(id));\n}\n",
			line:     4,
			wantKind: argUnknown,
		},
		{
			name:     "imported builder (not declared in the file)",
			src:      "import { itemUrl } from './urls';\nfunction f(id) {\n  return api.request(itemUrl(id));\n}\n",
			line:     3,
			wantKind: argUnknown,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractFirstCallArg([]byte(tt.src), tt.line, "request", "javascript")
			if got.Kind != tt.wantKind {
				t.Fatalf("Kind: want %v, got %v (value %q)", tt.wantKind, got.Kind, got.Value)
			}
			if tt.wantKind == argLiteral && got.Value != tt.wantValue {
				t.Errorf("Value: want %q, got %q", tt.wantValue, got.Value)
			}
			if got.Method != tt.wantMethod {
				t.Errorf("Method: want %q, got %q", tt.wantMethod, got.Method)
			}
		})
	}
}

// TestExtractFirstCallArg_NonJSUnchanged pins that resolution is scoped to
// the JS/TS family: a Go caller passing a local keeps the bare-ident shape.
func TestExtractFirstCallArg_NonJSUnchanged(t *testing.T) {
	src := "func f() {\n\turl := \"/v1/users\"\n\treturn request(url)\n}\n"
	got := extractFirstCallArg([]byte(src), 3, "request", "go")
	if got.Kind != argBareParam {
		t.Fatalf("Kind: want argBareParam, got %v", got.Kind)
	}
}

// TestInlineWrappers_ResolvesCallerURLVarsAndBuilders runs the full wrapper
// pipeline over a file whose callers pass a local URL variable and a URL
// builder call to the wrapper.
func TestInlineWrappers_ResolvesCallerURLVarsAndBuilders(t *testing.T) {
	const file = "web/src/items.js"
	src := []byte(`const API = import.meta.env.VITE_API;

async function apiRequest(path, options = {}) {
  return fetch(` + "`${API}${path}`" + `, options);
}

const lockUrl = (id, suffix = '') => ` + "`/items/${id}/lock${suffix}`" + `;

export async function listItems(owner) {
  const url = ` + "`/items?owner=${owner}`" + `;
  return apiRequest(url);
}

export async function releaseLock(id) {
  return apiRequest(lockUrl(id, '/release'), { method: 'DELETE' });
}

export async function forward(path) {
  return apiRequest(path);
}
`)

	ext := languages.NewJavaScriptExtractor()
	r, err := ext.Extract(file, src)
	if err != nil {
		t.Fatal(err)
	}
	wrapperID := file + "::apiRequest"
	for _, e := range r.Edges {
		if e.Kind == graph.EdgeCalls && e.To == "unresolved::apiRequest" {
			e.To = wrapperID
		}
	}
	g := graph.New()
	for _, n := range r.Nodes {
		g.AddNode(n)
	}
	for _, e := range r.Edges {
		g.AddEdge(e)
	}
	if g.GetNode(wrapperID) == nil {
		t.Fatal("apiRequest wrapper missing from graph")
	}

	reg := NewRegistry()
	reg.Add(Contract{
		ID: "http::GET::/{p1}", Type: ContractHTTP, Role: RoleConsumer,
		SymbolID: wrapperID, FilePath: file, Line: 4,
		Meta: map[string]any{"path": "/{p1}", "method": "GET"},
	})
	read := func(n *graph.Node) ([]byte, bool) {
		if n.FilePath == file {
			return src, true
		}
		return nil, false
	}

	var ids []string
	for _, c := range InlineWrappers(reg, g, read) {
		ids = append(ids, c.ID)
	}
	sort.Strings(ids)
	want := []string{"http::DELETE::/items/{p1}/lock/release", "http::GET::/items"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("inlined contracts = %v, want %v", ids, want)
	}
}
