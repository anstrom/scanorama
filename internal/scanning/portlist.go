package scanning

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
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

// IncludeTCPPorts preserves the configured port specification and adds known
// TCP ports that its numeric entries and ranges do not already cover.
func IncludeTCPPorts(spec string, ports []int64, limit int) string {
	if len(ports) == 0 {
		return spec
	}
	configured := CompactPortList(spec)
	var tcpEntries []string
	transport := "T"
	for entry := range strings.SplitSeq(configured, ",") {
		if prefix, rest, ok := strings.Cut(entry, ":"); ok {
			transport, entry = strings.ToUpper(prefix), rest
		}
		if transport == "T" {
			tcpEntries = append(tcpEntries, entry)
		}
	}
	ranges := parsePortRanges(strings.Join(tcpEntries, ","))
	var extra []string
	seen := make(map[int64]bool)
	for _, port := range ports {
		if seen[port] {
			continue
		}
		seen[port] = true
		if !slices.ContainsFunc(ranges, func(r [2]int) bool {
			return port >= int64(r[0]) && port <= int64(r[1])
		}) {
			extra = append(extra, strconv.FormatInt(port, 10))
			if limit > 0 && len(extra) >= limit {
				break
			}
		}
	}
	if len(extra) == 0 {
		return spec
	}
	if transport != "T" {
		extra[0] = "T:" + extra[0]
	}
	if configured == "" {
		return strings.Join(extra, ",")
	}
	return configured + "," + strings.Join(extra, ",")
}
