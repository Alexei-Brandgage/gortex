package contracts

import (
	"slices"
	"testing"
)

// fetchConsumerIDs returns the consumer contract IDs the HTTP extractor emits
// for src, in emission order.
func fetchConsumerIDs(t *testing.T, file, src string) []string {
	t.Helper()
	var ids []string
	for _, c := range (&HTTPExtractor{}).Extract(file, []byte(src), nil, nil) {
		if c.Role == RoleConsumer {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// A fetch whose options object names the method is one call site. The
// explicit-method pattern claims it, so the generic fetch pattern (which
// assumes GET) must not mint a second, GET-shaped consumer for the same call.
func TestHTTPExtractor_FetchExplicitMethod_NoPhantomGET(t *testing.T) {
	cases := []struct {
		name, src, want string
	}{
		{
			name: "single line",
			src:  "fetch('/api/orders', { method: 'POST' });\n",
			want: "http::POST::/api/orders",
		},
		{
			name: "multi-line options with a base template",
			src: "const API_BASE_URL = import.meta.env.VITE_API;\n" +
				"export async function login(email, password) {\n" +
				"  const res = await fetch(`${API_BASE_URL}/auth0-login`, {\n" +
				"    method: 'POST',\n" +
				"    headers: { 'Content-Type': 'application/json' },\n" +
				"  });\n" +
				"  return res.json();\n" +
				"}\n",
			want: "http::POST::/auth0-login",
		},
		{
			name: "DELETE with a path parameter",
			src:  "await fetch(`/api/items/${id}`, { method: \"DELETE\" });\n",
			want: "http::DELETE::/api/items/{p1}",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids := fetchConsumerIDs(t, "src/api.js", tc.src)
			if len(ids) != 1 || ids[0] != tc.want {
				t.Fatalf("consumers = %v, want exactly [%s]", ids, tc.want)
			}
		})
	}
}

// The claim is per call site: a method-less fetch elsewhere in the same file
// still yields its GET consumer, and two explicit-method calls stay distinct.
func TestHTTPExtractor_FetchClaimIsPerCallSite(t *testing.T) {
	src := "async function sync() {\n" +
		"  await fetch('/api/items', { method: 'PUT' });\n" +
		"  const list = await fetch('/api/items');\n" +
		"  await fetch('/api/items/archive', {\n" +
		"    method: 'POST',\n" +
		"  });\n" +
		"}\n"
	ids := fetchConsumerIDs(t, "src/sync.ts", src)
	slices.Sort(ids)
	want := []string{
		"http::GET::/api/items",
		"http::POST::/api/items/archive",
		"http::PUT::/api/items",
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("consumers = %v, want %v", ids, want)
	}
}
