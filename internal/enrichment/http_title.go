package enrichment

import (
	"encoding/base64"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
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
// bound is taken up to the end of the scanned text. The tokenizer knows that
// comments, scripts and styles only mention a title.
func findTitleText(body string) (string, bool) {
	z := html.NewTokenizer(strings.NewReader(body))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return "", false
		case html.StartTagToken:
			switch name, _ := z.TagName(); string(name) {
			case "body":
				return "", false
			case "title":
				if z.Next() != html.TextToken {
					return "", true
				}
				return completeTitle(string(z.Raw()), z), true
			}
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "head" {
				return "", false
			}
		}
	}
}

// completeTitle drops a closing tag that zgrab2 cut off in the middle.
func completeTitle(content string, z *html.Tokenizer) string {
	lt := strings.LastIndexByte(content, '<')
	if lt >= 0 && !strings.Contains(content[lt:], ">") && z.Next() == html.ErrorToken {
		return content[:lt]
	}
	return content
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
