package scanning

import (
	"errors"
	"fmt"
	"strings"
)

// CheckPortEntries rejects a comma-separated port list with an empty entry,
// which nmap refuses to run. One trailing comma is allowed, as nmap allows it.
// An empty string is no list at all and passes.
func CheckPortEntries(spec string) error {
	if spec == "" {
		return nil
	}
	if strings.TrimSpace(spec) == "" {
		return errors.New("port list is blank")
	}
	entries := strings.Split(spec, ",")
	if last := len(entries) - 1; last > 0 && strings.TrimSpace(entries[last]) == "" {
		entries = entries[:last]
	}
	for i, entry := range entries {
		if strings.TrimSpace(entry) == "" {
			return fmt.Errorf("port list entry %d is empty: remove the leading or doubled comma", i+1)
		}
	}
	return nil
}

// CompactPortList drops the empty entries of a port list and the spaces around
// the others, so that nmap accepts what was stored: "22,,80," becomes "22,80".
// A list without any entry is returned unchanged, to fail rather than turn into
// nmap's default ports.
func CompactPortList(spec string) string {
	entries := make([]string, 0)
	for _, entry := range strings.Split(spec, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return spec
	}
	return strings.Join(entries, ",")
}
