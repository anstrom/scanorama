package identity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var reportTime = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

func report(id, version string, at time.Time) Record {
	s := Subject{Scope: "lab", HostID: "server", Address: "192.0.2.1",
		Transport: "tcp", Port: 443, VirtualHost: "git.example"}
	return Record{
		Observation: Observation{ID: id, Subject: s, ObservedAt: at, Source: "a", State: "open"},
		Claims: []Claim{{ID: id + "-claim", ObservationID: id, ObservedAt: at, Subject: s, Source: "a",
			Product: "gitlab",
			Kind:    "software", Component: "application", Version: version, Automatic: "accepted"}},
	}
}

func TestProjectHistory(t *testing.T) {
	now := reportTime
	a := report("a", "17.8.2", now.Add(-time.Hour))
	b := report("b", "", now)
	late := report("c", "17.7.0", now.Add(-2*time.Hour))
	got := Project([]Record{b, a, late}, nil, now, Policy{})
	require.Len(t, got, 1)
	require.Equal(t, "b", got[0].ObservationID)
	require.Empty(t, got[0].Version)
	require.Equal(t, accepted, got[0].State)

	replaced := Record{Observation: b.Observation, Revision: "next"}
	got = Project([]Record{a, b, replaced}, nil, now, Policy{})
	require.Len(t, got, 1)
	require.Equal(t, "retracted", got[0].State)
	require.Empty(t, got[0].Version)
	require.Equal(t, "17.8.2", a.Claims[0].Version)
	expired := Project([]Record{a}, nil, now, Policy{ObservationMaxAge: time.Hour})
	require.Equal(t, "stale", expired[0].State)
}

func TestProjectConflictScope(t *testing.T) {
	a := report("a", "17.8.2", reportTime.Add(-time.Minute))
	b := report("b", "19.2.0", reportTime)
	b.Claims[0].Source, b.Observation.Source = "b", "b"
	proxy := b.Claims[0]
	proxy.Component, proxy.Product, proxy.Version, proxy.ID = "web-server", "nginx", "1.26.2", "proxy"
	b.Claims = append(b.Claims, proxy)

	got := Project([]Record{a, b}, nil, reportTime, Policy{})
	require.Len(t, got, 2)
	require.Equal(t, "version-conflict", got[0].Reason)
	require.Empty(t, got[0].Version)
	require.Equal(t, "1.26.2", got[1].Version)
	require.Equal(t, got, Project([]Record{b, a}, nil, reportTime, Policy{}))

	short := Project([]Record{a, b}, nil, reportTime, Policy{ReportingInterval: time.Second})
	require.Equal(t, "19.2.0", short[0].Version)

	a.Claims[0].Product = "other"
	got = Project([]Record{a, b}, nil, reportTime, Policy{})
	require.Len(t, got, 3)
	require.Equal(t, disputed, got[0].State)
	require.Equal(t, accepted, got[1].State)
	require.Equal(t, disputed, got[2].State)
}

func TestProjectEndpointClosure(t *testing.T) {
	a := report("a", "17.8.2", reportTime.Add(-time.Hour))
	b := report("b", "17.8.2", reportTime.Add(-time.Hour))
	b.Claims[0].Subject.Address = "192.0.2.2"
	b.Observation.Subject = b.Claims[0].Subject
	end := Record{Observation: Observation{ID: "close", Subject: listenerKey(a.Observation.Subject),
		State: "filtered", ObservedAt: reportTime}}
	project := func() []Current { return Project([]Record{a, b, end}, nil, reportTime, Policy{}) }
	require.Equal(t, accepted, project()[0].State)
	end.Observation.State = "closed"
	got := project()
	require.Len(t, got, 2)
	require.Equal(t, "closed", got[0].State)
	require.Equal(t, accepted, got[1].State)
	end.Observation.State = "retired"
	require.Equal(t, "closed", project()[0].State)
	end.Observation.Subject.HostID = "another"
	require.Equal(t, accepted, project()[0].State)
}

