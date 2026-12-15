package languages

import (
	"testing"
)

// csharpStringValues extracts src and returns, by member node ID, every
// stamped string_value.
func csharpStringValues(t *testing.T, src string) map[string]string {
	t.Helper()
	result, err := NewCSharpExtractor().Extract("Api.cs", []byte(src))
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	out := map[string]string{}
	for _, n := range result.Nodes {
		if v, ok := n.Meta[csharpStringValueMetaKey].(string); ok {
			out[n.ID] = v
		}
	}
	return out
}

func TestCSharpMemberStringValues_Positive(t *testing.T) {
	got := csharpStringValues(t, `
public class ApiSettings
{
    string _baseUrl;
    string _usersUrl;
    string _ordersUrl;
    readonly string _healthUrl = "/api/health";
    const string StatusPath = "/api/status";
    string _verbatim;

    public string UsersUrl => _usersUrl;
    public string OrdersUrl { get => this._ordersUrl; }
    public string HealthUrl { get { return _healthUrl; } }
    public string LiteralUrl => "/api/literal";
    public string LoginUrl { get; private set; } = "/api/login";
    public string VerbatimUrl => _verbatim;

    void Rebuild(string root)
    {
        string trimmed = root.TrimEnd('/');
        _usersUrl = $"{trimmed}/api/users";
        this._ordersUrl = $"{trimmed}/api/orders/{OrderId,5:D}/items";
        _verbatim = @"/api/verbatim";
    }
}
`)
	want := map[string]string{
		"Api.cs::ApiSettings._usersUrl":   "${trimmed}/api/users",
		"Api.cs::ApiSettings.UsersUrl":    "${trimmed}/api/users",
		"Api.cs::ApiSettings._ordersUrl":  "${trimmed}/api/orders/${OrderId}/items",
		"Api.cs::ApiSettings.OrdersUrl":   "${trimmed}/api/orders/${OrderId}/items",
		"Api.cs::ApiSettings._healthUrl":  "/api/health",
		"Api.cs::ApiSettings.HealthUrl":   "/api/health",
		"Api.cs::ApiSettings.StatusPath":  "/api/status",
		"Api.cs::ApiSettings.LiteralUrl":  "/api/literal",
		"Api.cs::ApiSettings.LoginUrl":    "/api/login",
		"Api.cs::ApiSettings._verbatim":   "/api/verbatim",
		"Api.cs::ApiSettings.VerbatimUrl": "/api/verbatim",
	}
	for id, v := range want {
		if got[id] != v {
			t.Errorf("%s: string_value = %q, want %q", id, got[id], v)
		}
	}
	if _, ok := got["Api.cs::ApiSettings._baseUrl"]; ok {
		t.Errorf("never-written field must not be stamped: %v", got)
	}
}

func TestCSharpMemberStringValues_Negative(t *testing.T) {
	got := csharpStringValues(t, `
using UnityEngine;

public class Settings
{
    string _twice;
    string _compound = "/api/a";
    string _byRef;
    string _computed;
    string _shadowed;
    string _plainText = "hello";
    [SerializeField] string _serialized = "/api/serialized";
    public string PublicField = "/api/public";
    string _viaOther;

    public string Twice => _twice;
    public string Settable { get; set; } = "/api/settable";
    public string InitOnly { get; init; } = "/api/init";
    public string Computed => _computed;

    void A(bool b, Settings other)
    {
        _twice = "/api/one";
        _twice = "/api/two";
        _compound += "/more";
        Fill(ref _byRef);
        _computed = Build("/api/x");
        other._viaOther = "/api/other";
    }

    void B(string _shadowed)
    {
        _shadowed = "/api/shadow";
    }

    static void Fill(ref string s) { s = "/api/filled"; }
    static string Build(string s) => s;
}

public partial class Split
{
    string _url = "/api/partial";
}
`)
	for _, id := range []string{
		"Api.cs::Settings._twice", "Api.cs::Settings.Twice",
		"Api.cs::Settings._compound", "Api.cs::Settings._byRef",
		"Api.cs::Settings._computed", "Api.cs::Settings.Computed",
		"Api.cs::Settings._shadowed", "Api.cs::Settings._plainText",
		"Api.cs::Settings._serialized", "Api.cs::Settings.PublicField",
		"Api.cs::Settings.Settable", "Api.cs::Settings.InitOnly",
		"Api.cs::Settings._viaOther", "Api.cs::Split._url",
	} {
		if v, ok := got[id]; ok {
			t.Errorf("%s must not be stamped, got %q", id, v)
		}
	}
}
