package contracts

import (
	"slices"
	"strings"
)

// genericSuffixSegments are one-segment paths too common to identify a route
// by suffix: a health check or page path shared by many services.
var genericSuffixSegments = map[string]bool{
	"health": true, "healthz": true, "livez": true, "readyz": true, "ping": true,
	"status": true, "version": true, "metrics": true, "login": true, "logout": true,
}

// joinBaseDroppedSuffix pairs orphan HTTP consumers whose URL base was
// dropped (MetaBaseDropped) by path suffix. Such a consumer's path is only
// what the code spells out — `/projects/{p1}` — while the deployed base adds
// a prefix the repo does not contain (`https://host/api`), so the route is
// `/api/projects/{p1}`. A consumer pairs when exactly one provider ID in its
// (workspace, project) has the same method and a longer path ending in the
// consumer's path on a segment boundary. Ambiguity pairs nothing. Consumers
// with a literal or resolved base never take part, nor do paths with no
// literal segment or one generic segment. The link carries Match=MatchSuffix.
func joinBaseDroppedSuffix(result *MatchResult, providers []Contract) {
	type scopeKey struct{ workspace, project, method string }
	type candidate struct {
		id, path string
		provs    []Contract
	}
	var index map[scopeKey][]candidate
	build := func() {
		index = make(map[scopeKey][]candidate)
		at := make(map[scopeKey]map[string]int)
		for _, p := range providers {
			if p.Type != ContractHTTP {
				continue
			}
			method, path, ok := splitHTTPContractID(p.ID)
			if !ok {
				continue
			}
			sk := scopeKey{p.EffectiveWorkspace(), p.EffectiveProject(), method}
			if at[sk] == nil {
				at[sk] = make(map[string]int)
			}
			if i, seen := at[sk][p.ID]; seen {
				index[sk][i].provs = append(index[sk][i].provs, p)
				continue
			}
			at[sk][p.ID] = len(index[sk])
			index[sk] = append(index[sk], candidate{id: p.ID, path: path, provs: []Contract{p}})
		}
		for sk := range index {
			slices.SortFunc(index[sk], func(a, b candidate) int { return strings.Compare(a.id, b.id) })
			for i := range index[sk] {
				slices.SortStableFunc(index[sk][i].provs, compareContracts)
			}
		}
	}
	paired := make(map[int]bool)
	unorphan := make(map[scopeKey]map[string]bool)
	for i, c := range result.OrphanConsumers {
		if c.Type != ContractHTTP || !IsBaseDropped(c) {
			continue
		}
		method, path, ok := splitHTTPContractID(c.ID)
		if !ok || !suffixMatchablePath(path) {
			continue
		}
		if index == nil {
			build()
		}
		var hit *candidate
		ambiguous := false
		for j := range index[scopeKey{c.EffectiveWorkspace(), c.EffectiveProject(), method}] {
			cand := &index[scopeKey{c.EffectiveWorkspace(), c.EffectiveProject(), method}][j]
			if len(cand.path) <= len(path) || !strings.HasSuffix(cand.path, path) {
				continue
			}
			if hit != nil && hit.id != cand.id {
				ambiguous = true
				break
			}
			hit = cand
		}
		if hit == nil || ambiguous {
			continue
		}
		for _, p := range hit.provs {
			result.Matched = append(result.Matched, CrossLink{
				ContractID: hit.id,
				Provider:   p,
				Consumer:   c,
				CrossRepo:  p.RepoPrefix != c.RepoPrefix,
				Match:      MatchSuffix,
			})
		}
		paired[i] = true
		sk := scopeKey{c.EffectiveWorkspace(), c.EffectiveProject(), method}
		if unorphan[sk] == nil {
			unorphan[sk] = make(map[string]bool)
		}
		unorphan[sk][hit.id] = true
	}
	if len(paired) == 0 {
		return
	}
	kept := result.OrphanConsumers[:0]
	for i, c := range result.OrphanConsumers {
		if !paired[i] {
			kept = append(kept, c)
		}
	}
	result.OrphanConsumers = kept
	result.OrphanProviders = slices.DeleteFunc(result.OrphanProviders, func(p Contract) bool {
		method, _, _ := splitHTTPContractID(p.ID)
		return unorphan[scopeKey{p.EffectiveWorkspace(), p.EffectiveProject(), method}][p.ID]
	})
}

// splitHTTPContractID splits "http::METHOD::/path".
func splitHTTPContractID(id string) (method, path string, ok bool) {
	rest, found := strings.CutPrefix(id, "http::")
	if !found {
		return "", "", false
	}
	method, path, found = strings.Cut(rest, "::")
	return method, path, found && strings.HasPrefix(path, "/")
}

// suffixMatchablePath reports whether a consumer path carries enough literal
// route identity to be matched by suffix.
func suffixMatchablePath(path string) bool {
	if !hasLiteralPathSegment(path) {
		return false
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	return !(len(segs) == 1 && genericSuffixSegments[strings.ToLower(segs[0])])
}
