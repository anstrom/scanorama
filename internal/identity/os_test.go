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
		}, []ObservedItem{{Evidence{Signal: "os", Name: name, Version: version}, family}})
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
			OS{"Linux", "rocky linux 9", ""}},
		"no family":    {[]Report{scan("", "DSM", "7.2")}, nil, AnswerAccepted, OS{"", "DSM", "7.2"}},
		"family alone": {[]Report{scan("freebsd", "", "")}, nil, AnswerAccepted, OS{Family: "BSD"}},
		"sources conflict": {
			reports: []Report{scan("Linux", "Ubuntu", ""), at(-1, "inventory-import", "", "Debian", "")}, state: none},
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

func TestPinOS(t *testing.T) {
	catalog := testCatalog(t)
	host := Subject{Scope: "lab", HostID: "server", Address: "192.0.2.1"}
	seen := func(product, state string) Current {
		return Current{Claim: Claim{Product: product, Kind: "os", Source: "host-os"}, State: state}
	}
	plex := Current{Claim: Claim{Product: "plex", Kind: "software"}, State: accepted}
	for name, tc := range map[string]struct {
		pin     OS
		current []Current
		want    map[string]string
	}{
		"without history": {OS{"Linux", "Ubuntu", ""}, nil, map[string]string{"ubuntu": accepted}},
		"over a detection": {OS{"Linux", "Ubuntu", ""}, []Current{seen("debian", accepted), plex},
			map[string]string{"ubuntu": accepted, "debian": candidate, "plex": accepted}},
		"settles a dispute": {OS{"Linux", "Ubuntu", ""}, []Current{seen("ubuntu", disputed), seen("debian", disputed)},
			map[string]string{"ubuntu": accepted, "debian": candidate}},
		"others still differ": {OS{"Linux", "Ubuntu", ""},
			[]Current{seen("debian", disputed), seen("windows-11", disputed)},
			map[string]string{"ubuntu": accepted, "debian": disputed, "windows-11": disputed}},
		"without a rule": {OS{"macOS", "OS X", "15"}, []Current{seen("ubuntu", accepted)},
			map[string]string{"apple-macos": accepted, "ubuntu": candidate}},
		"unlisted name": {OS{"Linux", "Rocky Linux 9", ""}, []Current{seen("ubuntu", accepted)},
			map[string]string{"ubuntu": candidate}},
		"family alone": {OS{Family: "Linux"}, []Current{seen("ubuntu", accepted)},
			map[string]string{"ubuntu": candidate}},
	} {
		t.Run(name, func(t *testing.T) {
			got := make(map[string]string)
			for _, c := range catalog.PinOS(tc.current, host, tc.pin) {
				got[c.Product] = c.State
				if c.Kind == "os" && c.State == accepted {
					assert.Equal(t, tc.pin.Version, c.Version)
					assert.Equal(t, "operator", c.Source)
					assert.Equal(t, "server", c.Subject.HostID)
				}
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestProjectNewestOSReport(t *testing.T) {
	subject := Subject{Scope: "lab", HostID: "server", Address: "192.0.2.1"}
	detected := func(id, source, product string, at time.Time) Record {
		r := Record{Observation: Observation{ID: id, Subject: subject, Source: source, ObservedAt: at,
			Evidence: []Evidence{{Signal: "os", Name: product}}}}
		if product != "" {
			r.Claims = []Claim{{ID: id, ObservationID: id, Subject: subject, Source: source, Component: "os",
				Kind: "os", ObservedAt: at, Automatic: accepted, Product: product}}
		}
		return r
	}
	hour := func(n int) time.Time { return reportTime.Add(time.Duration(n) * time.Hour) }
	withState := func(r Record, state string) Record {
		r.Observation.State = state
		return r
	}
	onAddress := func(r Record, address, state string) Record {
		r.Observation.Subject.Address, r.Observation.State = address, state
		return r
	}
	ubuntu := detected("a", "host-os", "ubuntu", hour(-3))
	const next = "192.0.2.2"
	moved := Record{Observation: Observation{ID: "r", Subject: subject, Source: "inventory", State: "retired",
		ObservedAt: hour(-2)}}
	for name, tc := range map[string]struct {
		history []Record
		want    map[string]string
	}{
		"unnamed report replaces": {[]Record{ubuntu, detected("b", "host-os", "", hour(-2))}, map[string]string{}},
		"older report arrives late": {[]Record{ubuntu, detected("b", "host-os", "debian", hour(-4))},
			map[string]string{"ubuntu": accepted}},
		"higher ID wins a tie": {[]Record{detected("b", "host-os", "debian", hour(-3)), ubuntu},
			map[string]string{"debian": accepted}},
		"future report": {[]Record{ubuntu, detected("b", "host-os", "debian", hour(1))},
			map[string]string{"ubuntu": accepted}},
		"another source": {[]Record{ubuntu, detected("b", "inventory-import", "debian", hour(-2))},
			map[string]string{"ubuntu": disputed, "debian": disputed}},
		"unnamed report from the next address": {
			[]Record{ubuntu, moved, onAddress(detected("b", "host-os", "", hour(-1)), next, "")}, map[string]string{}},
		"no report from the next address": {[]Record{ubuntu, moved}, map[string]string{"ubuntu": accepted}},
		"later report from a retired address": {
			[]Record{onAddress(detected("b", "host-os", "debian", hour(-4)), next, ""), ubuntu, moved},
			map[string]string{"debian": accepted}},
		"report after the address came back": {
			[]Record{onAddress(detected("b", "host-os", "debian", hour(-3)), next, ""), moved,
				detected("c", "host-os", "ubuntu", hour(-1))},
			map[string]string{"ubuntu": accepted}},
		"stored pin": {[]Record{ubuntu, withState(detected("b", "host-os", "debian", hour(-2)), "override")},
			map[string]string{"ubuntu": accepted}},
		"stored reset": {[]Record{ubuntu, withState(detected("b", "host-os", "", hour(-2)), "reset")},
			map[string]string{"ubuntu": accepted}},
	} {
		t.Run(name, func(t *testing.T) {
			got := make(map[string]string)
			for _, c := range Project(tc.history, nil, reportTime, Policy{}) {
				got[c.Product] = c.State
			}
			assert.Equal(t, tc.want, got)
		})
	}
	assert.Len(t, ubuntu.Claims, 1, "the history itself is not changed")

	// A decision about an earlier report outlives a report without a name.
	history := []Record{ubuntu, detected("b", "host-os", "", hour(-2))}
	d := Decision{ID: "d1", BasisObservation: "a", Product: "ubuntu", Component: "os", Field: "identity"}
	for verdict, want := range map[string]string{"confirmed": accepted, "rejected": reject} {
		d.Verdict = verdict
		got := Project(history, []Decision{d}, reportTime, Policy{})
		require.Len(t, got, 1, verdict)
		assert.Equal(t, want, got[0].State)
		assert.Equal(t, []string{"d1"}, got[0].DecisionIDs)
	}
	undo := d
	undo.ID, undo.Verdict, undo.Supersedes = "d2", revoke, "d1"
	assert.Empty(t, Project(history, []Decision{d, undo}, reportTime, Policy{}))
}
