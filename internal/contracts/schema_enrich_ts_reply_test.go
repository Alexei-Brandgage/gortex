package contracts

import (
	"slices"
	"testing"
)

func providerEnvelope(t *testing.T, file, src, id string) ([]string, map[string]any) {
	t.Helper()
	for _, c := range (&HTTPExtractor{}).Extract(file, []byte(src), nil, nil) {
		if c.Role != RoleProvider || c.ID != id {
			continue
		}
		var names []string
		if env, ok := c.Meta["response_envelope"].([]map[string]any); ok {
			for _, f := range env {
				n, _ := f["name"].(string)
				names = append(names, n)
			}
		}
		return names, c.Meta
	}
	t.Fatalf("provider %s not extracted", id)
	return nil, nil
}

func TestReplyEnvelope_FastifyInlineObject(t *testing.T) {
	src := "import type { FastifyInstance } from 'fastify';\n" +
		"export async function ingestRoutes(app: FastifyInstance) {\n" +
		"  app.post('/ingest', { schema: { body: s } }, async (req, reply) => {\n" +
		"    const env = req.body as BatchEnvelope;\n" +
		"    if (!env) return reply.code(400).send({ error: 'bad', errors: [] });\n" +
		"    const result = await storeBatch(env);\n" +
		"    return reply.code(202).send({\n" +
		"      ack: true,\n" +
		"      batch: result.batchId,\n" +
		"      client_batch_id: env.batch_id ?? null,\n" +
		"      received: result.received,\n" +
		"    });\n" +
		"  });\n" +
		"}\n"
	names, meta := providerEnvelope(t, "src/routes/ingest.ts", src, "http::POST::/ingest")
	want := []string{"ack", "batch", "client_batch_id", "received"}
	if !slices.Equal(names, want) {
		t.Fatalf("envelope = %v, want %v (meta %v)", names, want, meta)
	}
}

func TestReplyEnvelope_SQLRows(t *testing.T) {
	src := "import type { FastifyInstance } from 'fastify';\n" +
		"export async function appReadRoutes(app: FastifyInstance) {\n" +
		"  app.get('/whoami', async (req, reply) => {\n" +
		"    const res = await pool.query(\n" +
		"      `select c.id as client_id, c.name as client_name\n" +
		"         from clients c where c.id = $1`,\n" +
		"      [req.token!.clientId],\n" +
		"    );\n" +
		"    if (res.rowCount === 0) return reply.code(404).send({ error: 'client not found' });\n" +
		"    return res.rows[0];\n" +
		"  });\n" +
		"}\n"
	names, meta := providerEnvelope(t, "src/routes/app-reads.ts", src, "http::GET::/whoami")
	if !slices.Equal(names, []string{"client_id", "client_name"}) {
		t.Fatalf("envelope = %v, want [client_id client_name] (meta %v)", names, meta)
	}
}

func TestReplyEnvelope_ErrorOnlyAndInterpolatedSQLStayEmpty(t *testing.T) {
	src := "app.get('/shows', async (req, reply) => {\n" +
		"  if (!ok) return reply.code(403).send({ error: 'no' });\n" +
		"  const res = await pool.query(`select ${COLS} from shows`);\n" +
		"  return res.rows;\n" +
		"});\n"
	names, _ := providerEnvelope(t, "src/routes/r.js", src, "http::GET::/shows")
	if len(names) != 0 {
		t.Fatalf("envelope = %v, want none", names)
	}
}
