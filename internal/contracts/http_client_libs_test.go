package contracts

import (
	"testing"

	"github.com/zzet/gortex/internal/graph"
)

// extractClientConsumer is a small helper: extract contracts from a non-Go
// source file and return the consumer contracts only.
func clientConsumers(cs []Contract) []Contract {
	var out []Contract
	for _, c := range cs {
		if c.Type == ContractHTTP && c.Role == RoleConsumer {
			out = append(out, c)
		}
	}
	return out
}

// TestClientLib_Python_Requests_CrossRepo_PairsFlaskProvider is the headline
// acceptance: a Python `requests.get("/api/users")` consumer in one repo pairs
// with a Flask provider for the same route in ANOTHER repo behind a shared
// workspace — a cross-repo link with CrossRepo:true.
func TestClientLib_Python_Requests_CrossRepo_PairsFlaskProvider(t *testing.T) {
	// Provider repo: a Flask route.
	provSrc := []byte(`from flask import Flask

app = Flask(__name__)

@app.get('/api/users')
def list_users():
    return []
`)
	provNodes := makeNodes("app.py", []struct {
		name       string
		start, end int
	}{{"list_users", 6, 7}})
	provCs := (&HTTPExtractor{}).Extract("app.py", provSrc, provNodes, nil)
	prov := findContract(t, provCs, "http::GET::/api/users", RoleProvider)

	// Consumer repo: a `requests` client call to the same route.
	consSrc := []byte(`import requests

def fetch_users():
    return requests.get("/api/users")
`)
	consNodes := makeNodes("client.py", []struct {
		name       string
		start, end int
	}{{"fetch_users", 3, 4}})
	consCs := (&HTTPExtractor{}).Extract("client.py", consSrc, consNodes, nil)
	cons := findContract(t, consCs, "http::GET::/api/users", RoleConsumer)
	assertMetaString(t, cons, "method", "GET")
	assertMetaString(t, cons, "path", "/api/users")

	// Stitch them into one registry across two repos in a shared workspace.
	reg := NewRegistry()
	prov.RepoPrefix = "svc-api"
	prov.WorkspaceID = "acme"
	prov.ProjectID = "users"
	cons.RepoPrefix = "webapp"
	cons.WorkspaceID = "acme"
	cons.ProjectID = "users"
	reg.Add(prov)
	reg.Add(cons)

	result := Match(reg)
	if len(result.Matched) != 1 {
		t.Fatalf("expected 1 cross-repo match, got %d (orphanP=%d orphanC=%d)",
			len(result.Matched), len(result.OrphanProviders), len(result.OrphanConsumers))
	}
	m := result.Matched[0]
	if !m.CrossRepo {
		t.Error("expected CrossRepo:true (provider svc-api, consumer webapp)")
	}
	if m.Provider.RepoPrefix != "svc-api" || m.Consumer.RepoPrefix != "webapp" {
		t.Errorf("wrong sides: provider=%s consumer=%s", m.Provider.RepoPrefix, m.Consumer.RepoPrefix)
	}
	if m.ContractID != "http::GET::/api/users" {
		t.Errorf("wrong contract ID: %s", m.ContractID)
	}
}

// TestClientLib_Precision_NoImport_NoConsumer proves the import-resolution gate:
// a local variable named `requests` in a file that never imports the library
// must NOT mint a consumer contract.
func TestClientLib_Precision_NoImport_NoConsumer(t *testing.T) {
	src := []byte(`def fetch():
    requests = make_client()
    return requests.get("/api/users")
`)
	nodes := makeNodes("client.py", []struct {
		name       string
		start, end int
	}{{"fetch", 1, 3}})
	cs := (&HTTPExtractor{}).Extract("client.py", src, nodes, nil)
	if got := clientConsumers(cs); len(got) != 0 {
		t.Fatalf("local `requests` var without `import requests` must not be a consumer, got %d: %v", len(got), routeSummaries(cs))
	}
}

// TestClientLib_Precision_Rust_SurfNotRegistered proves an unregistered crate
// (surf) is ignored even when its call looks like a registered one, and a bare
// `client.get` with no HTTP-client import is also ignored.
func TestClientLib_Precision_Rust_SurfNotRegistered(t *testing.T) {
	src := []byte(`use surf;

async fn fetch(client: &Surf) {
    surf::get("/api/users").await;
    client.get("/api/orders").await;
}
`)
	nodes := makeNodes("client.rs", []struct {
		name       string
		start, end int
	}{{"fetch", 3, 6}})
	cs := (&HTTPExtractor{}).Extract("client.rs", src, nodes, nil)
	if got := clientConsumers(cs); len(got) != 0 {
		t.Fatalf("surf (unregistered) must not mint consumers, got %d: %v", len(got), routeSummaries(cs))
	}
}

