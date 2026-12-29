package productrules

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRejectInvalidCatalog(t *testing.T) {
	for _, raw := range []string{
		"version: 1\nunknown_key: true", "version: 1\nversion: 2", "version: 1\n---\nversion: 2",
	} {
		require.Error(t, decode([]byte(raw), &Catalog{}))
	}
	for name, change := range map[string]func(*Catalog){
		"one certificate name":    func(c *Catalog) { c.Platforms[0].Certificate = []string{"one"} },
		"duplicate cert names":    func(c *Catalog) { c.Platforms[0].Certificate = []string{"a", "a"} },
		"missing platform ports":  func(c *Catalog) { c.Platforms[0].Ports = nil },
		"unknown mDNS service":    func(c *Catalog) { c.MDNSModelKeys["_unknown._tcp"] = []string{"model"} },
		"invalid TXT key":         func(c *Catalog) { c.MDNSModelKeys["_ipp._tcp"] = []string{"ty="} },
		"missing physical names":  func(c *Catalog) { c.PhysicalNames = nil },
		"uppercase key":           func(c *Catalog) { c.OSFamily["Linux"] = Weights{Server: 10} },
		"empty composite keyword": func(c *Catalog) { c.Guest.WebBanners = []string{" "} },
		"invalid OID":             func(c *Catalog) { c.OID[0].Prefix = "1..3" },
		"duplicate OID":           func(c *Catalog) { c.OID[0].Prefix = c.OID[1].Prefix },
		"invalid model hardware":  func(c *Catalog) { c.MDNSModel[0].Hardware = "virtual" },
		"empty vendor score":      func(c *Catalog) { c.Vendor[0].Hardware = "virtual"; c.Vendor[0].Add = Weights{} },
		"unsupported version":     func(c *Catalog) { c.Version++ },
		"unknown type":            func(c *Catalog) { c.Vendor[0].Add["invalid"] = 50 },
		"zero weight":             func(c *Catalog) { c.Vendor[0].Add[Camera] = 0 },
		"empty keyword":           func(c *Catalog) { c.Vendor[0].Keywords = []string{" "} },
		"empty issuer":            func(c *Catalog) { c.CertIssuer[0].Keywords = nil },
		"invalid issuer score":    func(c *Catalog) { c.CertIssuer[0].Add[SmartHome] = 101 },
		"empty exclusion":         func(c *Catalog) { c.Vendor[0].Exclude = []string{" "} },
		"text exclusion":          func(c *Catalog) { c.Text[0].Exclude = []string{"example"} },
		"unrelated component":     func(c *Catalog) { c.Vendor[0].IncludesText = []string{"lwip"} },
		"zero component score":    func(c *Catalog) { c.ComponentPoints = 0 },
		"unrelated host word":     func(c *Catalog) { c.Vendor[0].IncludesHostname = []string{"esp"} },
		"unknown component": func(c *Catalog) {
			c.Vendor[0].Add = Weights{IoT: 40}
			c.Vendor[0].IncludesText = []string{"missing"}
		},
		"bad prefix":         func(c *Catalog) { c.Guest.VirtualPrefixes = []string{"ab:cd"} },
		"bad composite port": func(c *Catalog) { c.Guest.WebPorts = []string{"65536/tcp"} },
		"bad pattern":        func(c *Catalog) { c.Hostname[0].Pattern = "[" },
		"empty match":        func(c *Catalog) { c.MDNSModel[0].Pattern = ".*" },
		"unsupported output": func(c *Catalog) { c.Text[0].Hardware = "virtual" },
	} {
		t.Run(name, func(t *testing.T) {
			c := Builtin()
			change(&c)
			require.Error(t, c.validate())
		})
	}
}

func TestServiceCatalogValidation(t *testing.T) {
	for _, f := range []Fingerprint{
		{Service: "ssh", Port: 22, Protocol: "tcp"}, {Service: "  ", Port: 22},
		{Service: "ssh", Port: -1}, {Service: "ssh", Port: 65536},
		{Service: "any"}, {Service: "invalid", Pattern: "["},
		{Service: "invalid", Port: 80, VersionPattern: "no capture"},
	} {
		require.Error(t, serviceCatalog{Version: 1, Fingerprints: []Fingerprint{f}}.validate())
	}
}

func TestStructuredRules(t *testing.T) {
	require.Error(t, decode([]byte("structured: [{id: 123}]"), &Catalog{}))
	const data = `structured:
  - id: lab-ap
    match: {source: lab.device, fields: {platform: radio, board: A1}}
    add: {access_point: 70}
  - id: lab-switch
    match: {source: lab.device, fields: {board: S1}}
    add: {switch: 65}
`
	c := Builtin()
	require.NoError(t, decode([]byte(data), &c))
	require.NoError(t, c.validate())
	for name, change := range map[string]func(*StructuredRule){
		"missing ID":     func(r *StructuredRule) { r.ID = "" },
		"invalid ID":     func(r *StructuredRule) { r.ID = "Lab Switch" },
		"duplicate ID":   func(r *StructuredRule) { r.ID = "lab-ap" },
		"overlap":        func(r *StructuredRule) { r.Match.Fields = map[string]string{"platform": "radio"} },
		"unknown field":  func(r *StructuredRule) { r.Match.Fields = map[string]string{"untrusted": "value"} },
		"unknown source": func(r *StructuredRule) { r.Match.Source = "unknown" },
		"bad target":     func(r *StructuredRule) { r.Add = Weights{Unknown: 70} },
		"bad points":     func(r *StructuredRule) { r.Add = Weights{Switch: 101} },
	} {
		t.Run(name, func(t *testing.T) {
			rule := c.Structured[1]
			change(&rule)
			bad := c
			bad.Structured = []StructuredRule{c.Structured[0], rule}
			require.Error(t, bad.validate())
		})
	}
}
