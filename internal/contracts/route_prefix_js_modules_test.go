package contracts

import (
	"testing"
)

func joinedIDs(t *testing.T, files srcMap) map[string]bool {
	t.Helper()
	reg := NewRegistry()
	extractInto(t, reg, files, "svc", "svc")
	joinRouterFixtureFacts(t, reg, files)
	return idSet(reg)
}

func wantIDs(t *testing.T, ids map[string]bool, want ...string) {
	t.Helper()
	for _, id := range want {
		if !ids[id] {
			t.Errorf("missing %s; got %v", id, keysOfBool(ids))
		}
	}
}

func TestJoinRouterPrefixes_FastifyRegisterNamedImport(t *testing.T) {
	files := srcMap{
		"src/server.ts": `import Fastify from 'fastify';
import { userRoutes } from './routes/users';
import orderRoutes from './routes/orders.js';

const app = Fastify();
await app.register(userRoutes, { prefix: '/api' });
await app.register(orderRoutes, { prefix: '/api/orders' });
await app.listen({ port: 3000 });
`,
		"src/routes/users.ts": `import type { FastifyInstance } from 'fastify';

export async function userRoutes(app: FastifyInstance): Promise<void> {
  app.get('/users/:id', async (req) => {
    return { id: req.params.id };
  });
  app.post(
    '/users',
    { schema: { body: { type: 'object' } } },
    async (req, reply) => reply.code(201).send(req.body),
  );
}
`,
		"src/routes/orders.ts": `export default async function (fastify) {
  fastify.get('/:id', async () => ({}));
}
`,
	}
	ids := joinedIDs(t, files)
	wantIDs(t, ids,
		"http::GET::/api/users/{p1}",
		"http::POST::/api/users",
		"http::GET::/api/orders/{p1}",
	)
	for _, stale := range []string{"http::GET::/users/{p1}", "http::POST::/users", "http::GET::/{p1}"} {
		if ids[stale] {
			t.Errorf("unprefixed %s should have been rewritten", stale)
		}
	}
}

func TestJoinRouterPrefixes_FastifyDynamicImportAndRequire(t *testing.T) {
	files := srcMap{
		"src/server.mjs": `const app = Fastify();
const { ingestRoutes } = await import('./routes/ingest.js');
const reports = require('./routes/reports');
await app.register(ingestRoutes, { prefix: '/api' });
app.register(reports, { prefix: '/client' });
app.register(require('./routes/health'), { prefix: '/ops' });
`,
		"src/routes/ingest.js": `export async function ingestRoutes(app) {
  app.post('/ingest', async () => ({}));
}
`,
		"src/routes/reports.js": `async function reportRoutes(app, opts) {
  app.get('/reports/:id', async () => ({}));
}
module.exports = reportRoutes;
`,
		"src/routes/health/index.js": `module.exports = async (app) => {
  app.get('/health', async () => 'ok');
};
`,
	}
	wantIDs(t, joinedIDs(t, files),
		"http::POST::/api/ingest",
		"http::GET::/client/reports/{p1}",
		"http::GET::/ops/health",
	)
}

func TestJoinRouterPrefixes_FastifyNestedRegisterChains(t *testing.T) {
	files := srcMap{
		"src/app.ts": `import { api } from './api';
app.register(api, { prefix: '/api' });
`,
		"src/api.ts": `import { v1 } from './v1';
export async function api(app) {
  app.register(v1, { prefix: '/v1' });
  // Inline plugin. (Its parameter is named app because the provider
  // regex only recognises app/router/fastify receivers.)
  app.register(async (app) => {
    app.get('/stats', async () => ({}));
  }, { prefix: '/admin' });
}
`,
		"src/v1.ts": `export const v1 = async (app) => {
  app.get('/items', async () => []);
};
`,
	}
	wantIDs(t, joinedIDs(t, files),
		"http::GET::/api/v1/items",
		"http::GET::/api/admin/stats",
	)
}

func TestJoinRouterPrefixes_FastifyLeavesUnmountedAndAmbiguousAlone(t *testing.T) {
	files := srcMap{
		"src/server.ts": `import { a } from './a';
import { shared } from './shared';
app.register(a, { prefix: '/api' });
app.register(shared, { prefix: '/one' });
app.register(shared, { prefix: '/two' });
app.register(rateLimit, { max: 100 });
`,
		// Same function name as the mounted plugin, but a different file:
		// it must not inherit /api.
		"src/b.ts": `export async function a(app) {
  app.get('/b-route', async () => ({}));
}
`,
		"src/a.ts": `export async function a(app) {
  app.get('/a-route', async () => ({}));
}
`,
		"src/shared.ts": `export async function shared(app) {
  app.get('/shared', async () => ({}));
}
`,
		// A test re-registers the plugin under a throwaway prefix; that must
		// neither win nor make the production mount ambiguous.
		"src/a.test.ts": `import { a } from './a';
app.register(a, { prefix: '/scratch' });
`,
	}
	ids := joinedIDs(t, files)
	wantIDs(t, ids, "http::GET::/api/a-route", "http::GET::/b-route", "http::GET::/shared")
	for _, bad := range []string{"http::GET::/api/b-route", "http::GET::/one/shared", "http::GET::/two/shared", "http::GET::/scratch/a-route"} {
		if ids[bad] {
			t.Errorf("unexpected %s", bad)
		}
	}
}

func TestJoinRouterPrefixes_FastifyInstanceVerbs(t *testing.T) {
	files := srcMap{
		"server.js": `const { widgets } = require('./widgets');
fastify.register(widgets, { prefix: '/api' });
`,
		"widgets.js": `async function widgets(fastify) {
  fastify.get('/widgets', async () => []);
  fastify.route({ method: 'DELETE', url: '/widgets/:id', handler: remove });
}
module.exports = { widgets };
`,
	}
	wantIDs(t, joinedIDs(t, files), "http::GET::/api/widgets", "http::DELETE::/api/widgets/{p1}")
}

func TestExtractJSModuleFacts(t *testing.T) {
	src := `import def, { a, b as c } from './x';
import * as ns from './ns';
const { d, e: f } = require('./y');
const g = require('./z');
const { h } = await import('./w.js');

export async function plugin(app: FastifyInstance): Promise<void> {
  app.get('/x', () => '{');
}
const arrow = async (app) => {
  app.get('/y', h);
};
const single = app => {
  app.get('/z', h);
};
export default plugin;
`
	f := extractJSModuleFacts(src)
	wantBind := map[string]JSModuleBinding{
		"def": {"./x", "default"}, "a": {"./x", "a"}, "c": {"./x", "b"},
		"d": {"./y", "d"}, "f": {"./y", "e"}, "g": {"./z", "default"}, "h": {"./w.js", "h"},
	}
	for local, want := range wantBind {
		if got := f.bindings[local]; got != want {
			t.Errorf("binding %s = %+v, want %+v", local, got, want)
		}
	}
	spans := map[string][2]int{}
	for _, fn := range f.funcs {
		spans[fn.Name] = [2]int{fn.Start, fn.End}
	}
	for name, want := range map[string][2]int{"plugin": {7, 9}, "arrow": {10, 12}, "single": {13, 15}} {
		if spans[name] != want {
			t.Errorf("span %s = %v, want %v (all: %v)", name, spans[name], want, spans)
		}
	}
	if f.defExp != "plugin" {
		t.Errorf("default export = %q, want plugin", f.defExp)
	}
}
