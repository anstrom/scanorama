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
