package contracts

import (
	"regexp"
	"strings"
)

// MetaBaseDropped marks an HTTP consumer whose URL began with a base the
// extractor could not resolve (`${API_URL}/projects`, `${config.apiUrl}${p}`).
// The normalizer drops that base, so the contract's path is only the part the
// code spells out; any prefix the deployed base carries (often `/api`) is
// unknown. The matcher may pair such a consumer by a unique path suffix.
const MetaBaseDropped = "base_dropped"

// urlHasDroppedBase reports whether a consumer URL, after same-file constant
// resolution, still starts with an interpolated base placeholder and names no
// host of its own.
func urlHasDroppedBase(url string) bool {
	trimmed := strings.Trim(url, " \t\"'`")
	if strings.Contains(trimmed, "://") {
		return false
	}
	return tplBasePrefix.MatchString(trimmed)
}

// stampBaseDropped records MetaBaseDropped on a consumer's meta when its URL
// started with an unresolved base.
func stampBaseDropped(meta map[string]any, url string) {
	if meta != nil && urlHasDroppedBase(url) {
		meta[MetaBaseDropped] = true
	}
}

// IsBaseDropped reports whether a consumer carries MetaBaseDropped.
func IsBaseDropped(c Contract) bool {
	v, _ := c.Meta[MetaBaseDropped].(bool)
	return v
}

// pathConstBindingRE matches `const NAME = '/path'` (also let/var, any quote).
var pathConstBindingRE = regexp.MustCompile("(?m)\\b(?:const|let|var)\\s+([A-Za-z_$][A-Za-z0-9_$]*)\\s*=\\s*['\"`](/[^'\"`$\\s]*)['\"`]")

// resolveLeadingPathConst substitutes a leading `${NAME}` in a wrapper call's
// URL argument when the caller's file binds NAME to a rooted path literal
// (`const BASE = '/mock-show'`). Such a prefix is part of the route, not a
// deploy-time base; dropping it would leave only the tail of the path. A name
// bound to more than one different path is left alone.
func resolveLeadingPathConst(arg string, callerSrc []byte) string {
	m := tplLeadingIdentRe.FindStringSubmatchIndex(arg)
	if m == nil || len(callerSrc) == 0 {
		return arg
	}
	name := arg[m[2]:m[3]]
	value := ""
	for _, b := range pathConstBindingRE.FindAllSubmatch(callerSrc, -1) {
		if string(b[1]) != name {
			continue
		}
		if value != "" && value != string(b[2]) {
			return arg
		}
		value = string(b[2])
	}
	if value == "" {
		return arg
	}
	return strings.TrimSuffix(value, "/") + arg[m[1]:]
}