// TestClientLib_Python_ConstURL_ResolvesViaStore proves the URL argument is run
// through ResolveEndpointArg: a const-referenced path resolves graph-wide.
func TestClientLib_Python_ConstURL_ResolvesViaStore(t *testing.T) {
	src := []byte(`import requests

URL = "/api/users"

def fetch_users():
    return requests.get(URL)
`)
	nodes := makeNodes("client.py", []struct {
		name       string
		start, end int
	}{{"fetch_users", 5, 6}})

	store := constStore([3]string{"repo/client.py::URL", "URL", "repo/client.py"})
	store.vals["repo/client.py::URL"] = "/api/users"

	cs := (&HTTPExtractor{}).ExtractWithStore("repo/client.py", src, nodes, nil, nil, store, "repo")
	c := findContract(t, cs, "http::GET::/api/users", RoleConsumer)
	assertMetaString(t, c, "path", "/api/users")
}

// TestClientLib_Ruby_Faraday_ImportGated covers a Ruby Faraday consumer (gated
// on `require 'faraday'`) and the negative — a same-shaped call with no require.
func TestClientLib_Ruby_Faraday_ImportGated(t *testing.T) {
	src := []byte(`require 'faraday'

conn = Faraday.new
conn.get('/api/users')
Faraday.get('/api/orders')
`)
	nodes := []*graph.Node{}
	cs := (&HTTPExtractor{}).Extract("client.rb", src, nodes, nil)
	if !hasConsumer(cs, "GET", "/api/users") {
		t.Errorf("expected Faraday conn.get consumer, got %v", routeSummaries(cs))
	}
	if !hasConsumer(cs, "GET", "/api/orders") {
		t.Errorf("expected Faraday.get consumer, got %v", routeSummaries(cs))
	}

	// Negative: no require → no consumer.
	noReq := []byte(`conn = something
conn.get('/api/users')
`)
	if got := clientConsumers((&HTTPExtractor{}).Extract("client.rb", noReq, nil, nil)); len(got) != 0 {
		t.Errorf("ruby without require must not mint a consumer, got %d", len(got))
	}
}

// TestClientLib_PHP_Guzzle_ImportGated covers a PHP Guzzle consumer (gated on
// `use GuzzleHttp\Client` plus a `new Client()` construction).
func TestClientLib_PHP_Guzzle_ImportGated(t *testing.T) {
	src := []byte(`<?php
use GuzzleHttp\Client;

$client = new Client();
$client->get('/api/users');
$client->request('POST', '/api/orders');
`)
	cs := (&HTTPExtractor{}).Extract("client.php", src, nil, nil)
	if !hasConsumer(cs, "GET", "/api/users") {
		t.Errorf("expected Guzzle ->get consumer, got %v", routeSummaries(cs))
	}
	if !hasConsumer(cs, "POST", "/api/orders") {
		t.Errorf("expected Guzzle ->request('POST',…) consumer, got %v", routeSummaries(cs))
	}

	// Negative: no `use GuzzleHttp` import → no consumer.
	noUse := []byte(`<?php
$client = new Client();
$client->get('/api/users');
`)
	if got := clientConsumers((&HTTPExtractor{}).Extract("client.php", noUse, nil, nil)); len(got) != 0 {
		t.Errorf("php without GuzzleHttp use must not mint a consumer, got %d", len(got))
	}
}

// TestClientLib_Java_RestTemplate_ImportGated covers a Java Spring RestTemplate
// consumer (gated on the RestTemplate import + a typed local variable).
func TestClientLib_Java_RestTemplate_ImportGated(t *testing.T) {
	src := []byte(`import org.springframework.web.client.RestTemplate;

class UserClient {
    String fetch() {
        RestTemplate rt = new RestTemplate();
        return rt.getForObject("/api/users", String.class);
    }
}
`)
	cs := (&HTTPExtractor{}).Extract("UserClient.java", src, nil, nil)
	if !hasConsumer(cs, "GET", "/api/users") {
		t.Errorf("expected RestTemplate getForObject consumer, got %v", routeSummaries(cs))
	}

	// Negative: no RestTemplate import → no consumer.
	noImport := []byte(`class UserClient {
    String fetch(Helper rt) {
        return rt.getForObject("/api/users", String.class);
    }
}
`)
	if got := clientConsumers((&HTTPExtractor{}).Extract("UserClient.java", noImport, nil, nil)); len(got) != 0 {
		t.Errorf("java without RestTemplate import must not mint a consumer, got %d", len(got))
	}
}

