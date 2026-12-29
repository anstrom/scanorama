package nmapexec

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"unicode/utf8"

	"github.com/Ullaakut/nmap/v3"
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

// Parse reads local and imported reports. Only the raw XML distinguishes
// escaped bytes from literal Unicode. Never reinterpret the parsed text.
func Parse(report []byte) (*nmap.Run, error) {
	input := report
	if bytes.Contains(report, []byte("&#")) {
		// nmap.Parse retains its input slice for ToReader. Parse a private
		// copy with trailing XML whitespace, then restore the original bytes
		// so forwarding a report never converts it a second time.
		input = xmlByteRuns.ReplaceAllFunc(report, decodeByteRun)
		input = append(input, bytes.Repeat([]byte(" "), len(report)-len(input))...)
		defer copy(input, report)
	}
	run := &nmap.Run{}
	if err := nmap.Parse(input, run); err != nil {
		return nil, fmt.Errorf("parse nmap XML: %w", err)
	}
	return run, nil
}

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
