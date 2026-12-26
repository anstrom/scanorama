package scanning

import "strings"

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