// TestClientLib_Kotlin_RestTemplate_ImportGated covers a Kotlin Spring
// RestTemplate consumer (gated on the import + a constructed local val).
func TestClientLib_Kotlin_RestTemplate_ImportGated(t *testing.T) {
	src := []byte(`import org.springframework.web.client.RestTemplate

fun fetch(): String {
    val rt = RestTemplate()
    return rt.getForObject("/api/users", String::class.java)
}
`)
	cs := (&HTTPExtractor{}).Extract("Client.kt", src, nil, nil)
	if !hasConsumer(cs, "GET", "/api/users") {
		t.Errorf("expected Kotlin RestTemplate getForObject consumer, got %v", routeSummaries(cs))
	}

	noImport := []byte(`fun fetch(rt: Helper): String {
    return rt.getForObject("/api/users", String::class.java)
}
`)
	if got := clientConsumers((&HTTPExtractor{}).Extract("Client.kt", noImport, nil, nil)); len(got) != 0 {
		t.Errorf("kotlin without RestTemplate import must not mint a consumer, got %d", len(got))
	}
}

// TestClientLib_Scala_Sttp_ImportGated covers an sttp consumer (gated on the
// `import sttp.client3._` import; the URL is an sttp `uri"…"` interpolation).
func TestClientLib_Scala_Sttp_ImportGated(t *testing.T) {
	src := []byte(`import sttp.client3._

val request = basicRequest.get(uri"/api/users")
`)
	cs := (&HTTPExtractor{}).Extract("Client.scala", src, nil, nil)
	if !hasConsumer(cs, "GET", "/api/users") {
		t.Errorf("expected sttp basicRequest.get consumer, got %v", routeSummaries(cs))
	}

	noImport := []byte(`val request = basicRequest.get(uri"/api/users")
`)
	if got := clientConsumers((&HTTPExtractor{}).Extract("Client.scala", noImport, nil, nil)); len(got) != 0 {
		t.Errorf("scala without sttp import must not mint a consumer, got %d", len(got))
	}
}

// hasConsumer reports whether cs contains a consumer contract with the given
// method and path.
func hasConsumer(cs []Contract, method, path string) bool {
	for _, c := range cs {
		if c.Type == ContractHTTP && c.Role == RoleConsumer &&
			c.Meta["method"] == method && c.Meta["path"] == path {
			return true
		}
	}
	return false
}

// unityConsumers returns the consumer contracts minted by the UnityWebRequest
// client library, keyed "METHOD path".
func unityConsumers(cs []Contract) map[string]Contract {
	out := map[string]Contract{}
	for _, c := range clientConsumers(cs) {
		if c.Meta["framework"] == "UnityWebRequest" {
			out[c.Meta["method"].(string)+" "+c.Meta["path"].(string)] = c
		}
	}
	return out
}

// TestClientLib_CSharp_UnityWebRequest_StaticFactories covers every Unity
// factory that takes a URL first, including the Texture / AssetBundle /
// Multimedia download helpers, and a named URL argument.
func TestClientLib_CSharp_UnityWebRequest_StaticFactories(t *testing.T) {
	src := []byte(`using UnityEngine;
using UnityEngine.Networking;

public class ApiClient : MonoBehaviour
{
    IEnumerator Run(WWWForm form, string body)
    {
        yield return UnityWebRequest.Get("/api/users").SendWebRequest();
        yield return UnityWebRequest.Post("/api/users", form).SendWebRequest();
        yield return UnityWebRequest.Put("/api/users/1", body).SendWebRequest();
        yield return UnityWebRequest.Delete("/api/users/1").SendWebRequest();
        yield return UnityWebRequest.Head("/api/health").SendWebRequest();
        yield return UnityWebRequest.PostWwwForm("/api/login", body).SendWebRequest();
        yield return UnityWebRequestTexture.GetTexture("/api/avatar").SendWebRequest();
        yield return UnityWebRequestAssetBundle.GetAssetBundle("/api/bundle").SendWebRequest();
        yield return UnityWebRequestMultimedia.GetAudioClip("/api/clip", AudioType.MPEG).SendWebRequest();
        yield return UnityWebRequest.Get(uri: "/api/named").SendWebRequest();
    }
}
`)
	got := unityConsumers((&HTTPExtractor{}).Extract("ApiClient.cs", src, nil, nil))
	want := []string{
		"GET /api/users", "POST /api/users", "PUT /api/users/1", "DELETE /api/users/1",
		"HEAD /api/health", "POST /api/login", "GET /api/avatar", "GET /api/bundle",
		"GET /api/clip", "GET /api/named",
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Errorf("missing UnityWebRequest consumer %q, got %v", key, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d UnityWebRequest consumers, want %d: %v", len(got), len(want), got)
	}
}

// TestClientLib_CSharp_UnityWebRequest_Constructor covers
// `new UnityWebRequest(url[, verb])` with no verb (GET), a string verb, a
// kHttpVerb constant, and a verb only known at runtime (ANY).
func TestClientLib_CSharp_UnityWebRequest_Constructor(t *testing.T) {
	src := []byte(`using UnityEngine.Networking;

class Client
{
    void Send(string verb)
    {
        var a = new UnityWebRequest("/api/a");
        var b = new UnityWebRequest("/api/b", "PATCH");
        var c = new UnityWebRequest("/api/c", UnityWebRequest.kHttpVerbPOST);
        var d = new UnityWebRequest("/api/d", verb);
    }
}
`)
	got := unityConsumers((&HTTPExtractor{}).Extract("Client.cs", src, nil, nil))
	for _, key := range []string{"GET /api/a", "PATCH /api/b", "POST /api/c", "ANY /api/d"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing UnityWebRequest consumer %q, got %v", key, got)
		}
	}
}

