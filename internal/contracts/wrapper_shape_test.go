package contracts

import (
	"sort"
	"strings"
	"testing"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
)

// inlineWrapperIDs indexes src with the JS extractor, seeds wrapperName as a
// fetch wrapper (its fetch at fetchLine) and returns the sorted inlined IDs.
func inlineWrapperIDs(t *testing.T, file, wrapperName string, fetchLine int, src []byte) []string {
	t.Helper()
	r, err := languages.NewJavaScriptExtractor().Extract(file, src)
	if err != nil {
		t.Fatal(err)
	}
	wrapperID := file + "::" + wrapperName
	for _, e := range r.Edges {
		if e.Kind == graph.EdgeCalls && e.To == "unresolved::"+wrapperName {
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
		t.Fatalf("%s wrapper missing from graph", wrapperName)
	}
	reg := NewRegistry()
	reg.Add(Contract{
		ID: "http::GET::/{p1}", Type: ContractHTTP, Role: RoleConsumer,
		SymbolID: wrapperID, FilePath: file, Line: fetchLine,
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
	return ids
}

// A wrapper taking (method, path, ...) reads the URL from its second
// argument and the verb from its first — not `GET /POST`.
func TestInlineWrappers_MethodFirstWrapper(t *testing.T) {
	src := []byte(`const base = process.env.API;

async function call(method, path, token, body) {
  const res = await fetch(base + path, {
    method,
    headers: { authorization: token },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return res.json();
}

async function main() {
  const company = await call('POST', '/client/admin/companies', jwt, { name: 'x' });
  const shows = await call('GET', '/client/admin/shows', jwt);
  await call('PUT', ` + "`/client/admin/shows/${id}`" + `, jwt, {});
}
`)
	got := inlineWrapperIDs(t, "scripts/smoke.js", "call", 4, src)
	want := []string{
		"http::GET::/client/admin/shows",
		"http::POST::/client/admin/companies",
		"http::PUT::/client/admin/shows/{p1}",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("inlined = %v, want %v", got, want)
	}
}

// A method parameter with a literal default applies when the caller omits
// it; an explicit argument overrides it.
func TestInlineWrappers_MethodParamDefault(t *testing.T) {
	src := []byte(`async function call(path, body, bearer, method = 'POST') {
  const res = await fetch(` + "`${config.authBaseUrl}${path}`" + `, {
    method,
    body: method === 'POST' ? JSON.stringify(body) : undefined,
  });
  return res;
}

export async function register(input) {
  return call('/api/auth/register', { email: input.email });
}

export async function listUsers(bearer) {
  return call('/api/users', undefined, bearer, 'GET');
}

export async function forgot(email) {
  await call('/api/auth/forgot-password', { email });
}
`)
	got := inlineWrapperIDs(t, "src/auth/authenticatorClient.js", "call", 2, src)
	want := []string{
		"http::GET::/api/users",
		"http::POST::/api/auth/forgot-password",
		"http::POST::/api/auth/register",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("inlined = %v, want %v", got, want)
	}
}

func TestParseWrapperParam_TypedDefault(t *testing.T) {
	p := parseWrapperParam(`method: 'POST' | 'GET' = 'POST'`)
	if p.Name != "method" || p.Default != "POST" {
		t.Fatalf("got %+v", p)
	}
	if p := parseWrapperParam(`bearer?: string`); p.Name != "bearer" || p.Default != "" {
		t.Fatalf("got %+v", p)
	}
	if p := parseWrapperParam(`{ id }`); p.Name != "" {
		t.Fatalf("destructured param should not be named, got %+v", p)
	}
}
