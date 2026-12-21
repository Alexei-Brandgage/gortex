package contracts

import (
	"strings"
	"testing"

	"github.com/zzet/gortex/internal/graph"
)

func TestTypeScriptRouteTypeArguments(t *testing.T) {
	src := []byte(`import type { FastifyInstance } from 'fastify';

export async function itemRoutes(app: FastifyInstance) {
  app.get<{ Params: { id: string } }>(
    '/items/:id',
    async (req) => ({ id: req.params.id }),
  );

  app.post<{ Params: { id: string }; Body: Array<Partial<Item>>; Reply: Map<string, { ok: boolean }> }>('/items/:id/tags', handler);

  app.put<{ Body: { onDone: () => void; kind: 'a' | 'b' & Brand } }>("/items/:id/kind", handler);

  fastify.delete<{
    Params: { id: string };
  }>(
    ` + "`/items/:id`" + `,
    handler,
  );

  router.patch<Query>('/items', handler);
}
`)
	cs := (&HTTPExtractor{}).Extract("routes/items.ts", src, spanFn("routes/items.ts", "itemRoutes", 3, 21), nil)
	for _, want := range []struct {
		method, path string
		line         int
	}{
		{"GET", "/items/{p1}", 4},
		{"POST", "/items/{p1}/tags", 9},
		{"PUT", "/items/{p1}/kind", 11},
		{"DELETE", "/items/{p1}", 13},
		{"PATCH", "/items", 20},
	} {
		c := flaskFind(cs, want.method, want.path)
		if c == nil {
			t.Fatalf("missing %s %s; got %v", want.method, want.path, contractPaths(cs))
		}
		if c.Line != want.line {
			t.Errorf("%s %s at line %d, want %d", want.method, want.path, c.Line, want.line)
		}
	}
}

func spanFn(file, name string, start, end int) []*graph.Node {
	return []*graph.Node{{ID: file + "::" + name, Name: name, Kind: graph.KindFunction, FilePath: file, StartLine: start, EndLine: end}}
}

func TestTypeScriptRouteTypeArgumentsRejectExpressions(t *testing.T) {
	src := []byte(`function check(app, router, limit, ok) {
  if (app.get < limit && ok > ('/x'.length)) return;
  const a = app.get<limit && ok>('/comparison');
  const b = router.post<x || y>('/or');
  const c = app.put<x == y>('/equality');
  const d = app.get<T>;
  const e = app.delete<{ Params: P }>
  const f = 1;
}
`)
	cs := (&HTTPExtractor{}).Extract("check.ts", src, spanFn("check.ts", "check", 1, 10), nil)
	for _, c := range cs {
		if c.Role == RoleProvider {
			t.Errorf("unexpected route %s from an expression", c.ID)
		}
	}
}

func TestBlankJSRouteTypeArgsKeepsOffsets(t *testing.T) {
	text := "app.get<{\n  Params: { id: string }\n}>('/a')\nx.get<T>('/b')\napp.get<T>"
	got := blankJSRouteTypeArgs(text)
	if len(got) != len(text) || strings.Count(got, "\n") != strings.Count(text, "\n") {
		t.Fatalf("offsets or line breaks changed: %q", got)
	}
	if !strings.HasPrefix(got, "app.get ") || !strings.Contains(got, "('/a')") {
		t.Errorf("type arguments not blanked: %q", got)
	}
	if !strings.Contains(got, "x.get<T>('/b')") {
		t.Errorf("unrecognised receiver changed: %q", got)
	}
	if !strings.HasSuffix(got, "app.get<T>") {
		t.Errorf("type arguments without a call changed: %q", got)
	}
	if blankJSRouteTypeArgs("app.get('/a')") != "app.get('/a')" {
		t.Error("text without type arguments changed")
	}
}

func TestExpressMountPrefixReachesTypedRoute(t *testing.T) {
	src := []byte("const router = express.Router();\nrouter.get<{ Params: { id: string } }>('/:id', handler);\napp.use('/api/items', router);\n")
	if m := jsRouteReceiverRE.FindStringSubmatch("router.get<{ Params: { id: string } }>('/:id', handler);"); m == nil || m[1] != "router" {
		t.Fatalf("receiver of a typed route not recovered: %v", m)
	}
	reg := NewRegistry()
	for _, c := range (&HTTPExtractor{}).Extract("items.ts", src, spanFn("items.ts", "mount", 1, 3), nil) {
		reg.Add(c)
	}
	JoinRouterPrefixes(reg, []string{"items.ts"}, func(string) []byte { return src })
	found := false
	for _, c := range reg.All() {
		if c.ID == "http::GET::/api/items/{p1}" {
			found = true
		}
	}
	if !found {
		t.Fatalf("typed route did not join its mount prefix: %v", reg.All())
	}
}
