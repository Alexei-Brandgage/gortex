package contracts

import (
	"sort"
	"strings"
	"testing"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
)

// wrapperFixture runs the real TS/JS extractor so node spans (including
// nested arrow functions) match what the indexer produces, then resolves
// same-file call edges by name the way the resolver would.
func wrapperFixture(t *testing.T, file, src string) (graph.Store, []*graph.Node) {
	t.Helper()
	ext := languages.NewTypeScriptExtractor()
	r, err := ext.Extract(file, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{}
	for _, n := range r.Nodes {
		if n.Kind == graph.KindFunction || n.Kind == graph.KindMethod {
			byName[n.Name] = n.ID
		}
	}
	for _, e := range r.Edges {
		if e.Kind == graph.EdgeCalls && strings.HasPrefix(e.To, "unresolved::") {
			name := strings.TrimPrefix(e.To, "unresolved::")
			if i := strings.LastIndex(name, "."); i >= 0 {
				name = name[i+1:]
			}
			if id, ok := byName[name]; ok {
				e.To = id
			}
		}
	}
	g := graph.New()
	for _, n := range r.Nodes {
		g.AddNode(n)
	}
	for _, e := range r.Edges {
		g.AddEdge(e)
	}
	return g, r.Nodes
}

func wrapperSeeds(cs []Contract) map[string]string {
	out := map[string]string{}
	for _, c := range cs {
		if c.Role == RoleConsumer && isWrapperPath(c.Meta["path"].(string)) {
			out[c.ID+" "+c.SymbolID] = c.SymbolID
		}
	}
	return out
}

func inlinedPaths(t *testing.T, file, src string) []string {
	t.Helper()
	g, nodes := wrapperFixture(t, file, src)
	reg := NewRegistry()
	for _, c := range (&HTTPExtractor{}).Extract(file, []byte(src), nodes, nil) {
		reg.Add(c)
	}
	read := func(n *graph.Node) ([]byte, bool) {
		if n.FilePath == file {
			return []byte(src), true
		}
		return nil, false
	}
	var got []string
	for _, c := range InlineWrappers(reg, g, read) {
		got = append(got, c.ID+" <- "+c.SymbolID)
	}
	sort.Strings(got)
	return got
}

func TestFetchWrapper_BareParamInNestedClosure(t *testing.T) {
	const file = "src/api.js"
	src := `export async function apiFetch(path, init = {}) {
  const send = (session) => fetch(path, { ...init, headers: withSession(init.headers, session) });
  const first = await send(currentSession());
  return first.ok ? first : send(await renewSession());
}

export async function listUsers() {
  return apiFetch('/api/users');
}

export async function deleteUser(id) {
  return apiFetch(` + "`/api/users/${id}`" + `, { method: 'DELETE' });
}
`
	_, nodes := wrapperFixture(t, file, src)
	seeds := wrapperSeeds((&HTTPExtractor{}).Extract(file, []byte(src), nodes, nil))
	if len(seeds) != 1 {
		t.Fatalf("want one wrapper seed, got %v", seeds)
	}
	for _, sym := range seeds {
		if sym != file+"::apiFetch" {
			t.Errorf("seed bound to %q, want the parameter owner %s::apiFetch", sym, file)
		}
	}

	got := inlinedPaths(t, file, src)
	want := []string{
		"http::DELETE::/api/users/{p1} <- " + file + "::deleteUser",
		"http::GET::/api/users <- " + file + "::listUsers",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("inlined:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFetchWrapper_BareParamDirectAndObjectMethod(t *testing.T) {
	const file = "src/services/client.js"
	src := `export const client = {
  async request(url, options = {}) {
    const response = await fetch(url, { ...options, credentials: 'include' });
    return response;
  },
};

async function send(input, init = {}) {
  return fetch(input, init);
}
`
	_, nodes := wrapperFixture(t, file, src)
	seeds := wrapperSeeds((&HTTPExtractor{}).Extract(file, []byte(src), nodes, nil))
	var owners []string
	for _, sym := range seeds {
		owners = append(owners, sym)
	}
	sort.Strings(owners)
	if len(owners) != 2 || !strings.Contains(owners[0], "::client.request") || !strings.HasSuffix(owners[1], "::send") {
		t.Errorf("want seeds owned by request and send, got %v", owners)
	}
}

func TestFetchWrapper_ConcatenatedBase(t *testing.T) {
	const file = "src/http.ts"
	src := `const BASE = process.env.API_URL;

export function get(path: string): Promise<Response> {
  return fetch(BASE + path);
}

export function loadOrders() {
  return get('/api/orders');
}
`
	got := inlinedPaths(t, file, src)
	if len(got) != 1 || got[0] != "http::GET::/api/orders <- "+file+"::loadOrders" {
		t.Errorf("inlined = %v", got)
	}
}

func TestFetchWrapper_TemplateInClosureBindsOwner(t *testing.T) {
	const file = "src/request.js"
	src := `export async function request(endpoint, options = {}) {
  const attempt = () => fetch(` + "`${config.apiUrl}${endpoint}`" + `, options);
  return attempt();
}

export function me() {
  return request('/api/me');
}
`
	got := inlinedPaths(t, file, src)
	if len(got) != 1 || got[0] != "http::GET::/api/me <- "+file+"::me" {
		t.Errorf("inlined = %v", got)
	}
}

func TestFetchWrapper_NotAWrapper(t *testing.T) {
	cases := map[string]string{
		"local variable": `export async function load() {
  const url = getUrl();
  return fetch(url);
}
`,
		"parameter reassigned": `export async function load(path) {
  path = normalise(path);
  return fetch(path);
}
`,
		"unrelated identifier": `export async function load(id) {
  return fetch(endpoint);
}
`,
		"member fetch": `export async function load(path) {
  return cache.fetch(path);
}
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			_, nodes := wrapperFixture(t, "src/x.js", src)
			if seeds := wrapperSeeds((&HTTPExtractor{}).Extract("src/x.js", []byte(src), nodes, nil)); len(seeds) != 0 {
				t.Errorf("want no wrapper seed, got %v", seeds)
			}
		})
	}
}

func TestJSParamNames(t *testing.T) {
	cases := map[string][]string{
		"path, opts = {}":                      {"path", "opts"},
		"path: string, init?: RequestInit":     {"path", "init"},
		"{ url, method = 'GET' }, ...rest":     {"url", "method", "rest"},
		"input = DEFAULT_URL, { signal } = {}": {"input", "signal"},
		"":                                     nil,
	}
	for in, want := range cases {
		got := jsParamNames(in)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("jsParamNames(%q) = %v, want %v", in, got, want)
		}
	}
}
