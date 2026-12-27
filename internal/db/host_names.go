package db

import (
	"fmt"
	"strings"
	"unicode"
)

// blankRunes is every character that shows nothing: white space, control
// characters, the ones Unicode says to ignore in display (zero-width spaces and
// joiners, direction marks, fillers, variation selectors, tags), and the blank
// braille pattern. A name of only these looks empty. Within a name they can
// carry meaning, as the joiners do in Persian and in emoji, so they are not
// removed from one.
var blankRunes = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x0000, Hi: 0x0020, Stride: 1},
		{Lo: 0x007f, Hi: 0x00a0, Stride: 1},
		{Lo: 0x00ad, Hi: 0x00ad, Stride: 1},
		{Lo: 0x034f, Hi: 0x034f, Stride: 1},
		{Lo: 0x061c, Hi: 0x061c, Stride: 1},
		{Lo: 0x115f, Hi: 0x1160, Stride: 1},
		{Lo: 0x1680, Hi: 0x1680, Stride: 1},
		{Lo: 0x17b4, Hi: 0x17b5, Stride: 1},
		{Lo: 0x180b, Hi: 0x180f, Stride: 1},
		{Lo: 0x2000, Hi: 0x200f, Stride: 1},
		{Lo: 0x2028, Hi: 0x202f, Stride: 1},
		{Lo: 0x205f, Hi: 0x206f, Stride: 1},
		{Lo: 0x2800, Hi: 0x2800, Stride: 1},
		{Lo: 0x3000, Hi: 0x3000, Stride: 1},
		{Lo: 0x3164, Hi: 0x3164, Stride: 1},
		{Lo: 0xfe00, Hi: 0xfe0f, Stride: 1},
		{Lo: 0xfeff, Hi: 0xfeff, Stride: 1},
		{Lo: 0xffa0, Hi: 0xffa0, Stride: 1},
		{Lo: 0xfff0, Hi: 0xfff8, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1bca0, Hi: 0x1bca3, Stride: 1},
		{Lo: 0x1d173, Hi: 0x1d17a, Stride: 1},
		{Lo: 0xe0000, Hi: 0xe0fff, Stride: 1},
	},
	LatinOffset: 3,
}

// NormalizeHostName returns a hostname or custom name as a user's entry is
// stored: without surrounding white space, and empty when it has no visible
// character. Invisible characters in a name that has a visible one are kept.
func NormalizeHostName(name string) string {
	if !strings.ContainsFunc(name, func(r rune) bool { return !unicode.Is(blankRunes, r) }) {
		return ""
	}
	return strings.TrimSpace(name)
}

// visibleNamePattern is a PostgreSQL regular expression that matches a name
// with a visible character: one NormalizeHostName does not make empty.
var visibleNamePattern = func() string {
	var ranges strings.Builder
	for _, r := range blankRunes.R16 {
		// PostgreSQL text cannot hold U+0000, nor can a pattern.
		fmt.Fprintf(&ranges, `\u%04x-\u%04x`, max(r.Lo, 1), r.Hi)
	}
	for _, r := range blankRunes.R32 {
		fmt.Fprintf(&ranges, `\U%08x-\U%08x`, r.Lo, r.Hi)
	}
	return "[^" + ranges.String() + "]"
}()
