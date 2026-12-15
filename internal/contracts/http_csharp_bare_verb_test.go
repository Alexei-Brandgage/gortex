package contracts

import (
	"sort"
	"testing"

	"github.com/zzet/gortex/internal/graph"
)

func csharpRouteIDs(t *testing.T, file string, src string, nodes []*graph.Node) map[string]Contract {
	t.Helper()
	out := map[string]Contract{}
	for _, c := range (&HTTPExtractor{}).Extract(file, []byte(src), nodes, nil) {
		if c.Role != RoleProvider {
			continue
		}
		if _, dup := out[c.ID]; dup {
			t.Errorf("duplicate provider contract %s", c.ID)
		}
		out[c.ID] = c
	}
	return out
}

func sortedKeys(m map[string]Contract) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestHTTPExtractor_CSharp_BareVerbAttributes(t *testing.T) {
	src := `using Microsoft.AspNetCore.Authorization;
using Microsoft.AspNetCore.Mvc;

namespace Sample.Controllers
{
    [ApiController]
    [Route("api/[controller]")]
    public class ItemsController : ControllerBase
    {
        [HttpGet]
        public IActionResult List() { return Ok(); }

        [HttpPost]
        [ProducesResponseType(201)]
        public async Task<IActionResult> Create([FromBody] ItemDto dto) { return Ok(); }

        [HttpGet("{id}")]
        public IActionResult Get(int id) { return Ok(); }

        [Authorize, HttpDelete]
        public IActionResult Clear() { return Ok(); }

        [HttpPut(Name = "ReplaceAll")]
        public IActionResult Replace() { return Ok(); }

        [HttpGet]
        [Route("search")]
        public IActionResult Search(string q) { return Ok(); }
    }
}
`
	nodes := []*graph.Node{
		{ID: "Items.cs::ItemsController", Name: "ItemsController", Kind: graph.KindType, FilePath: "Items.cs", StartLine: 8, EndLine: 30},
		{ID: "Items.cs::ItemsController.List", Name: "List", Kind: graph.KindMethod, FilePath: "Items.cs", StartLine: 11, EndLine: 11},
		{ID: "Items.cs::ItemsController.Create", Name: "Create", Kind: graph.KindMethod, FilePath: "Items.cs", StartLine: 15, EndLine: 15},
		{ID: "Items.cs::ItemsController.Get", Name: "Get", Kind: graph.KindMethod, FilePath: "Items.cs", StartLine: 18, EndLine: 18},
		{ID: "Items.cs::ItemsController.Clear", Name: "Clear", Kind: graph.KindMethod, FilePath: "Items.cs", StartLine: 21, EndLine: 21},
		{ID: "Items.cs::ItemsController.Replace", Name: "Replace", Kind: graph.KindMethod, FilePath: "Items.cs", StartLine: 24, EndLine: 24},
		{ID: "Items.cs::ItemsController.Search", Name: "Search", Kind: graph.KindMethod, FilePath: "Items.cs", StartLine: 28, EndLine: 28},
	}
	got := csharpRouteIDs(t, "Items.cs", src, nodes)
	want := map[string]string{
		"http::GET::/api/items":        "Items.cs::ItemsController.List",
		"http::POST::/api/items":       "Items.cs::ItemsController.Create",
		"http::GET::/api/items/{p1}":   "Items.cs::ItemsController.Get",
		"http::DELETE::/api/items":     "Items.cs::ItemsController.Clear",
		"http::PUT::/api/items":        "Items.cs::ItemsController.Replace",
		"http::GET::/api/items/search": "Items.cs::ItemsController.Search",
	}
	if len(got) != len(want) {
		t.Errorf("got routes %v, want %d routes", sortedKeys(got), len(want))
	}
	for id, sym := range want {
		c, ok := got[id]
		if !ok {
			t.Errorf("missing %s; got %v", id, sortedKeys(got))
			continue
		}
		if c.SymbolID != sym {
			t.Errorf("%s bound to %q, want %q", id, c.SymbolID, sym)
		}
		if c.Meta["framework"] != "aspnet" {
			t.Errorf("%s framework = %v", id, c.Meta["framework"])
		}
	}
}

func TestHTTPExtractor_CSharp_BareVerbLiteralPrefixAndActionToken(t *testing.T) {
	src := `[ApiController]
[Route("api/reports/[action]")]
public class ReportsController : ControllerBase
{
    [HttpPost]
    public IActionResult Generate() { return Ok(); }
}

[Route("api/health-checks")]
public class HealthChecksController : ControllerBase
{
    [HttpPut]
    public IActionResult Self() { return Ok(); }
}
`
	nodes := []*graph.Node{
		{ID: "R.cs::ReportsController", Name: "ReportsController", Kind: graph.KindType, FilePath: "R.cs", StartLine: 3, EndLine: 7},
		{ID: "R.cs::ReportsController.Generate", Name: "Generate", Kind: graph.KindMethod, FilePath: "R.cs", StartLine: 6, EndLine: 6},
		{ID: "R.cs::HealthChecksController", Name: "HealthChecksController", Kind: graph.KindType, FilePath: "R.cs", StartLine: 10, EndLine: 14},
		{ID: "R.cs::HealthChecksController.Self", Name: "Self", Kind: graph.KindMethod, FilePath: "R.cs", StartLine: 13, EndLine: 13},
	}
	got := csharpRouteIDs(t, "R.cs", src, nodes)
	for _, id := range []string{"http::POST::/api/reports/generate", "http::PUT::/api/health-checks"} {
		if _, ok := got[id]; !ok {
			t.Errorf("missing %s; got %v", id, sortedKeys(got))
		}
	}
}

func TestHTTPExtractor_CSharp_BareVerbWithoutAnyTemplateIsSkipped(t *testing.T) {
	// Conventional routing (no [Route] on class or method): the path lives
	// in Startup's MapControllerRoute, which this pass cannot see.
	src := `public class LegacyController : Controller
{
    [HttpGet]
    public IActionResult Index() { return View(); }

    [HttpPost]
    public IActionResult Save(Form f) { return View(); }
}
`
	if got := csharpRouteIDs(t, "Legacy.cs", src, nil); len(got) != 0 {
		t.Errorf("want no routes, got %v", sortedKeys(got))
	}
}

func TestCSharpBareVerbAttrRe(t *testing.T) {
	cases := map[string]string{
		"[HttpPost]":                    "Post",
		"[HttpGet()]":                   "Get",
		"[HttpPut(Name = \"x\")]":       "Put",
		"[HttpDelete(Order = 2)]":       "Delete",
		"[Authorize, HttpPatch]":        "Patch",
		"[HttpHead, Authorize]":         "Head",
		"[HttpGet(\"{id}\")]":           "",
		"[HttpPost(\"items/{id}\")]":    "",
		"[HttpGet(template: \"x\")]":    "",
		"[HttpOptionsAttribute]":        "Options",
		"[HttpGetSomethingElse]":        "",
		"[ProducesResponseType(200)]":   "",
		"[HttpPost(Name = \"Create\")]": "Post",
	}
	for in, want := range cases {
		m := csharpBareVerbAttrRe.FindStringSubmatch(in)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("csharpBareVerbAttrRe(%q) = %q, want %q", in, got, want)
		}
	}
}