func TestDecisionScopeAndSupersession(t *testing.T) {
	a := report("a", "17.8.2", reportTime)
	a.Claims[0].Automatic = candidate
	history := []Record{a}
	d := Decision{ID: "d1", BasisObservation: "a", Component: "application", Product: "gitlab",
		Field: "identity", Verdict: "confirmed", Actor: "operator", DecidedAt: reportTime}
	require.NoError(t, ValidateDecision(history, nil, d))
	require.Error(t, ValidateDecision(history, []Decision{d}, d))
	decisions := make([]Decision, 1, 3)
	decisions[0] = d
	got := Project(history, decisions, reportTime, Policy{})
	require.Equal(t, accepted, got[0].State)
	require.Empty(t, got[0].Version)
	v := d
	v.ID, v.Field, v.Value = "d2", "version", "17.8.2"
	require.NoError(t, ValidateDecision(history, decisions, v))
	decisions = append(decisions, v)
	got = Project(history, decisions, reportTime, Policy{})
	require.Equal(t, v.Value, got[0].Version)
	require.Equal(t, []string{"d1", "d2"}, got[0].DecisionIDs)
	b := report("b", "", reportTime.Add(time.Hour))
	b.Claims[0].Automatic = candidate
	got = Project([]Record{a, b}, decisions, b.Observation.ObservedAt, Policy{})
	require.Equal(t, accepted, got[0].State)
	require.Empty(t, got[0].Version)
	require.Equal(t, []string{"d1"}, got[0].DecisionIDs)
	b.Claims[0].Product = "runner"
	got = Project([]Record{a, b}, decisions, b.Observation.ObservedAt, Policy{})
	require.Equal(t, disputed, got[0].State)

	cancel := d
	cancel.ID, cancel.Verdict, cancel.Supersedes = "d3", "revoked", "d2"
	require.Error(t, ValidateDecision(history, decisions, cancel))
	cancel.Supersedes = d.ID
	require.NoError(t, ValidateDecision(history, decisions, cancel))
	got = Project(history, append(decisions, cancel), reportTime, Policy{})
	require.Equal(t, candidate, got[0].State)
}

func TestDecisionValidation(t *testing.T) {
	history := []Record{report("a", "17.8.2", reportTime)}
	d := Decision{ID: "d1", BasisObservation: "a", Component: "application", Product: "gitlab",
		Field: "identity", Verdict: "confirmed", Actor: "operator", DecidedAt: reportTime}
	for _, mutate := range []func(*Decision){
		func(d *Decision) { d.Actor = " " },
		func(d *Decision) { d.DecidedAt = time.Time{} },
		func(d *Decision) { d.BasisObservation = "other" },
		func(d *Decision) { d.Component = "web-server" },
		func(d *Decision) { d.Product = "nginx" },
		func(d *Decision) { d.Field = "version" },
		func(d *Decision) { d.Field = "support" },
		func(d *Decision) { d.Value = "1.0" },
		func(d *Decision) { d.Verdict = "yes" },
		func(d *Decision) { d.Verdict = "revoked" },
	} {
		bad := d
		mutate(&bad)
		require.Error(t, ValidateDecision(history, nil, bad))
	}
}

func TestProjectionHostDecisionMovesButEndpointDecisionDoesNot(t *testing.T) {
	first := report("a", "17.8.2", reportTime)
	next := report("b", "17.9.2", reportTime.Add(time.Hour))
	next.Observation.Subject.Address = "192.0.2.2"
	next.Claims[0].Subject = next.Observation.Subject
	history := []Record{first, next}
	d := Decision{ID: "d1", Actor: "operator", DecidedAt: reportTime, Field: "identity",
		Product: "gitlab", Component: "application", BasisObservation: "a", Verdict: "rejected"}
	now := next.Observation.ObservedAt
	got := Project(history, []Decision{d}, now, Policy{})
	require.Len(t, got, 2)
	require.Equal(t, accepted, got[0].State)
	require.Equal(t, reject, got[1].State)
	for i := range history {
		s := &history[i].Observation.Subject
		s.Port, s.Transport, s.VirtualHost = 0, "", ""
		history[i].Claims[0].Subject = *s
	}
	got = Project(history, []Decision{d}, now, Policy{})
	require.Len(t, got, 1)
	require.Equal(t, reject, got[0].State)
	require.Equal(t, []string{"d1"}, got[0].DecisionIDs)
	cancel := d
	cancel.ID, cancel.Verdict, cancel.Supersedes = "d2", "revoked", "d1"
	got = Project(history, []Decision{d, cancel}, now, Policy{})
	require.Equal(t, accepted, got[0].State)
	require.Equal(t, []string{"d2"}, got[0].DecisionIDs)
}

func TestProjectHostOSReset(t *testing.T) {
	subject := Subject{Scope: "lab", HostID: "server", Address: "192.0.2.1"}
	override := Record{
		Observation: Observation{ID: "pin", Subject: subject, Source: "host-os", State: "override",
			ObservedAt: reportTime.Add(-time.Hour)},
		Claims: []Claim{{ID: "os", ObservationID: "pin", Subject: subject, Source: "host-os", Component: "os",
			ObservedAt: reportTime.Add(-time.Hour), Automatic: accepted, Product: "ubuntu"}},
	}
	reset := Record{Observation: Observation{ID: "reset", Subject: subject, Source: "host-os",
		State: "reset", ObservedAt: reportTime}}
	reset.Observation.Subject.Address = "192.0.2.2"
	history := []Record{reset, override}
	require.Len(t, Project(history, nil, reportTime, Policy{}), 1, "a reset from a merged host cannot clear this pin")
	history[1].Observation.State = "withdrawn"
	require.Empty(t, Project(history, nil, reportTime, Policy{}))
}
