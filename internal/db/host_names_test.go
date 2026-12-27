package db

import (
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeHostName(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"empty":                       {"", ""},
		"spaces":                      {" \t\u00a0", ""},
		"zero-width space":            {"\u200b", ""},
		"word joiner":                 {"\u2060", ""},
		"zero-width no-break space":   {"\ufeff", ""},
		"joiners only":                {"\u200c\u200d", ""},
		"invisible between spaces":    {" \u200b \u2060 ", ""},
		"direction marks":             {"\u200e\u202e", ""},
		"Hangul filler":               {"\u3164", ""},
		"blank braille":               {"\u2800", ""},
		"tag characters":              {"\U000e0041", ""},
		"surrounding white space":     {" \u00a0web-01\u3000", "web-01"},
		"Persian non-joiner":          {"می\u200cخواهم", "می\u200cخواهم"},
		"Devanagari joiner at end":    {"क्\u200d", "क्\u200d"},
		"emoji joiner and selector":   {"👩\u200d💻 ❤\ufe0f", "👩\u200d💻 ❤\ufe0f"},
		"invisible around a name":     {"\u200bweb\u2060", "\u200bweb\u2060"},
		"Arabic number sign is shown": {"\u0600", "\u0600"},
		"replacement character":       {"\ufffd", "\ufffd"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, NormalizeHostName(tc.in))
		})
	}
}

// The table is written out, so that Go and PostgreSQL read the same one. It is
// Unicode's Default_Ignorable_Code_Point with white space, controls and the
// blank braille pattern.
func TestBlankRunes_AreTheInvisibleOnes(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		shownFormat := unicode.Is(unicode.Prepended_Concatenation_Mark, r) ||
			r >= 0xfff9 && r <= 0xfffb || r >= 0x13430 && r <= 0x13455
		want := unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u2800' ||
			unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) ||
			unicode.Is(unicode.Cf, r) && !shownFormat
		if got := unicode.Is(blankRunes, r); got != want {
			t.Errorf("%U: blank is %v, want %v", r, got, want)
		}
	}
}
