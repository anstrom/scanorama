package enrichment

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestExtractHTTPTitle(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"plain", "<html><head><title>RouterOS v7</title></head></html>", "RouterOS v7"},
		{"upper case tags", "<HTML><HEAD><TITLE>Synology DiskStation</TITLE></HEAD>", "Synology DiskStation"},
		{"attributes on tag", `<title id="t" lang=en>Hue Bridge</title>`, "Hue Bridge"},
		{"no title", "<html><head></head><body>hello</body></html>", ""},
		{"empty title", "<title></title>", ""},
		{"whitespace only", "<title>  \n\t </title>", ""},
		{"not html", "OK", ""},
		{"empty body", "", ""},
		{"whitespace collapsed", "<title>\n  Printer\r\n   Admin\t Page </title>", "Printer Admin Page"},
		{"entities decoded", "<title>Fish &amp; Chips &#169; &lt;3</title>", "Fish & Chips © <3"},
		{"control characters dropped", "<title>a\x00b\x07c\u200bd</title>", "abcd"},
		{"bidi and zero-width format characters dropped", "<title>a\u202eb\u2066c\u2069d\u200be</title>", "abcde"},
		{"invalid utf8 read as windows-1252", "<title>caf\xe9 \x80</title>", "café €"},
		{"base64 wrapped legacy body", base64.StdEncoding.EncodeToString([]byte("<title>Caf\xe9</title>")), "Café"},
		{"plain text that is not base64", "OK", ""},
		{"cut closing tag", "<title>テスト</tit", "テスト"},
		{"unicode kept", "<title>Zażółć gęślą jaźń 日本語</title>", "Zażółć gęślą jaźń 日本語"},
		{"title in comment skipped", "<!-- <title>old</title> --><title>new</title>", "new"},
		{"unterminated comment", "<!-- <title>old</title>", ""},
		{"svg title in body ignored", "<body><svg><title>icon</title></svg></body>", ""},
		{"after head ignored", "<head></head><title>late</title>", ""},
		{"similar tag name", "<titles>nope</titles><title>yes</title>", "yes"},
		{"unterminated title", "<title>cut off", "cut off"},
		{"unterminated open tag", "<title", ""},
		{"first title wins", "<title>one</title><title>two</title>", "one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, extractHTTPTitle(tt.body))
		})
	}
}

// A page's own code can mention a title element.
func TestExtractHTTPTitle_IgnoresScriptsAndStyles(t *testing.T) {
	for page, want := range map[string]string{
		`<head><script>// before <title> below</script><title>Example App</title></head>`:           "Example App",
		`<head><STYLE>/* <title>x</title> */</STYLE ><title>Example App</title></head>`:             "Example App",
		`<head><script src="a.js"></script><style></style><title>Example App</title></head>`:        "Example App",
		`<head><script>const page = "<body><title>x</title>"</script><title>Example</title>`:        "Example",
		`<head><script>// before <title> below</script></head>`:                                     "",
		`<head><script>// before <title> below, and the code is cut off`:                            "",
		`<head><script>"</scripture><title>x</title>"</script><title>Example App</title>`:           "Example App",
		`<head><style>a</stylesheet><title>x</title></style><title>Example App</title>`:             "Example App",
		`<head><script data-x="</script><title>x</title>">a</script><title>Example App</title>`:     "Example App",
		`<head><script data-x=Bob's></script><title>Example App</title>`:                            "Example App",
		`<head><script>a</script data-x="<title>x</title>"><title>Example App</title>`:              "Example App",
		`<head><script><!--<script></script><title>x</title>--></script><title>Example App</title>`: "Example App",
		`<head><scripted></scripted><title>Example App</title></head>`:                              "Example App",
	} {
		assert.Equal(t, want, extractHTTPTitle(page), page)
	}
}

func TestExtractHTTPTitle_TruncatesToMaxRunes(t *testing.T) {
	got := extractHTTPTitle("<title>" + strings.Repeat("é", httpTitleMaxRunes*3) + "</title>")
	assert.Equal(t, strings.Repeat("é", httpTitleMaxRunes), got)
}

func TestExtractHTTPTitle_OnlyScansBoundedPrefix(t *testing.T) {
	late := strings.Repeat(" ", httpTitleScanBytes) + "<title>late</title>"
	assert.Equal(t, "", extractHTTPTitle(late))

	early := "<title>early</title>" + strings.Repeat("x", 10*httpTitleScanBytes)
	assert.Equal(t, "early", extractHTTPTitle(early))
}

func TestHTTPTitleStatus(t *testing.T) {
	for _, code := range []int{200, 204, 299, 401} {
		assert.True(t, httpTitleStatus(code), code)
	}
	for _, code := range []int{0, 301, 302, 403, 404, 500} {
		assert.False(t, httpTitleStatus(code), code)
	}
}

func TestBuildHTTPBanner(t *testing.T) {
	title := "RouterOS v7"
	empty := ""
	assert.Equal(t, "HTTP 200 http - RouterOS v7", buildHTTPBanner(200, "http", &title))
	assert.Equal(t, "HTTP 200 http", buildHTTPBanner(200, "http", nil))
	assert.Equal(t, "HTTP 200 https", buildHTTPBanner(200, "https", &empty))
	assert.Equal(t, "https", buildHTTPBanner(0, "https", nil))
}
