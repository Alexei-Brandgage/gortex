package contracts

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zzet/gortex/internal/graph"
)

func TestWrapperCalleeName(t *testing.T) {
	for target, want := range map[string]string{
		"unresolved::request":          "request",
		"unresolved::*.request":        "request",
		"web/api.ts::request":          "request",
		"web/api.ts::client.request@2": "request",
		"unresolved::*":                "",
		"":                             "",
	} {
		require.Equal(t, want, WrapperCalleeName(target), target)
	}
}

func TestWrapperCallSiteInputsKeepsCallsWithLiteralArguments(t *testing.T) {
	src := []byte("function load(id, p) {\n" +
		"  request('/api/items');\n" +
		"  request(`/api/items/${id}`, { method: 'DELETE' });\n" +
		"  request(p);\n" +
		"  request(build(id));\n" +
		"  other();\n" +
		"  request(m, '/api/orders');\n" +
		"}\n")
	calls := []CallSite{
		{Target: "unresolved::request", Line: 2},
		{Target: "unresolved::request", Line: 3},
		{Target: "unresolved::request", Line: 4},
		{Target: "unresolved::request", Line: 5},
		{Target: "unresolved::other", Line: 6},
		{Target: "unresolved::request", Line: 7}, // literal in a later argument
		{Target: "unresolved::request", Line: 2}, // a duplicate edge
		{Target: "unresolved::request", Line: 0}, // no line
	}
	got := WrapperCallSiteInputs(src, "javascript", calls)
	require.Equal(t, []string{
		"2\x00request\x00\x00/api/items\x00'/api/items'",
		"3\x00request\x00DELETE\x00/api/items/${id}\x00`/api/items/${id}`\x01{ method: 'DELETE' }",
		"7\x00request\x00\x00m\x00m\x01'/api/orders'",
	}, got)
}

func TestWrapperCallSiteInputsTrackEdits(t *testing.T) {
	calls := []CallSite{{Target: "unresolved::request", Line: 2}}
	before := WrapperCallSiteInputs([]byte("function f() {\n  request('/a');\n}\n"), "javascript", calls)
	renamed := WrapperCallSiteInputs([]byte("function f() {\n  request('/b');\n}\n"), "javascript", calls)
	computed := WrapperCallSiteInputs([]byte("function f(p) {\n  request(p);\n}\n"), "javascript", calls)
	require.NotEqual(t, before, renamed)
	require.Empty(t, computed)
	require.Empty(t, WrapperCallSiteInputs(nil, "javascript", calls))
}

type wrapperTestGraph struct {
	in    map[string][]*graph.Edge
	nodes map[string]*graph.Node
}

func (g wrapperTestGraph) GetInEdgesByNodeIDs(ids []string) map[string][]*graph.Edge {
	out := map[string][]*graph.Edge{}
	for _, id := range ids {
		out[id] = g.in[id]
	}
	return out
}

func (g wrapperTestGraph) GetNodesByIDs(ids []string) map[string]*graph.Node {
	out := map[string]*graph.Node{}
	for _, id := range ids {
		if n := g.nodes[id]; n != nil {
			out[id] = n
		}
	}
	return out
}

func (g wrapperTestGraph) GetFileNodesByPaths([]string) map[string][]*graph.Node { return nil }

// WrapperCallerContracts reports the callers' consumers without touching the
// registry it seeds from, so the contract runtime decides where they go.
func TestWrapperCallerContractsLeavesRegistryAlone(t *testing.T) {
	reg := NewRegistry()
	reg.Add(Contract{ID: "http::GET::/{p1}", Type: ContractHTTP, Role: RoleConsumer, SymbolID: "web/client.js::request", FilePath: "web/client.js", Meta: map[string]any{"path": "/{p1}", "method": "GET"}})
	g := wrapperTestGraph{
		in: map[string][]*graph.Edge{"web/client.js::request": {
			{From: "web/items.js::listItems", To: "web/client.js::request", Kind: graph.EdgeCalls, Line: 2},
			{From: "web/items.js::listItems", To: "web/client.js::request", Kind: graph.EdgeReferences, Line: 3},
		}},
		nodes: map[string]*graph.Node{
			"web/client.js::request":  {ID: "web/client.js::request", Name: "request", FilePath: "web/client.js"},
			"web/items.js::listItems": {ID: "web/items.js::listItems", Name: "listItems", FilePath: "web/items.js", Language: "javascript", RepoPrefix: "web"},
		},
	}
	src := []byte("export function listItems() {\n  return request('/api/items');\n}\n")
	read := func(n *graph.Node) ([]byte, bool) { return src, n.FilePath == "web/items.js" }
	got := WrapperCallerContracts(reg, g, read)
	require.Len(t, got, 1)
	require.Equal(t, "http::GET::/api/items", got[0].ID)
	require.Equal(t, "web/items.js::listItems", got[0].SymbolID)
	require.Len(t, reg.All(), 1, "the seed registry is not mutated")
	require.Empty(t, WrapperCallerContracts(reg, g, func(*graph.Node) ([]byte, bool) { return nil, false }), "unreadable source yields nothing")
}
