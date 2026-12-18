package contracts

import (
	"testing"

	"github.com/zzet/gortex/internal/graph"
)

func httpContract(id string, role Role, repo, file string, meta map[string]any) Contract {
	method, path, _ := splitHTTPContractID(id)
	m := map[string]any{"method": method, "path": path}
	for k, v := range meta {
		m[k] = v
	}
	return Contract{ID: id, Type: ContractHTTP, Role: role, RepoPrefix: repo, WorkspaceID: "ws", ProjectID: "shop",
		FilePath: repo + "/" + file, SymbolID: repo + "/" + file + "::fn", Line: 1, Meta: m}
}

var dropped = map[string]any{MetaBaseDropped: true}

func suffixLinks(r MatchResult) map[string]string {
	out := map[string]string{}
	for _, m := range r.Matched {
		if m.Match == MatchSuffix {
			out[m.Consumer.ID] = m.ContractID
		}
	}
	return out
}

func TestSuffixMatchPairsBaseDroppedConsumer(t *testing.T) {
	reg := NewRegistry()
	reg.Add(httpContract("http::GET::/api/projects/{p1}", RoleProvider, "api", "routes.js", nil))
	reg.Add(httpContract("http::POST::/api/projects", RoleProvider, "api", "routes.js", nil))
	reg.Add(httpContract("http::GET::/api/projects/{p1}", RoleConsumer, "api", "self.js", nil))
	reg.Add(httpContract("http::GET::/projects/{p1}", RoleConsumer, "web", "page.js", dropped))
	r := Match(reg)
	links := suffixLinks(r)
	if links["http::GET::/projects/{p1}"] != "http::GET::/api/projects/{p1}" {
		t.Fatalf("suffix link missing: %v", links)
	}
	for _, m := range r.Matched {
		if m.Match == MatchSuffix && (!m.CrossRepo || m.Provider.RepoPrefix != "api") {
			t.Errorf("unexpected link %+v", m)
		}
	}
	for _, c := range r.OrphanConsumers {
		if c.ID == "http::GET::/projects/{p1}" {
			t.Error("paired consumer still reported as orphan")
		}
	}
	// POST /api/projects stays an orphan provider: nothing calls it.
	found := false
	for _, p := range r.OrphanProviders {
		found = found || p.ID == "http::POST::/api/projects"
	}
	if !found {
		t.Error("unrelated orphan provider was cleared")
	}
}

func TestSuffixMatchNegatives(t *testing.T) {
	reg := NewRegistry()
	reg.Add(httpContract("http::GET::/api/users", RoleProvider, "auth", "users.js", nil))
	reg.Add(httpContract("http::GET::/v2/users", RoleProvider, "core", "users.js", nil))
	reg.Add(httpContract("http::GET::/api/health", RoleProvider, "core", "health.js", nil))
	reg.Add(httpContract("http::GET::/api/items", RoleProvider, "core", "items.js", nil))
	reg.Add(httpContract("http::POST::/api/orders", RoleProvider, "core", "orders.js", nil))
	reg.Add(httpContract("http::GET::/api/{p1}", RoleProvider, "core", "any.js", nil))
	// Two routes end in /users: ambiguous.
	reg.Add(httpContract("http::GET::/users", RoleConsumer, "web", "a.js", dropped))
	// Generic single segment.
	reg.Add(httpContract("http::GET::/health", RoleConsumer, "web", "b.js", dropped))
	// A literal absolute path is not suffix-matched.
	reg.Add(httpContract("http::GET::/items", RoleConsumer, "web", "c.js", nil))
	// Method differs.
	reg.Add(httpContract("http::GET::/orders", RoleConsumer, "web", "d.js", dropped))
	// No literal segment.
	reg.Add(httpContract("http::GET::/{p1}", RoleConsumer, "web", "e.js", dropped))
	reg.Add(httpContract("http::GET::/", RoleConsumer, "web", "f.js", dropped))
	// Not on a segment boundary: /api/items does not end in "/tems".
	reg.Add(httpContract("http::GET::/tems", RoleConsumer, "web", "g.js", dropped))
	// Another project.
	other := httpContract("http::GET::/items", RoleConsumer, "web", "h.js", dropped)
	other.ProjectID = "elsewhere"
	reg.Add(other)
	if links := suffixLinks(Match(reg)); len(links) != 0 {
		t.Fatalf("unexpected suffix links: %v", links)
	}
}

func TestSuffixMatchLeavesExactMatchAlone(t *testing.T) {
	reg := NewRegistry()
	reg.Add(httpContract("http::GET::/items", RoleProvider, "core", "items.js", nil))
	reg.Add(httpContract("http::GET::/api/items", RoleProvider, "core", "items.js", nil))
	reg.Add(httpContract("http::GET::/items", RoleConsumer, "web", "c.js", dropped))
	r := Match(reg)
	if links := suffixLinks(r); len(links) != 0 {
		t.Fatalf("an exactly matched consumer took a suffix link: %v", links)
	}
	if len(r.Matched) != 1 {
		t.Fatalf("matched = %d, want the exact pair only", len(r.Matched))
	}
}

