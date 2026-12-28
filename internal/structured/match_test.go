package structured

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/anstrom/scanorama/internal/products"
)

const (
	device = "lab.device"
	parser = "lab.decode.v1"
)

func TestExactMatch(t *testing.T) {
	var rule Match
	require.NoError(t, yaml.Unmarshal([]byte(`source: lab.device
fields: {platform: "demo", board: "01"}`), &rule))
	require.True(t, rule.ReportsHardware())
	reply, ok := FromFacts(device, []products.StoredFact{
		{Source: "lab.device.board", ParserRef: parser, Value: "01"},
		{Source: "lab.device.chipset", ParserRef: parser, Value: "extra"},
		{Source: "lab.device.platform", ParserRef: parser, Value: "demo"},
	})
	require.True(t, ok)
	assert.True(t, reply.ReportsHardware())
	assert.True(t, rule.Matches(reply))
	assert.False(t, (Match{}).Matches(Reply{}))
	for _, wrong := range []Reply{
		{Source: "lab.second", Fields: reply.Fields},
		{Source: device, Fields: map[string]string{"platform": "demo"}},
		{Source: device, Fields: map[string]string{"board": "01"}},
		{Source: device, Fields: map[string]string{"platform": "DEMO", "board": "01"}},
		{Source: device, Fields: map[string]string{"platform": "demo", "board": "1"}},
	} {
		assert.False(t, rule.Matches(wrong))
	}
}

func TestRejectMalformedRules(t *testing.T) {
	for _, doc := range []string{
		"source: lab.device", "fields: {board: x}", "source: 12\nfields: {board: x}",
		"source: lab.other\nfields: {board: x}", "source: http\nfields: {title: x}",
		"source: lab.device\nsource: lab.device\nfields: {board: x}",
		"source: lab.device\nfields: {board: x}\nrequest: ignored",
		"source: lab.device\nfields: {board: x, board: x}",
		"source: lab.device\nfields: {board: x, chipset: &value x, platform: *value}",
		"source: lab.device\nfields: {<<: {board: x}}",
		"source: lab.device\nfields: {unsupported: x}",
		"source: lab.device\nfields: {true: x}",
		"source: lab.device\nfields: {}",
		"source: lab.device\nfields: [board]",
		"source: lab.device\nfields: {board: 7}",
		"source: lab.device\nfields: {board: true}",
		"source: lab.device\nfields: {board: null}",
		"source: lab.device\nfields: {board: [x]}",
		"source: lab.device\nfields: {board: '  '}",
	} {
		assert.Error(t, yaml.Unmarshal([]byte(doc), new(Match)), doc)
	}
}

func TestRejectEntireReply(t *testing.T) {
	valid := products.StoredFact{Source: "lab.device.platform", ParserRef: parser, Value: "demo"}
	for _, invalid := range []products.StoredFact{
		valid,
		{Source: "lab.device.platform", ParserRef: parser, Value: "other"},
		{Source: "lab.device.board", ParserRef: "old", Value: "x"},
		{Source: "lab.device.board", ParserRef: parser, Value: "\x00"},
		{Source: "lab.device.board", ParserRef: parser, Value: "\xff"},
		{Source: "lab.device.board", ParserRef: parser, Value: " "},
		{Source: "lab.second.board", ParserRef: parser, Value: "x"},
		{Source: "lab.device.unknown", ParserRef: parser, Value: "x"},
		{Source: "board", ParserRef: parser, Value: "x"},
		{Source: "http.title", ParserRef: "enrichment.extractHTTPTitle", Value: "x"},
	} {
		got, ok := FromFacts(device, []products.StoredFact{valid, invalid})
		assert.False(t, ok)
		assert.Empty(t, got)
	}
	_, ok := FromFacts(device, nil)
	assert.False(t, ok)
}

func TestOverlapAndScope(t *testing.T) {
	m := Match{Source: device, Fields: map[string]string{"platform": "x"}}
	assert.True(t, m.Overlaps(m))
	assert.True(t, m.Overlaps(Match{Source: device, Fields: map[string]string{"board": "y"}}))
	assert.False(t, m.Overlaps(Match{Source: device, Fields: map[string]string{"platform": "y"}}))
	m.Source = "lab.service"
	require.NoError(t, m.Validate())
	assert.False(t, m.ReportsHardware())
	assert.False(t, m.Overlaps(Match{Source: device, Fields: m.Fields}))
	assert.NotContains(t, products.SupportedCapabilityIDs(), "lab.device.platform")
	out, ok := products.LookupCapability("lab.device.platform")
	require.True(t, ok)
	assert.Equal(t, parser, out.ParserRef)
	signals, err := products.SignalsFromFacts([]products.StoredFact{
		{Source: "lab.device.platform", ParserRef: parser, Value: "x"},
		{Source: "http.title", ParserRef: "enrichment.extractHTTPTitle", Value: "demo"},
	})
	require.NoError(t, err)
	assert.Equal(t, products.Signals{"http_title": {"demo"}}, signals)
}
