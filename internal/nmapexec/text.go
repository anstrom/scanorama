package nmapexec

import (
	"bytes"
	"regexp"
	"strconv"
	"unicode/utf8"
)

// nmap writes non-ASCII bytes as individual XML character references. Match
// adjacent references in the range 128..255, skipping XML sections where
// references are literal text.
const (
	hexByte = `x0*[89a-fA-F][0-9a-fA-F]`
	decByte = `0*(?:12[89]|1[3-9][0-9]|2[0-4][0-9]|25[0-5])`
)

var xmlByteRuns = regexp.MustCompile(`(?s)<!\[CDATA\[.*?\]\]>|<!--.*?-->|<\?.*?\?>|(?:&#(?:` +
	hexByte + "|" + decByte + `);)+`)

func decodeByteRun(raw []byte) []byte {
	if raw[0] != '&' {
		return raw
	}
	var decoded []byte
	for ref := range bytes.SplitSeq(raw, []byte(";")) {
		if len(ref) == 0 {
			break
		}
		const decimal, hex, bits = 10, 16, 8
		digits, base := ref[len("&#"):], decimal
		if digits[0] == 'x' {
			digits, base = digits[1:], hex
		}
		value, err := strconv.ParseUint(string(digits), base, bits)
		if err != nil {
			return raw
		}
		decoded = append(decoded, byte(value))
	}
	// U+FFFE and U+FFFF are valid UTF-8 but forbidden in XML.
	if !utf8.Valid(decoded) || bytes.ContainsAny(decoded, "\ufffe\uffff") {
		return raw
	}
	return decoded
}
