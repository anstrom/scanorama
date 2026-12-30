package identity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func testCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := DefaultCatalog()
	require.NoError(t, err)
	return catalog
}

func TestOSTarget(t *testing.T) {
	catalog := testCatalog(t)
	for name, want := range map[string]Target{
		"":                  {},
		"ubuntu linux":      {ProductID: "ubuntu"},      // by a rule
		" macOS ":           {ProductID: "apple-macos"}, // by its name
		"os x":              {ProductID: "apple-macos"}, // by an alias
		"Rocky Linux 9":     {Label: "Rocky Linux 9"},
		"Plex Media Server": {Label: "Plex Media Server"}, // which is software
	} {
		assert.Equal(t, want, catalog.OSTarget(name), name)
	}
	twins := Catalog{products: []productcatalog.Product{
		{ID: "a-os", Kind: productcatalog.OS, Name: "OS", Vendor: "A"},
		{ID: "b-os", Kind: productcatalog.OS, Name: "OS", Vendor: "B"},
	}}
	assert.Equal(t, Target{Label: "OS"}, twins.OSTarget("OS"), "two vendors have one")
}

// Reports reach the resolver by the product that the OS name stands for.
func TestDetectedOS(t *testing.T) {
	catalog := testCatalog(t)
	at := func(hours int, source, family, name, version string) Report {
		reports := catalog.ObservedReports(&Observation{ID: source, Source: source,
			Subject: Subject{Address: "192.0.2.1"}, ObservedAt: reportTime.Add(time.Duration(hours) * time.Hour),
		}, []ObservedItem{{Evidence: Evidence{Signal: "os", Name: name, Version: version},
			Family: family, Accuracy: 100, OpenAndClosedTCP: new(true)}})
		require.Len(t, reports, 1)
		reports[0].Period = 1
		return reports[0]
	}
	scan := func(family, name, version string) Report { return at(-5, "host-os", family, name, version) }
	reject := func(target Target) OperatorDecision {
		return OperatorDecision{ID: "d1", Action: ActionReject, Kind: "os", Scope: HostScope(), Target: target}
	}
	pin := OperatorDecision{ID: "d1", Action: ActionSelect, Kind: "os", Scope: HostScope(),
		Target: Target{ProductID: "debian"}, Release: Release{Family: "Linux"}}
	const none = AnswerUnidentified
	for name, tc := range map[string]struct {
		reports   []Report
		decisions []OperatorDecision
		state     AnswerState
		shows     OS // if accepted
	}{
		"no report":      {state: none},
		"nothing stated": {reports: []Report{scan("", "", "")}, state: none},
		"alias": {[]Report{scan("linux", "Ubuntu Linux", " 24.04 ")}, nil, AnswerAccepted,
			OS{"Linux", "Ubuntu", "24.04"}},
		"outside catalog": {[]Report{scan("Linux", "Rocky Linux 9", "")}, nil, AnswerAccepted,
			OS{Family: "Linux"}},
		"no family": {[]Report{at(-5, "inventory-import", "", "DSM", "7.2")}, nil, AnswerAccepted,
			OS{"", "DSM", "7.2"}},
		"family alone": {[]Report{scan("freebsd", "", "")}, nil, AnswerAccepted, OS{Family: "BSD"}},
		"sources conflict": {
			reports: []Report{scan("Linux", "Ubuntu", ""), at(-1, "inventory-import", "", "Debian", "")},
			state:   AnswerUnidentified},
		"sources agree": {
			[]Report{scan("Linux", "Ubuntu", ""), at(-5, "inventory-import", "", "Ubuntu Linux", "24.04")}, nil,
			AnswerAccepted, OS{"Linux", "Ubuntu", "24.04"}},
		"rejected": {[]Report{scan("Linux", "Ubuntu", "")}, []OperatorDecision{reject(Target{ProductID: "ubuntu"})},
			none, OS{}},
		"pinned": {[]Report{scan("Linux", "Ubuntu", "")}, []OperatorDecision{pin}, AnswerAccepted,
			OS{"Linux", "Ubuntu", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			got := catalog.DetectedOS(&ResolverInput{
				Host: HostFacts{Address: "192.0.2.1", Period: 1}, Reports: tc.reports, Decisions: tc.decisions,
			}, reportTime, 0)
			assert.Equal(t, tc.state, got.State)
			if tc.state == AnswerAccepted {
				assert.True(t, catalog.ShowsOS(&got, tc.shows), "%+v", got)
			}
		})
	}
}

func TestShowsOS(t *testing.T) {
	catalog := testCatalog(t)
	family, version, ubuntu, label := "Linux", "24.04", "ubuntu", "Ubuntu"
	answer := OSAnswer{Answer: Answer{ProductID: &ubuntu, Label: &label}, Family: &family, Version: &version}
	assert.True(t, catalog.ShowsOS(&answer, OS{"linux", "Ubuntu Linux", "24.04"}))
	for name, seen := range map[string]OS{
		"family":  {"Windows", "Ubuntu", "24.04"},
		"name":    {"Linux", "Debian", "24.04"},
		"unnamed": {"Linux", "", "24.04"},
		"version": {"Linux", "Ubuntu", ""},
	} {
		assert.False(t, catalog.ShowsOS(&answer, seen), name)
	}
}

func TestFirmwareDecisionWithoutFamily(t *testing.T) {
	c := testCatalog(t)
	products := []string{"synology-dsm", "routeros", "avm-fritz-os", //nolint:misspell // catalog ID
		"opnsense", "lg-webos", "unifi-os"}
	for _, product := range products {
		d := selection("choice", product, 0)
		d.Kind, d.Release.Version = "os", "7.2"
		checked, err := c.CheckManualOSDecision(d)
		require.NoError(t, err, product)
		in := testInput()
		in.Decisions = []OperatorDecision{checked.Decision()}
		r, assessed := testResolver(t)
		got := r.Resolve(in, resolvedAt).Identity.OS
		assert.Equal(t, new(product), got.ProductID)
		assert.Nil(t, got.Family)
		assert.Equal(t, new("7.2"), got.Version)
		assert.Len(t, *assessed, 1)
	}
}
