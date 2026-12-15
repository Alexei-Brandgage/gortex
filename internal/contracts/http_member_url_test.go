package contracts

import (
	"testing"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
)

// csharpMemberStore extracts each C# file with the real C# extractor and
// indexes every field / property / constant node by name, standing in for
// the graph store a multi-file index would supply.
func csharpMemberStore(t *testing.T, files map[string]string) *fakeEndpointStore {
	t.Helper()
	s := &fakeEndpointStore{nodes: map[string][]*graph.Node{}, vals: map[string]string{}}
	for path, src := range files {
		res, err := languages.NewCSharpExtractor().Extract(path, []byte(src))
		if err != nil {
			t.Fatalf("extract %s: %v", path, err)
		}
		for _, n := range res.Nodes {
			if n.Kind == graph.KindField || n.Kind == graph.KindConstant {
				s.nodes[n.Name] = append(s.nodes[n.Name], n)
			}
		}
	}
	return s
}

func unityConsumersWithStore(t *testing.T, path, src string, store EndpointConstStore) map[string]Contract {
	t.Helper()
	return unityConsumers((&HTTPExtractor{}).ExtractWithStore(path, []byte(src), nil, nil, nil, store, ""))
}

const memberURLSettingsSrc = `using UnityEngine;

public class ServiceSettings : ScriptableObject
{
    [SerializeField] string _serverRoot = "";

    string _eventsUrl;
    string _uploadUrl;
    string _itemUrl;

    public string EventsUrl => _eventsUrl;
    public string UploadUrl { get { return _uploadUrl; } }
    public string ItemUrl => _itemUrl;

    void OnEnable() { Rebuild(); }

    void Rebuild()
    {
        string root = string.IsNullOrWhiteSpace(_serverRoot) ? "" : _serverRoot.TrimEnd('/');
        _eventsUrl = $"{root}/api/events";
        _uploadUrl = $"{root}/api/uploads";
        _itemUrl = $"{root}/api/items/{ItemId}/status";
    }

    public int ItemId;
}

public static class Routes
{
    public const string Status = "/api/status";
}
`

// TestMemberURL_CrossFileProperty resolves UnityWebRequest URLs read through
// properties and a const declared in another file.
func TestMemberURL_CrossFileProperty(t *testing.T) {
	store := csharpMemberStore(t, map[string]string{"ServiceSettings.cs": memberURLSettingsSrc})
	got := unityConsumersWithStore(t, "Reporter.cs", `using UnityEngine;
using UnityEngine.Networking;

public class Reporter : MonoBehaviour
{
    [SerializeField] ServiceSettings _settings;

    IEnumerator Send(WWWForm form, ServiceSettings settings)
    {
        using (UnityWebRequest req = new UnityWebRequest(_settings.EventsUrl, "POST"))
        {
            yield return req.SendWebRequest();
        }
        yield return UnityWebRequest.Post(settings.UploadUrl, form).SendWebRequest();
        yield return UnityWebRequest.Get(_settings.ItemUrl).SendWebRequest();
        yield return UnityWebRequest.Get(Routes.Status).SendWebRequest();
    }
}
`, store)
	for key, member := range map[string]string{
		"POST /api/events":           "ServiceSettings.EventsUrl",
		"POST /api/uploads":          "ServiceSettings.UploadUrl",
		"GET /api/items/{p1}/status": "ServiceSettings.ItemUrl",
		"GET /api/status":            "Routes.Status",
	} {
		c, ok := got[key]
		if !ok {
			t.Errorf("missing consumer %q, got %v", key, got)
			continue
		}
		assertMetaString(t, c, "url_member", member)
		if c.Confidence != memberURLConfidence {
			t.Errorf("%s: confidence %v, want %v", key, c.Confidence, memberURLConfidence)
		}
	}
	if len(got) != 4 {
		t.Errorf("want 4 consumers, got %v", got)
	}
}

// TestMemberURL_SameFileField resolves a bare field read in its own class,
// preferring the same-file member over a same-named one elsewhere.
func TestMemberURL_SameFileField(t *testing.T) {
	clientSrc := `using UnityEngine.Networking;

class PingClient
{
    readonly string _url = "/api/ping";

    UnityWebRequest Ping() => UnityWebRequest.Get(_url);
}
`
	store := csharpMemberStore(t, map[string]string{
		"PingClient.cs": clientSrc,
		"Other.cs":      "class Other { readonly string _url = \"/api/other\"; }",
	})
	got := unityConsumersWithStore(t, "PingClient.cs", clientSrc, store)
	if _, ok := got["GET /api/ping"]; !ok || len(got) != 1 {
		t.Errorf("want only GET /api/ping, got %v", got)
	}
}

// TestMemberURL_Ambiguous drops a member read that cannot be pinned to one
// value: same-named members with different or missing values, a member
// written twice, and a base hole that does not end at a path boundary.
func TestMemberURL_Ambiguous(t *testing.T) {
	store := csharpMemberStore(t, map[string]string{
		"A.cs": `public class A
{
    string _report = "/api/a/report";
    public string ReportUrl => _report;
    public string MissingUrl => _missing;
    string _missing = "/api/missing";
}`,
		"B.cs": `public class B
{
    string _report = "/api/b/report";
    public string ReportUrl => _report;
    public string MissingUrl => Compute();
    string _twice;
    public string TwiceUrl => _twice;
    string _glued;
    public string GluedUrl => _glued;
    void Set(string root, bool x)
    {
        _twice = "/api/one";
        _twice = "/api/two";
        _glued = $"{root}ingest/v1";
    }
    string Compute() => "/api/x";
}`,
	})
	got := unityConsumersWithStore(t, "Client.cs", `using UnityEngine.Networking;

class Client
{
    void Run(A a, B b)
    {
        UnityWebRequest.Get(a.ReportUrl);
        UnityWebRequest.Get(a.MissingUrl);
        UnityWebRequest.Get(b.TwiceUrl);
        UnityWebRequest.Get(b.GluedUrl);
        UnityWebRequest.Get(b.UnknownUrl);
    }
}
`, store)
	if len(got) != 0 {
		t.Errorf("ambiguous member reads must not mint consumers, got %v", got)
	}
}

// TestMemberURL_NoStore keeps the pre-existing behaviour when no graph store
// is available (const dereference disabled): a member read mints nothing.
func TestMemberURL_NoStore(t *testing.T) {
	got := unityConsumersWithStore(t, "Reporter.cs", `using UnityEngine.Networking;

class Reporter
{
    void Send(ServiceSettings s) { UnityWebRequest.Get(s.EventsUrl); }
}
`, nil)
	if len(got) != 0 {
		t.Errorf("want no consumers without a store, got %v", got)
	}
}

func TestMemberValueToURL(t *testing.T) {
	cases := []struct {
		in, want string
		base, ok bool
	}{
		{"${root}/api/events", "/api/events", true, true},
		{"/api/items/${item.Id}/x", "/api/items/{Id}/x", false, true},
		{"https://api.example.com/v1/${GetId()}", "https://api.example.com/v1/{param}", false, true},
		{"${root}ingest", "", false, false},
		{"${root}", "", false, false},
	}
	for _, c := range cases {
		got, base, ok := memberValueToURL(c.in)
		if got != c.want || base != c.base || ok != c.ok {
			t.Errorf("memberValueToURL(%q) = (%q, %v, %v), want (%q, %v, %v)", c.in, got, base, ok, c.want, c.base, c.ok)
		}
	}
}
