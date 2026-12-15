package indexer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A client module routes every request through one helper that forwards its
// path parameter to fetch. The daemon's contract runtime must expand each
// literal call of the helper into its own consumer, as the legacy reconcile
// pass does.
const (
	wrapperClient = "const API_URL = 'https://api.example.com';\n\nexport function request(path, options = {}) {\n  return fetch(`${API_URL}${path}`, options);\n}\n"
	wrapperItems  = "import { request } from './client';\n\nexport function listItems() {\n  return request('/api/items');\n}\n"
	wrapperOrders = "import { request } from './client';\n\nexport function listOrders() {\n  return request('/api/orders');\n}\n"
)

func assertWrapperColdParity(t *testing.T, f *contractJobFixture, files map[string]string) {
	t.Helper()
	cold := newRouterContractFixture(t, files)
	report, err := cold.job(nil, nil)
	require.NoError(t, err)
	require.True(t, report.Published)
	require.Equal(t, contractIDs(cold.contracts()), contractIDs(f.contracts()))
}

func TestContractRuntimeInlinesWrapperCallers(t *testing.T) {
	files := map[string]string{"client.js": wrapperClient, "items.js": wrapperItems}
	f := newRouterContractFixture(t, files)
	report, err := f.job(nil, nil)
	require.NoError(t, err)
	require.True(t, report.Published)
	nodes := f.contracts()
	require.Contains(t, contractIDs(nodes), "http::GET::/api/items")
	inlined := nodes["http::GET::/api/items"].Meta
	require.Equal(t, "fixture/items.js::listItems", inlined["symbol_id"])
	require.Equal(t, "inlined-wrapper", inlined["contract_meta"].(map[string]any)["framework"])
}

func TestContractRuntimeWrapperCallersFollowEdits(t *testing.T) {
	dynamicOrders := "import { request } from './client';\n\nexport function listOrders(p) {\n  return request(p);\n}\n"
	files := map[string]string{"client.js": wrapperClient, "items.js": wrapperItems, "orders.js": dynamicOrders}
	f := newRouterContractFixture(t, files)
	var cache *contractDeltaCache
	runCachedContractFixture(t, f, &cache)
	ids := contractIDs(f.contracts())
	require.Contains(t, ids, "http::GET::/api/items")
	require.NotContains(t, ids, "http::GET::/api/orders")

	// A caller that starts passing a literal gains its own consumer.
	files["orders.js"] = wrapperOrders
	f.save("orders.js", files["orders.js"])
	runCachedContractFixture(t, f, &cache)
	ids = contractIDs(f.contracts())
	require.Contains(t, ids, "http::GET::/api/orders")
	require.Contains(t, ids, "http::GET::/api/items")
	assertWrapperColdParity(t, f, files)

	// Changing a call site's literal moves its consumer.
	files["items.js"] = "import { request } from './client';\n\nexport function listItems() {\n  return request('/api/products');\n}\n"
	f.save("items.js", files["items.js"])
	runCachedContractFixture(t, f, &cache)
	ids = contractIDs(f.contracts())
	require.Contains(t, ids, "http::GET::/api/products")
	require.NotContains(t, ids, "http::GET::/api/items")
	assertWrapperColdParity(t, f, files)

	// A caller that goes back to a computed argument drops its consumer.
	files["orders.js"] = dynamicOrders
	f.save("orders.js", files["orders.js"])
	runCachedContractFixture(t, f, &cache)
	require.NotContains(t, contractIDs(f.contracts()), "http::GET::/api/orders")
	assertWrapperColdParity(t, f, files)
}

func TestContractRuntimeWrapperSkipsNonLiteralCalls(t *testing.T) {
	files := map[string]string{
		"client.js":  wrapperClient,
		"dynamic.js": "import { request } from './client';\n\nexport function load(kind) {\n  const target = pick(kind);\n  return request(target);\n}\n",
	}
	f := newRouterContractFixture(t, files)
	report, err := f.job(nil, nil)
	require.NoError(t, err)
	require.True(t, report.Published)
	for id, node := range f.contracts() {
		meta, _ := node.Meta["contract_meta"].(map[string]any)
		require.NotEqual(t, "inlined-wrapper", meta["framework"], "%s: a computed argument is not a path", id)
	}
}

// A new file is contract-free on its own; its literal call of the helper is
// what schedules the analysis that emits its consumer, and its removal what
// drops it.
func TestContractRuntimeWrapperCallerFileAddedAndRemoved(t *testing.T) {
	files := map[string]string{"client.js": wrapperClient, "items.js": wrapperItems}
	f := newRouterContractFixture(t, files)
	var cache *contractDeltaCache
	runCachedContractFixture(t, f, &cache)

	files["orders.js"] = wrapperOrders
	f.save("orders.js", files["orders.js"])
	runCachedContractFixture(t, f, &cache)
	require.Contains(t, contractIDs(f.contracts()), "http::GET::/api/orders")
	assertWrapperColdParity(t, f, files)

	delete(files, "orders.js")
	f.remove("orders.js")
	runCachedContractFixture(t, f, &cache)
	require.NotContains(t, contractIDs(f.contracts()), "http::GET::/api/orders")
	assertWrapperColdParity(t, f, files)
}