// TestClientLib_CSharp_UnityWebRequest_ConstBaseURL resolves an interpolated
// URL whose base is a same-file const, and stamps the external host.
func TestClientLib_CSharp_UnityWebRequest_ConstBaseURL(t *testing.T) {
	src := []byte(`using UnityEngine.Networking;

class Client
{
    const string BaseUrl = "https://api.example.com";

    UnityWebRequest Fetch(int id)
    {
        return UnityWebRequest.Get($"{BaseUrl}/users/{id}");
    }
}
`)
	cs := (&HTTPExtractor{}).Extract("Client.cs", src, nil, nil)
	got := unityConsumers(cs)
	if len(got) != 1 {
		t.Fatalf("want 1 UnityWebRequest consumer, got %v", routeSummaries(cs))
	}
	for _, c := range got {
		assertMetaString(t, c, "method", "GET")
		assertMetaString(t, c, "path", "/users/{p1}")
		assertMetaString(t, c, "host", "api.example.com")
	}
}

// TestClientLib_CSharp_UnityWebRequest_NoDuplicateHttpClient checks that a
// literal-URL UnityWebRequest call is reported once, under UnityWebRequest,
// while a real HttpClient call in the same file keeps its httpclient contract.
func TestClientLib_CSharp_UnityWebRequest_NoDuplicateHttpClient(t *testing.T) {
	src := []byte(`using System.Net.Http;
using UnityEngine.Networking;

class Client
{
    void Run(HttpClient http)
    {
        UnityWebRequest.Get("/api/users");
        http.GetAsync("/api/orders");
    }
}
`)
	consumers := clientConsumers((&HTTPExtractor{}).Extract("Client.cs", src, nil, nil))
	frameworks := map[string]string{}
	for _, c := range consumers {
		frameworks[c.Meta["path"].(string)] = c.Meta["framework"].(string)
	}
	if len(consumers) != 2 {
		t.Fatalf("want 2 consumers, got %d: %v", len(consumers), frameworks)
	}
	if frameworks["/api/users"] != "UnityWebRequest" {
		t.Errorf("/api/users framework = %q, want UnityWebRequest", frameworks["/api/users"])
	}
	if frameworks["/api/orders"] != "httpclient" {
		t.Errorf("/api/orders framework = %q, want httpclient", frameworks["/api/orders"])
	}
}

// TestClientLib_CSharp_UnityWebRequest_ImportGated checks that without
// `using UnityEngine.Networking;` no UnityWebRequest consumer is minted, and
// that an empty file mints nothing.
func TestClientLib_CSharp_UnityWebRequest_ImportGated(t *testing.T) {
	noImport := []byte(`class Client
{
    void Run(string url) { UnityWebRequest.Get(url); new UnityWebRequest(url, "POST"); }
}
`)
	if got := unityConsumers((&HTTPExtractor{}).Extract("Client.cs", noImport, nil, nil)); len(got) != 0 {
		t.Errorf("C# without the UnityEngine.Networking using must not mint a UnityWebRequest consumer, got %v", got)
	}
	if got := clientConsumers((&HTTPExtractor{}).Extract("Empty.cs", []byte{}, nil, nil)); len(got) != 0 {
		t.Errorf("empty C# file must not mint a consumer, got %d", len(got))
	}
}

// TestClientLib_CSharp_UnityWebRequest_NoRegexFalsePositive checks that a
// Unity file which passes the C# prefilter only because it uses
// UnityWebRequest does not also run the loose HttpClient regex, which would
// read `EditorPrefs.GetString("key")` as a GET consumer.
func TestClientLib_CSharp_UnityWebRequest_NoRegexFalsePositive(t *testing.T) {
	src := []byte(`using UnityEditor;
using UnityEngine.Networking;

class WelcomeScreen
{
    void Load(string url)
    {
        bool seen = EditorPrefs.GetString("Splines.Info.version", "") != "";
        using (var request = UnityWebRequest.Get(url)) { }
    }
}
`)
	if got := clientConsumers((&HTTPExtractor{}).Extract("WelcomeScreen.cs", src, nil, nil)); len(got) != 0 {
		t.Errorf("want no consumers, got %v", routeSummaries(got))
	}
}
