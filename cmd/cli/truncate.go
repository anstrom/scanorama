package cli

// ellipsis marks text that has been cut.
const ellipsis = "..."

// truncateText shortens s to at most limit characters, the "..." of a cut
// included. limit must be at least len(ellipsis).
func truncateText(s string, limit int) string {
	return cutText(s, limit, limit-len(ellipsis))
}

// cutText returns s unchanged if it has at most limit characters, and
// otherwise its first keep characters followed by "...".
//
// A character is a Unicode code point, so a cut never splits a UTF-8 sequence.
// It can separate a letter from its combining mark, or split an emoji built
// from several code points. Terminal width is not measured: a wide character
// counts as one but takes two columns.
func cutText(s string, limit, keep int) string {
	chars := []rune(s)
	if len(chars) <= limit {
		return s
	}
	return string(chars[:keep]) + ellipsis
}
