package devicetype

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productrules"
	"github.com/anstrom/scanorama/internal/structured"
)

func TestStructuredScoring(t *testing.T) {
	rows := []productrules.StructuredRule{{
		ID:    "lab-ap",
		Match: structured.Match{Source: "lab.device", Fields: map[string]string{"platform": "airOS", "board": "A1"}},
		Add:   weights{AccessPoint: 70},
	}}
	reply := structured.Reply{Source: "lab.device", Fields: map[string]string{
		"platform": "airOS", "board": "A1", "chipset": "Cisco IOS",
	}}
	signals := Signals{Structured: []structured.Reply{reply, reply}}
	got := classify(signals, rows)
	require.Equal(t, AccessPoint, got.Type)
	require.Equal(t, map[Type]int{AccessPoint: 70}, got.Scores)
	require.Equal(t, []Evidence{{Source: EvidenceStructured, Detail: "lab.device (lab-ap)", Points: 70}}, got.Evidence)

	signals.HTTPTitles = []string{"AIROS Console", "Synology DiskStation"}
	signals.Banners = []string{"HTTP 200 AIROS Console"}
	got = classify(signals, rows)
	require.Equal(t, map[Type]int{AccessPoint: 70, NAS: 55}, got.Scores)
	require.Equal(t, EvidenceStructured, got.Evidence[0].Source)

	signals.Structured = []structured.Reply{
		{Source: "other.device", Fields: reply.Fields},
		{Source: "lab.device", Fields: map[string]string{"platform": "airOS"}},
		{Source: "lab.device", Fields: map[string]string{"board": "A1"}},
	}
	require.Equal(t, map[Type]int{AccessPoint: 45, NAS: 55}, classify(signals, rows).Scores)
	require.Equal(t, Unknown, classify(Signals{Structured: signals.Structured}, rows).Type)

	catalog := productrules.Builtin()
	catalog.Structured = rows
	require.NotEqual(t, RulesVersion(), rulesVersion(catalog, engineRevision))
}

func TestStructuredTitleOverlap(t *testing.T) {
	fields := map[string]string{"platform": "airOS"}
	rows := []productrules.StructuredRule{{
		ID:    "lab-ap",
		Match: structured.Match{Source: "lab.device", Fields: fields},
		Add:   weights{AccessPoint: 30},
	}}
	signals := Signals{
		Structured: []structured.Reply{{Source: "lab.device", Fields: fields}},
		HTTPTitles: []string{"UniFi AP - Access Point"},
	}
	// "Access Point" shares a title rule with "airOS" but is a distinct label.
	got := classify(signals, rows)
	require.Equal(t, 75, got.Scores[AccessPoint])
	require.Equal(t, []Evidence{
		{Source: EvidenceHTTPTitle, Detail: "Access Point", Points: 45},
		{Source: EvidenceStructured, Detail: "lab.device (lab-ap)", Points: 30},
	}, got.Evidence)

	for _, titles := range [][]string{
		{"Access Point", "airOS"}, {"airOS", "Access Point"},
		{"airOS - Access Point"}, {"airOS Access Point"}, {"airOS/Access Point"},
	} {
		signals.HTTPTitles = titles
		require.Equal(t, got, classify(signals, rows), "titles %q", titles)
	}

	// Repeating the label must not drop a title that cleared Threshold alone.
	signals.HTTPTitles = []string{"AIROS Console", "airOS"}
	got = classify(signals, rows)
	require.Equal(t, AccessPoint, got.Type)
	require.Equal(t, 45, got.Scores[AccessPoint])
	require.Equal(t, []Evidence{
		{Source: EvidenceStructured, Detail: "lab.device (lab-ap)", Points: 30},
		{Source: EvidenceHTTPTitle, Detail: "AIROS", Points: 15},
	}, got.Evidence)
}

func TestUniFiDiscoveryRole(t *testing.T) {
	const source = "ubiquiti.discovery"
	const description = "Unifi-Protect-UAP-Bridge"
	reply := structured.Reply{Source: source, Fields: map[string]string{
		"platform": "UFP-UAP-B", "description": description, "board": "ffff", "name": "HP LaserJet",
	}}
	signals := Signals{
		Structured: []structured.Reply{reply, reply},
		HTTPTitles: []string{description}, Banners: []string{"HTTP 200 " + description},
	}
	got := Classify(signals)
	require.Equal(t, AccessPoint, got.Type)
	require.Equal(t, map[Type]int{AccessPoint: 70}, got.Scores)
	require.Equal(t, []Evidence{
		{Source: EvidenceStructured, Detail: "ubiquiti.discovery (unifi-ap)", Points: 70},
	}, got.Evidence)

	for _, tc := range []struct {
		platform, description, hostname string
		want                            Type
	}{
		{"USW-Flex", "UniFi Switch", "USW-Flex", Switch},
		{"UDM-Pro-Lab", "UniFi Gateway", "UDM-Pro", Router},
		{"USW-Flex", description, "USW-Flex", Switch},
		{"UFP-UAP-B", "UniFi Gateway", "UDM-Pro", Router},
	} {
		in := Signals{Vendor: "Ubiquiti Inc", OpenPorts: ports(udp(10001)),
			Structured: []structured.Reply{{Source: source, Fields: map[string]string{
				"platform": tc.platform, "description": tc.description,
			}}},
		}
		result := Classify(in)
		require.Equal(t, Unknown, result.Type, tc)
		require.Equal(t, map[Type]int{AccessPoint: 35, Router: 25, Switch: 30}, result.Scores, tc)
		in.Hostnames = []string{tc.hostname}
		require.Equal(t, tc.want, Classify(in).Type, tc)
	}
}

func TestUniFiConsoleRole(t *testing.T) {
	for _, code := range []string{"UDR7", "UDM-Pro", "UDMPRO", "UDR7X", "udr7", "UNVR"} {
		reply := structured.Reply{Source: "ubiquiti.discovery", Fields: map[string]string{"platform": code}}
		got := Classify(Signals{Structured: []structured.Reply{reply, reply}})
		switch code {
		case "UDR7", "UDM-Pro", "UDMPRO":
			require.Equal(t, Router, got.Type, code)
			require.Equal(t, map[Type]int{Router: 70}, got.Scores)
			require.Len(t, got.Evidence, 1)
			require.Equal(t, EvidenceStructured, got.Evidence[0].Source)
		default:
			require.Equal(t, Unknown, got.Type, code)
		}
	}
}
