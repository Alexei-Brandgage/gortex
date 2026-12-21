package contracts

import (
	"slices"
	"testing"
)

// The method: property may follow a nested call (JSON.stringify, a helper)
// inside the options object. It still names the call's method.
func TestHTTPExtractor_FetchMethodAfterNestedCall(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{
			name: "body before method",
			src:  "fetch('/api/orders', { body: JSON.stringify(order), method: 'POST' });\n",
			want: "http::POST::/api/orders",
		},
		{
			name: "multi-line, headers helper first",
			src: "await fetch(`${API}/api/items/${id}`, {\n" +
				"  headers: authHeaders(token),\n" +
				"  body: JSON.stringify({ a: f(1) }),\n" +
				"  method: 'PATCH',\n" +
				"});\n",
			want: "http::PATCH::/api/items/{p1}",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ids := fetchConsumerIDs(t, "src/api.js", tc.src)
			if !slices.Equal(ids, []string{tc.want}) {
				t.Fatalf("consumers = %v, want [%s]", ids, tc.want)
			}
		})
	}
}

// A method: belonging to a later, separate call must not be borrowed.
func TestHTTPExtractor_FetchMethodNotBorrowedFromNextCall(t *testing.T) {
	src := "const r = await fetch('/api/items');\n" +
		"await other('/x', { method: 'DELETE' });\n"
	ids := fetchConsumerIDs(t, "src/api.js", src)
	if !slices.Equal(ids, []string{"http::GET::/api/items"}) {
		t.Fatalf("consumers = %v, want [http::GET::/api/items]", ids)
	}
}
