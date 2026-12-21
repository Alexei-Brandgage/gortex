package contracts

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// Untyped JS/TS handlers (Fastify, Express) usually answer with an inline
// object literal or with query rows, so the typed enrichers find no
// response_type. This enricher records the response's field names instead:
//
//	reply.code(202).send({ ack: true, batch: id })   → envelope ack, batch
//	res.status(201).json({ id, name })                → envelope id, name
//	return res.rows[0]  after  select a as x, b as y  → envelope x, y
//
// Error replies (4xx/5xx) are skipped; the first success-shaped literal wins.
func init() {
	schemaEnrichers = append(schemaEnrichers, schemaEnricher{
		name:      "ts-reply-envelope-provider",
		languages: []string{"typescript", "javascript"},
		roles:     []Role{RoleProvider},
		detect:    tsReplyEnvelopeDetect,
	})
}

var (
	// reply.code(202).send({  /  reply.status(200).send({  /  reply.send({
	// res.status(201).json({  /  res.json({  /  res.send({
	replyObjectRe = regexp.MustCompile(`\b(?:reply|res|response|ctx|c)\s*(?:\.\s*(?:code|status)\s*\(\s*(\d{3})\s*\))?\s*\.\s*(?:send|json)\s*\(\s*\{`)
	replyCodeRe   = regexp.MustCompile(`\breply\s*\.\s*(?:code|status)\s*\(\s*(\d{3})\s*\)`)
	// return res.rows[0] / return result.rows / reply.send(res.rows)
	returnRowsRe = regexp.MustCompile(`(?:\breturn\s+|\.send\(\s*|\.json\(\s*)([A-Za-z_$][\w$]*)\.rows(\[0\])?`)
	sqlSelectRe  = regexp.MustCompile("(?is)\\bselect\\s+(.+?)\\s+from\\s")
	sqlAliasRe   = regexp.MustCompile(`(?i)\bas\s+"?([A-Za-z_][\w]*)"?\s*$`)
	sqlColumnRe  = regexp.MustCompile(`([A-Za-z_][\w]*)"?\s*$`)
)

func tsReplyEnvelopeDetect(body string, fileNodes []*graph.Node) schemaHints {
	var h schemaHints
	for _, m := range replyCodeRe.FindAllStringSubmatch(body, -1) {
		if code, ok := parseStatusExpr(m[1]); ok {
			h.StatusCodes = append(h.StatusCodes, code)
		}
	}
	for _, m := range replyObjectRe.FindAllStringSubmatchIndex(body, -1) {
		if m[2] >= 0 {
			if code, err := strconv.Atoi(body[m[2]:m[3]]); err == nil && code >= 300 {
				continue
			}
		}
		open := m[1] - 1
		close := balancedCloseBrace(body, open)
		if close < 0 {
			continue
		}
		if fields := objectLiteralFields(body[open+1 : close]); len(fields) > 0 {
			h.ResponseEnvelope = fields
			return h
		}
	}
	if m := returnRowsRe.FindStringSubmatch(body); m != nil {
		if fields := sqlSelectAliases(body); len(fields) > 0 {
			h.ResponseEnvelope = fields
			h.ResponseRepeated = m[2] == ""
		}
	}
	return h
}

// objectLiteralFields lists the keys of an object literal body:
// `a: 1, b, 'c-d': f(x), ...rest` → a, b, c-d (spreads are skipped).
func objectLiteralFields(inner string) []envelopeField {
	var out []envelopeField
	for _, entry := range splitWrapperArgs(inner) {
		entry = strings.TrimSpace(entry)
		if entry == "" || strings.HasPrefix(entry, "...") {
			continue
		}
		key, expr := entry, entry
		if i := topLevelColon(entry); i >= 0 {
			key, expr = strings.TrimSpace(entry[:i]), strings.TrimSpace(entry[i+1:])
		}
		key = strings.TrimSuffix(key, "?")
		if isQuoted(key) {
			key = unquote(key)
		}
		if !isJSONKey(key) {
			continue // computed key, method shorthand, …
		}
		out = append(out, envelopeField{Name: key, Expr: expr})
	}
	return out
}

func isJSONKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		if r != '_' && r != '-' && r != '$' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// topLevelColon returns the first ':' outside brackets and quotes.
func topLevelColon(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '(', '{', '[':
			depth++
		case ')', '}', ']':
			depth--
		case '"', '\'', '`':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case ':':
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// balancedCloseBrace returns the index of the '}' matching the '{' at open.
func balancedCloseBrace(s string, open int) int {
	if open < 0 || open >= len(s) || s[open] != '{' {
		return -1
	}
	depth := 0
	for i := open; i < len(s); i++ {
		switch c := s[i]; c {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		case '"', '\'', '`':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		}
	}
	return -1
}

// sqlSelectAliases returns the output column names of the first SELECT in
// body, when its column list is fully literal (no ${...} interpolation).
func sqlSelectAliases(body string) []envelopeField {
	m := sqlSelectRe.FindStringSubmatch(body)
	if m == nil || strings.Contains(m[1], "${") || strings.Contains(m[1], "*") {
		return nil
	}
	var out []envelopeField
	for _, col := range splitWrapperArgs(m[1]) {
		col = strings.TrimSpace(col)
		name := ""
		if a := sqlAliasRe.FindStringSubmatch(col); a != nil {
			name = a[1]
		} else if c := sqlColumnRe.FindStringSubmatch(col); c != nil {
			name = c[1]
		}
		if name == "" {
			return nil
		}
		out = append(out, envelopeField{Name: name, Expr: col})
	}
	return out
}
