package contracts

import "testing"

func affinityLinks(r MatchResult) map[string]string {
	out := map[string]string{}
	for _, m := range r.Matched {
		if m.Match == MatchSuffixAffinity {
			out[m.Consumer.ID] = m.Provider.RepoPrefix + " " + m.ContractID
		}
	}
	return out
}

// The kiosk calls `${apiUrl}/whoami` (unique: the metrics service's
// /api/whoami) and `${apiUrl}/shows`, which ends two routes: the metrics
// service's /api/shows and the badge app's /api/badge/shows. Only the
// metrics service is reached with the /api prefix, so /shows pairs there.
func TestSuffixAffinityNarrowsAmbiguousConsumer(t *testing.T) {
	reg := NewRegistry()
	reg.Add(httpContract("http::GET::/api/whoami", RoleProvider, "metrics", "reads.ts", nil))
	reg.Add(httpContract("http::GET::/api/shows", RoleProvider, "metrics", "reads.ts", nil))
	reg.Add(httpContract("http::GET::/api/badge/shows", RoleProvider, "badge", "server.js", nil))
	reg.Add(httpContract("http::GET::/whoami", RoleConsumer, "kiosk", "health.js", dropped))
	reg.Add(httpContract("http::GET::/shows", RoleConsumer, "kiosk", "api.js", dropped))

	r := Match(reg)
	if got := suffixLinks(r)["http::GET::/whoami"]; got != "http::GET::/api/whoami" {
		t.Fatalf("unique suffix link missing: %v", suffixLinks(r))
	}
	if got := affinityLinks(r)["http::GET::/shows"]; got != "metrics http::GET::/api/shows" {
		t.Fatalf("affinity link = %q, want metrics http::GET::/api/shows (%v)", got, affinityLinks(r))
	}
	for _, c := range r.OrphanConsumers {
		if c.ID == "http::GET::/shows" {
			t.Error("affinity-paired consumer still an orphan")
		}
	}
}

// Without prior evidence, or when the evidence still leaves two candidates,
// an ambiguous consumer stays unpaired.
func TestSuffixAffinityNeedsUniqueEvidence(t *testing.T) {
	t.Run("no evidence", func(t *testing.T) {
		reg := NewRegistry()
		reg.Add(httpContract("http::GET::/api/shows", RoleProvider, "metrics", "reads.ts", nil))
		reg.Add(httpContract("http::GET::/api/badge/shows", RoleProvider, "badge", "server.js", nil))
		reg.Add(httpContract("http::GET::/shows", RoleConsumer, "kiosk", "api.js", dropped))
		if l := affinityLinks(Match(reg)); len(l) != 0 {
			t.Fatalf("paired without evidence: %v", l)
		}
	})
	t.Run("evidence for both candidates", func(t *testing.T) {
		reg := NewRegistry()
		reg.Add(httpContract("http::GET::/api/whoami", RoleProvider, "metrics", "reads.ts", nil))
		reg.Add(httpContract("http::GET::/api/badge/configs", RoleProvider, "badge", "server.js", nil))
		reg.Add(httpContract("http::GET::/api/shows", RoleProvider, "metrics", "reads.ts", nil))
		reg.Add(httpContract("http::GET::/api/badge/shows", RoleProvider, "badge", "server.js", nil))
		reg.Add(httpContract("http::GET::/whoami", RoleConsumer, "kiosk", "a.js", dropped))
		reg.Add(httpContract("http::GET::/configs", RoleConsumer, "kiosk", "b.js", dropped))
		reg.Add(httpContract("http::GET::/shows", RoleConsumer, "kiosk", "c.js", dropped))
		if l := affinityLinks(Match(reg)); len(l) != 0 {
			t.Fatalf("paired despite two supported candidates: %v", l)
		}
	})
	t.Run("same repo but different prefix", func(t *testing.T) {
		reg := NewRegistry()
		reg.Add(httpContract("http::GET::/api/whoami", RoleProvider, "metrics", "reads.ts", nil))
		reg.Add(httpContract("http::GET::/client/admin/shows", RoleProvider, "metrics", "admin.ts", nil))
		reg.Add(httpContract("http::GET::/api/badge/shows", RoleProvider, "badge", "server.js", nil))
		reg.Add(httpContract("http::GET::/whoami", RoleConsumer, "kiosk", "a.js", dropped))
		reg.Add(httpContract("http::GET::/shows", RoleConsumer, "kiosk", "c.js", dropped))
		if l := affinityLinks(Match(reg)); len(l) != 0 {
			t.Fatalf("paired on repo alone, ignoring the /api prefix: %v", l)
		}
	})
}