func TestBaseDroppedStampedOnConsumers(t *testing.T) {
	src := []byte(`const API = 'https://api.example.com';
export function load(id, host) {
  fetch(` + "`${API_URL}/projects/${id}`" + `);
  fetch('/projects');
  fetch(` + "`https://${host}/projects`" + `);
  fetch(` + "`${API}/resolved`" + `);
}
`)
	cs := (&HTTPExtractor{}).Extract("web/load.js", src, baseSpanFn("web/load.js", "load", 2, 7), nil)
	want := map[string]bool{"/projects/{p1}": true, "/projects": false, "/resolved": false}
	for _, c := range cs {
		path, _ := c.Meta["path"].(string)
		if exp, ok := want[path]; ok {
			if IsBaseDropped(c) != exp {
				t.Errorf("%s: base_dropped = %v, want %v", c.ID, IsBaseDropped(c), exp)
			}
			delete(want, path)
		}
		if host, _ := c.Meta["host"].(string); host != "" && IsBaseDropped(c) {
			t.Errorf("%s: a URL with a host is not base-dropped", c.ID)
		}
	}
	if len(want) != 0 {
		t.Errorf("consumers not extracted: %v (got %v)", want, contractPaths(cs))
	}
}

func baseSpanFn(file, name string, start, end int) []*graph.Node {
	return []*graph.Node{{ID: file + "::" + name, Name: name, Kind: graph.KindFunction, FilePath: file, StartLine: start, EndLine: end}}
}

func TestWrapperPropagatesBaseDropped(t *testing.T) {
	client := []byte("export async function apiRequest(endpoint, options = {}) {\n  return fetch(`${config.apiUrl}${endpoint}`, options);\n}\n")
	caller := []byte("export function listApps() {\n  return apiRequest('/applications');\n}\n")
	cs := (&HTTPExtractor{}).Extract("web/api.js", client, baseSpanFn("web/api.js", "apiRequest", 1, 3), nil)
	reg := NewRegistry()
	seeded := false
	for _, c := range cs {
		reg.Add(c)
		seeded = seeded || IsBaseDropped(c)
	}
	if !seeded {
		t.Fatalf("wrapper seed not marked base-dropped: %+v", cs)
	}
	g := graph.New()
	g.AddNode(&graph.Node{ID: "web/api.js::apiRequest", Name: "apiRequest", Kind: graph.KindFunction, FilePath: "web/api.js", StartLine: 1, EndLine: 3})
	g.AddNode(&graph.Node{ID: "web/apps.js::listApps", Name: "listApps", Kind: graph.KindFunction, FilePath: "web/apps.js", StartLine: 1, EndLine: 3, Language: "javascript"})
	g.AddEdge(&graph.Edge{From: "web/apps.js::listApps", To: "web/api.js::apiRequest", Kind: graph.EdgeCalls, Line: 2})
	read := func(n *graph.Node) ([]byte, bool) {
		if n.FilePath == "web/apps.js" {
			return caller, true
		}
		return client, true
	}
	added := InlineWrappers(reg, g, read)
	if len(added) != 1 || added[0].ID != "http::GET::/applications" || !IsBaseDropped(added[0]) {
		t.Fatalf("inlined caller should carry base_dropped: %+v", added)
	}
}

func TestWrapperResolvesCallerPathConstant(t *testing.T) {
	client := []byte("export async function apiRequest(endpoint, options = {}) {\n  return fetch(`${config.apiUrl}${endpoint}`, options);\n}\n")
	caller := []byte("const BASE = '/mock-show';\nexport function listAttendees(slug) {\n  return apiRequest(`${BASE}/shows/${slug}/attendees`);\n}\n")
	reg := NewRegistry()
	for _, c := range (&HTTPExtractor{}).Extract("web/api.js", client, baseSpanFn("web/api.js", "apiRequest", 1, 3), nil) {
		c.WorkspaceID, c.ProjectID = "ws", "shop"
		reg.Add(c)
	}
	g := graph.New()
	g.AddNode(&graph.Node{ID: "web/api.js::apiRequest", Name: "apiRequest", Kind: graph.KindFunction, FilePath: "web/api.js", StartLine: 1, EndLine: 3})
	g.AddNode(&graph.Node{ID: "web/shows.js::listAttendees", Name: "listAttendees", Kind: graph.KindFunction, FilePath: "web/shows.js", StartLine: 2, EndLine: 4, Language: "javascript", WorkspaceID: "ws", ProjectID: "shop"})
	g.AddEdge(&graph.Edge{From: "web/shows.js::listAttendees", To: "web/api.js::apiRequest", Kind: graph.EdgeCalls, Line: 3})
	read := func(n *graph.Node) ([]byte, bool) {
		if n.FilePath == "web/shows.js" {
			return caller, true
		}
		return client, true
	}
	added := InlineWrappers(reg, g, read)
	if len(added) != 1 || added[0].ID != "http::GET::/mock-show/shows/{p1}/attendees" {
		t.Fatalf("caller path constant not substituted: %+v", added)
	}
	// Another service's /api/shows/{id}/attendees must not take it by suffix.
	reg.Add(httpContract("http::GET::/api/shows/{p1}/attendees", RoleProvider, "metrics", "reads.ts", nil))
	if links := suffixLinks(Match(reg)); len(links) != 0 {
		t.Fatalf("unexpected suffix links: %v", links)
	}
}

func TestResolveLeadingPathConst(t *testing.T) {
	src := []byte("const A = '/a/';\nlet B = \"/b\";\nconst C = '/c1';\nconst C = '/c2';\nconst U = 'https://x';\n")
	for in, want := range map[string]string{
		"${A}/x":       "/a/x",
		"${B}/y/${id}": "/b/y/${id}",
		"${C}/z":       "${C}/z",
		"${U}/w":       "${U}/w",
		"${D}/v":       "${D}/v",
		"/plain":       "/plain",
	} {
		if got := resolveLeadingPathConst(in, src); got != want {
			t.Errorf("resolveLeadingPathConst(%q) = %q, want %q", in, got, want)
		}
	}
}
