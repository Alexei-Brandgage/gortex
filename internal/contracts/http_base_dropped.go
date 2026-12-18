package contracts

import "strings"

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
