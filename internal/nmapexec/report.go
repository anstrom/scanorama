package nmapexec

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"

	"github.com/Ullaakut/nmap/v4"
)

// Report holds the parsed result and the original report used for export. Read
// the original with ToReader: the embedded ToFile and Warnings work only on
// runs the library made itself.
type Report struct {
	nmap.Run
	rawXML []byte
}

// ToReader reads the original XML without the character-reference repair.
func (r *Report) ToReader() io.Reader {
	return bytes.NewReader(r.rawXML)
}

// Parse reads local and imported reports. The result keeps report, so the
// caller must not change it afterwards.
func Parse(report []byte) (*Report, error) {
	input := report
	if bytes.Contains(report, []byte("&#")) {
		input = xmlByteRuns.ReplaceAllFunc(report, decodeByteRun)
	}
	run := &Report{rawXML: report}
	if err := xml.Unmarshal(input, &run.Run); err != nil {
		return nil, fmt.Errorf("parse nmap XML: %w", err)
	}
	return run, nil
}

// Failure reads Scanorama's original error from a partial mixed-family report.
func (r *Report) Failure() (string, error) {
	var metadata struct {
		Failure string `xml:"scanorama_failure,attr"`
	}
	if err := xml.Unmarshal(r.rawXML, &metadata); err != nil {
		return "", err
	}
	return metadata.Failure, nil
}

// SummarizedPort holds the port list nmap recorded instead of individual ports.
type SummarizedPort struct {
	State    string
	Protocol string
	Ports    string
}

// SummarizedPorts reads the ranges behind each host's <extraports>. The
// upstream result keeps the counts but drops the protocol and port attributes.
func (r *Report) SummarizedPorts() (map[string][]SummarizedPort, error) {
	if len(r.rawXML) == 0 {
		return nil, nil
	}
	var report struct {
		Hosts []struct {
			Addresses  []nmap.Address `xml:"address"`
			ExtraPorts []struct {
				State   string `xml:"state,attr"`
				Reasons []struct {
					Protocol string `xml:"proto,attr"`
					Ports    string `xml:"ports,attr"`
				} `xml:"extrareasons"`
			} `xml:"ports>extraports"`
		} `xml:"host"`
	}
	if err := xml.Unmarshal(r.rawXML, &report); err != nil {
		return nil, err
	}

	byAddress := make(map[string][]SummarizedPort)
	for _, host := range report.Hosts {
		var summaries []SummarizedPort
		for _, extra := range host.ExtraPorts {
			for _, reason := range extra.Reasons {
				summaries = append(summaries, SummarizedPort{
					State: extra.State, Protocol: reason.Protocol, Ports: reason.Ports,
				})
			}
		}
		for _, address := range host.Addresses {
			byAddress[address.Addr] = summaries
		}
	}
	return byAddress, nil
}

// CombineReports preserves the original XML for single-family scans. For
// mixed scans it keeps the original host elements, including nmap attributes
// the library doesn't decode, and emits one report with combined statistics.
func CombineReports(runs []*Report, runErr error) ([]byte, error) {
	if len(runs) == 1 && runErr == nil {
		return io.ReadAll(runs[0].ToReader())
	}

	type hostXML struct {
		Attrs []xml.Attr `xml:",any,attr"`
		Body  string     `xml:",innerxml"`
	}
	report := struct {
		XMLName xml.Name       `xml:"nmaprun"`
		Scanner string         `xml:"scanner,attr"`
		Version string         `xml:"version,attr"`
		Start   nmap.Timestamp `xml:"start,attr"`
		Hosts   []hostXML      `xml:"host"`
		Stats   nmap.Stats     `xml:"runstats"`
		Failure string         `xml:"scanorama_failure,attr,omitempty"`
	}{
		Scanner: runs[0].Scanner,
		Version: runs[0].Version,
		Start:   runs[0].Start,
		Stats:   runs[len(runs)-1].Stats,
	}
	report.Stats.Hosts = nmap.HostStats{}
	report.Stats.Finished.Summary = ""
	report.Stats.Finished.Elapsed = 0
	if runErr != nil {
		report.Failure = runErr.Error()
	}
	for _, run := range runs {
		raw, err := io.ReadAll(run.ToReader())
		if err != nil {
			return nil, err
		}
		var batch struct {
			Hosts []hostXML `xml:"host"`
		}
		if err := xml.Unmarshal(raw, &batch); err != nil {
			return nil, err
		}
		report.Hosts = append(report.Hosts, batch.Hosts...)
		report.Stats.Hosts.Up += run.Stats.Hosts.Up
		report.Stats.Hosts.Down += run.Stats.Hosts.Down
		report.Stats.Hosts.Total += run.Stats.Hosts.Total
		report.Stats.Finished.Elapsed += run.Stats.Finished.Elapsed
	}
	return xml.Marshal(&report)
}
