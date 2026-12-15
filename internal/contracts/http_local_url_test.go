package contracts

import (
	"sort"
	"testing"
)

func localURLConsumerIDs(t *testing.T, file, src string) []string {
	t.Helper()
	var ids []string
	for _, c := range (&HTTPExtractor{}).Extract(file, []byte(src), nil, nil) {
		if c.Role == RoleConsumer {
			ids = append(ids, c.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func TestLocalURLVar_FetchTemplateWithBaseAndMethod(t *testing.T) {
	src := "import { env } from './env.js';\n\n" +
		"export async function addTag(itemId, tag) {\n" +
		"  const url = `${env.apiBaseUrl}/api/items/${encodeURIComponent(itemId)}/tags`;\n" +
		"  const res = await fetch(url, {\n" +
		"    method: 'POST',\n" +
		"    body: JSON.stringify({ tag }),\n" +
		"  });\n" +
		"  return res.json();\n" +
		"}\n"
	cs := (&HTTPExtractor{}).Extract("src/lib/items.js", []byte(src), nil, nil)
	if len(cs) != 1 {
		t.Fatalf("want 1 consumer, got %d: %+v", len(cs), cs)
	}
	c := cs[0]
	if c.ID != "http::POST::/api/items/{p1}/tags" {
		t.Errorf("ID = %q", c.ID)
	}
	if c.Role != RoleConsumer || c.Meta["framework"] != "fetch" || c.Meta["url_var"] != "url" {
		t.Errorf("unexpected contract: %+v", c)
	}
	if c.Line != 5 {
		t.Errorf("Line = %d, want 5 (the fetch call)", c.Line)
	}
}

func TestLocalURLVar_AxiosVerbAndQueryString(t *testing.T) {
	src := "const axios = require('axios');\n" +
		"let baseUrl = process.env.API_URL;\n" +
		"const listShows = async (clientId, status) => {\n" +
		"  const apiUrl = `${baseUrl}/clients/${clientId}/shows?status=${status}`;\n" +
		"  const res = await axios.get(apiUrl, { timeout: 5000 });\n" +
		"  return res.data;\n" +
		"};\n"
	got := localURLConsumerIDs(t, "functions/sync/index.js", src)
	want := []string{"http::GET::/clients/{p1}/shows"}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestLocalURLVar_PlainStringAndTypeAnnotation(t *testing.T) {
	src := "export async function ping(): Promise<void> {\n" +
		"  const endpoint: string = '/api/health';\n" +
		"  await fetch(endpoint);\n" +
		"}\n"
	got := localURLConsumerIDs(t, "src/ping.ts", src)
	if len(got) != 1 || got[0] != "http::GET::/api/health" {
		t.Errorf("got %v", got)
	}
}

func TestLocalURLVar_ResolvesSameFileBaseConst(t *testing.T) {
	src := "const API = 'https://api.example.com';\n" +
		"async function getUser(id) {\n" +
		"  const url = `${API}/v1/users/${id}`;\n" +
		"  return fetch(url);\n" +
		"}\n"
	cs := (&HTTPExtractor{}).Extract("src/users.js", []byte(src), nil, nil)
	if len(cs) != 1 || cs[0].ID != "http::GET::/v1/users/{p1}" {
		t.Fatalf("got %+v", cs)
	}
	if cs[0].Meta["host"] != "api.example.com" {
		t.Errorf("host = %v, want api.example.com", cs[0].Meta["host"])
	}
}

func TestLocalURLVar_SkipsAmbiguousOrNonLiteral(t *testing.T) {
	cases := map[string]string{
		"reassigned": "async function a(id) {\n" +
			"  let url = `/api/users/${id}`;\n" +
			"  if (id === 'me') url = '/api/me';\n" +
			"  return fetch(url);\n" +
			"}\n",
		"appended": "async function a(q) {\n" +
			"  let url = '/api/search';\n" +
			"  url += '?q=' + q;\n" +
			"  return fetch(url);\n" +
			"}\n",
		"concatenation": "async function a(id) {\n" +
			"  const url = '/api/users/' + id;\n" +
			"  return fetch(url);\n" +
			"}\n",
		"function result": "async function a(id) {\n" +
			"  const url = buildUrl(id);\n" +
			"  return fetch(url);\n" +
			"}\n",
		"parameter": "async function a(url) {\n" +
			"  return fetch(url);\n" +
			"}\n",
		"declared in another function": "function a() {\n" +
			"  const url = '/api/users';\n" +
			"  return url;\n" +
			"}\n" +
			"async function b(url) {\n" +
			"  return fetch(url);\n" +
			"}\n",
		"shadowed in nested block": "async function a(flag) {\n" +
			"  const url = '/api/users';\n" +
			"  if (flag) {\n" +
			"    const url = '/api/admins';\n" +
			"    return fetch(url);\n" +
			"  }\n" +
			"}\n",
		"base only": "async function a() {\n" +
			"  const url = `${process.env.API_URL}`;\n" +
			"  return fetch(url);\n" +
			"}\n",
		"member access": "async function a(cfg) {\n" +
			"  const url = '/api/users';\n" +
			"  return fetch(cfg.url);\n" +
			"}\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			if got := localURLConsumerIDs(t, "src/x.js", src); len(got) != 0 {
				t.Errorf("want no consumer, got %v", got)
			}
		})
	}
}

func TestLocalURLVar_ClosureSeesOuterDeclaration(t *testing.T) {
	src := "async function load(id) {\n" +
		"  const url = `/api/orders/${id}`;\n" +
		"  const go = () => fetch(url, { method: 'DELETE' });\n" +
		"  return go();\n" +
		"}\n"
	got := localURLConsumerIDs(t, "src/orders.js", src)
	if len(got) != 1 || got[0] != "http::DELETE::/api/orders/{p1}" {
		t.Errorf("got %v", got)
	}
}

func TestScanJSStringLiteral(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{`'/a/b';`, "/a/b", true},
		{`"/a/b"`, "/a/b", true},
		{"`/a/${fn({ x: 1 })}/c`;", "/a/${fn({ x: 1 })}/c", true},
		{"`/a/${'}'}/c`", "/a/${'}'}/c", true},
		{"'unterminated\n'", "", false},
		{"foo", "", false},
	}
	for _, tc := range cases {
		got, _, ok := scanJSStringLiteral(tc.in, 0)
		if ok != tc.ok || got != tc.want {
			t.Errorf("scanJSStringLiteral(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSimplifyTemplateURL(t *testing.T) {
	cases := map[string]string{
		"${env.apiBase}/api/items/${encodeURIComponent(id)}/tags": "${env.apiBase}/api/items/${id}/tags",
		"${pick({ a: 1 })}/api/items":                             "${base()}/api/items",
		"${base}/clients/${clientId}/shows?status=${status}":      "${base}/clients/${clientId}/shows",
		"/api/users/${user.id}#top":                               "/api/users/${id}",
		"/api/plain":                                              "/api/plain",
		"https://api.example.com/v1/x?y=1":                        "https://api.example.com/v1/x",
	}
	for in, want := range cases {
		if got := simplifyTemplateURL(in); got != want {
			t.Errorf("simplifyTemplateURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDetectLanguage_ModuleExtensions(t *testing.T) {
	cases := map[string]string{
		"functions/sync/index.mjs": "javascript",
		"lib/legacy.cjs":           "javascript",
		"src/server.mts":           "typescript",
		"src/config.cts":           "typescript",
	}
	for file, want := range cases {
		if got := detectLanguage(file); got != want {
			t.Errorf("detectLanguage(%q) = %q, want %q", file, got, want)
		}
	}
	src := "export const handler = async (id) => {\n" +
		"  const url = `${process.env.API_URL}/api/items/${id}`;\n" +
		"  return fetch(url);\n" +
		"};\n"
	if got := localURLConsumerIDs(t, "functions/sync/index.mjs", src); len(got) != 1 || got[0] != "http::GET::/api/items/{p1}" {
		t.Errorf("index.mjs consumers = %v", got)
	}
}
