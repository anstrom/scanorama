package devicetype

import (
	"regexp"
	"slices"
	"strings"
)

// Shared by the OS and host tallies so corroboration counts once, even
// when the same stack appears in the OS, an SNMP description and a banner.
type componentHint struct {
	text, names []string
	points      int
	matched     bool
}

// The IoT hostname patterns delimit words with nonletters. Ignore only
// the chip words so "esp-sensor" still supplies the independent sensor hint.
var hostnameWord = regexp.MustCompile(`(?i)[a-z]+`)

func (c *componentHint) withoutChipNames(label string) string {
	if len(c.names) == 0 {
		return label
	}
	return hostnameWord.ReplaceAllStringFunc(label, func(word string) string {
		if slices.Contains(c.names, strings.ToLower(word)) {
			return "-"
		}
		return word
	})
}
