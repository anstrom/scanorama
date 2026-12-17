package enrichment

import (
	"encoding/base64"
	"html"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

const (
	// httpTitleScanBytes bounds how much of a response body is searched for a
	// <title>. Titles sit in the first few KB; this keeps a hostile or huge
	// page from costing more than a bounded scan.
	httpTitleScanBytes = 64 * 1024

	// httpTitleMaxRunes bounds the stored title length.
	httpTitleMaxRunes = 200
)

// httpTitleStatus reports whether a response with this status code is worth
// reading a title from: successful pages and login pages behind 401. Error
// pages ("404 Not Found") and redirects only add noise.
func httpTitleStatus(code int) bool {
	return (code >= http.StatusOK && code < http.StatusMultipleChoices) || code == http.StatusUnauthorized
}

// extractHTTPTitle returns the sanitized text of the first <title> in an HTML
// body, or "" when there is none. zgrab2 has already decoded the body to UTF-8
// using the Content-Type charset or a <meta> declaration; anything still
// invalid is replaced. HTML entities are decoded, control characters dropped,
// whitespace collapsed and the result truncated to httpTitleMaxRunes.
func extractHTTPTitle(body string) string {
	if !strings.Contains(body, "<") {
		body = decodeBase64Body(body)
	}
	if len(body) > httpTitleScanBytes {
		body = body[:httpTitleScanBytes]
	}
	raw, ok := findTitleText(body)
	if !ok {
		return ""
	}
	return sanitizeTitle(raw)
}

// decodeBase64Body undoes the base64 wrapping zgrab2 applies to a body that is
// not valid UTF-8 after its charset handling (typical for a legacy device that
// serves windows-1252 without declaring it). Markup always contains '<' and
// base64 never does, so a body without one is decoded; if it is not base64,
// body is returned unchanged.
func decodeBase64Body(body string) string {
	const (
		quantum      = 4 // base64 characters per group
		bytesPerQuad = 3 // decoded bytes per group
	)
	limit := httpTitleScanBytes*quantum/bytesPerQuad + quantum
	if len(body) > limit {
		body = body[:limit-limit%quantum]
	}
	decoded, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return body
	}
	return string(decoded)
}

// findTitleText locates the content of the first <title> element before the
// document body starts. A title whose closing tag was cut off by the size
// bound is taken up to the end of the scanned text.
func findTitleText(body string) (string, bool) {
	i := 0
	for i < len(body) {
		lt := strings.IndexByte(body[i:], '<')
		if lt < 0 {
			return "", false
		}
		i += lt
		rest := body[i:]
		switch {
		case hasPrefixFold(rest, "<!--"):
			end := strings.Index(rest[len("<!--"):], "-->")
			if end < 0 {
				return "", false
			}
			i += len("<!--") + end + len("-->")
		case isTagFold(rest, "<body"), isTagFold(rest, "</head"):
			return "", false
		case isTagFold(rest, "<title"):
			start := strings.IndexByte(rest, '>')
			if start < 0 {
				return "", false
			}
			content := rest[start+1:]
			if end := indexFold(content, "</title"); end >= 0 {
				content = content[:end]
			} else if lt := strings.LastIndexByte(content, '<'); lt >= 0 && !strings.Contains(content[lt:], ">") {
				// zgrab2 can cut a decoded body in the middle of the closing tag.
				content = content[:lt]
			}
			return content, true
		default:
			i++
		}
	}
	return "", false
}

// sanitizeTitle turns raw title markup into a single line of printable text.
func sanitizeTitle(raw string) string {
	if !utf8.ValidString(raw) {
		// Bytes in a legacy single-byte charset the page did not declare.
		if decoded, err := charmap.Windows1252.NewDecoder().String(raw); err == nil {
			raw = decoded
		}
	}
	s := html.UnescapeString(strings.ToValidUTF8(raw, ""))
	var b strings.Builder
	space := false
	n := 0
	for _, r := range s {
		// Drop control and format characters (zero-width, bidi overrides and
		// isolates) so a title cannot spoof or reorder the text around it.
		if r == utf8.RuneError || unicode.IsControl(r) && !unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if n >= httpTitleMaxRunes {
			break
		}
		if space {
			b.WriteByte(' ')
			n++
			space = false
			if n >= httpTitleMaxRunes {
				break
			}
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// hasPrefixFold reports whether s starts with the ASCII prefix p, ignoring case.
func hasPrefixFold(s, p string) bool {
	return len(s) >= len(p) && strings.EqualFold(s[:len(p)], p)
}

// isTagFold reports whether s starts with the tag opener p (such as "<title")
// followed by whitespace, '>' or '/', ignoring case, so "<titlefoo" is not a match.
func isTagFold(s, p string) bool {
	if !hasPrefixFold(s, p) || len(s) == len(p) {
		return false
	}
	switch s[len(p)] {
	case ' ', '\t', '\n', '\r', '\f', '>', '/':
		return true
	}
	return false
}

// indexFold returns the index of the first ASCII-case-insensitive occurrence of
// sub in s, or -1.
func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}
