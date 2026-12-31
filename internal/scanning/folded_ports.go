package scanning

import (
	"slices"
	"strconv"
	"strings"

	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// foldedPorts is a set of ports nmap summarized in <extraports> instead of
// listing: all of them had State.
type foldedPorts struct {
	Protocol       string
	openOrFiltered bool
	State          string
	ranges         [][2]int
}

func (f foldedPorts) contains(protocol string, port int) bool {
	return f.Protocol == protocol && slices.ContainsFunc(f.ranges, func(r [2]int) bool {
		return port >= r[0] && port <= r[1]
	})
}

// foldedState returns the state nmap summarized the port under, if it did.
func foldedState(folded []foldedPorts, protocol string, port int) (string, bool) {
	for _, f := range folded {
		if f.contains(protocol, port) {
			return f.State, true
		}
	}
	return "", false
}

// foldedPortsByAddress turns nmap's summarized port lists into scan evidence.
func foldedPortsByAddress(result *nmapexec.Report) map[string][]foldedPorts {
	summaries, err := result.SummarizedPorts()
	if err != nil {
		logging.Warn("Failed to read the ports nmap summarized", "error", err)
	}
	byAddress := make(map[string][]foldedPorts, len(summaries))
	for address, entries := range summaries {
		var folded []foldedPorts
		for _, entry := range entries {
			folded = append(folded, foldedPorts{
				Protocol:       entry.Protocol,
				openOrFiltered: entry.State == portStateOpenOrFiltered,
				State:          normalizePortState(entry.State),
				ranges:         parsePortRanges(entry.Ports),
			})
		}
		byAddress[address] = folded
	}
	return byAddress
}

// parsePortRanges parses nmap's "22,8000-8089" port lists.
func parsePortRanges(list string) [][2]int {
	ranges := [][2]int{}
	for _, token := range strings.Split(list, ",") {
		first, last, isRange := strings.Cut(token, "-")
		if !isRange {
			last = first
		}
		from, errFrom := strconv.Atoi(first)
		to, errTo := strconv.Atoi(last)
		if errFrom == nil && errTo == nil {
			ranges = append(ranges, [2]int{from, to})
		}
	}
	return ranges
}
