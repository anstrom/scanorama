package scanning

import (
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/Ullaakut/nmap/v3"

	"github.com/anstrom/scanorama/internal/logging"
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

// foldedPortsByAddress reads the port numbers behind each host's <extraports>.
// The nmap library drops that attribute, so the XML report is read again. An
// nmap too old to write it leaves the map empty.
func foldedPortsByAddress(result *nmap.Run) map[string][]foldedPorts {
	var report struct {
		Hosts []struct {
			Addresses []struct {
				Addr string `xml:"addr,attr"`
			} `xml:"address"`
			ExtraPorts []struct {
				State   string `xml:"state,attr"`
				Reasons []struct {
					Protocol string `xml:"proto,attr"`
					Ports    string `xml:"ports,attr"`
				} `xml:"extrareasons"`
			} `xml:"ports>extraports"`
		} `xml:"host"`
	}
	byAddress := map[string][]foldedPorts{}
	raw, err := io.ReadAll(result.ToReader())
	if err != nil || len(raw) == 0 {
		return byAddress
	}
	if err := xml.Unmarshal(raw, &report); err != nil {
		logging.Warn("Failed to read the ports nmap summarized", "error", err)
		return byAddress
	}

	for _, host := range report.Hosts {
		var folded []foldedPorts
		for _, extra := range host.ExtraPorts {
			for _, reason := range extra.Reasons {
				folded = append(folded, foldedPorts{
					Protocol:       reason.Protocol,
					openOrFiltered: extra.State == portStateOpenOrFiltered,
					State:          normalizePortState(extra.State),
					ranges:         parsePortRanges(reason.Ports),
				})
			}
		}
		for _, address := range host.Addresses {
			byAddress[address.Addr] = folded
		}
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
