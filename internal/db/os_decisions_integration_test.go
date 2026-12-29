//go:build integration

package db

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// osDecision is what a decision about the OS says.
type osDecision struct {
	Action    identity.DecisionAction
	Target    identity.Target
	Release   identity.Release
	Confirmed bool
	Reason    string
	Ended     int // how many decisions it ended
	State     identity.DecisionState
}

// osDecisions is the history of a host, newest first.
func (p *precedence) osDecisions(id uuid.UUID) []osDecision {
	p.t.Helper()
	history, _, err := historyOf(p.t, p.ctx, p.db, id, 0, 50)
	require.NoError(p.t, err)
	out := make([]osDecision, 0, len(history))
	for i := range history {
		d := &history[i]
		out = append(out, osDecision{d.Action, d.Target, d.Release, d.Confirmed, d.Reason, len(d.Supersedes), d.State})
	}
	return out
}

func (p *precedence) reject(id uuid.UUID, product string) {
	p.t.Helper()
	d, err := identity.CheckDecision(identity.OperatorDecision{
		Action: identity.ActionReject, Kind: productcatalog.OS, Scope: identity.HostScope(),
		Target: identity.Target{ProductID: product},
	}, testIdentityCatalog(p.t).ProductInfo)
	require.NoError(p.t, err)
	_, err = NewDecisionRepository(p.db).Decide(p.ctx, id, d)
	require.NoError(p.t, err)
}

// Setting, confirming and resetting the OS are decisions with a history. The last one
// wins, and none of them is a detection.
func TestOSDecisions_History(t *testing.T) {
	p := newPrecedence(t)
	host, err := p.hosts.CreateHost(p.ctx, CreateHostInput{
		IPAddress: "192.0.2.10", OSFamily: osfamily.Linux, OSName: "Ubuntu Linux", OSVersion: "22.04"})
	require.NoError(t, err)
	id := host.ID
	const superseded, revoked = identity.DecisionSuperseded, identity.DecisionRevoked
	pin := func(target identity.Target, release identity.Release) osDecision {
		return osDecision{Action: identity.ActionSelect, Target: target, Release: release, State: identity.DecisionLive}
	}
	first := pin(identity.Target{ProductID: "ubuntu"}, identity.Release{Family: osfamily.Linux, Version: "22.04"})
	assert.Equal(t, []osDecision{first}, p.osDecisions(id))

	// A pin ends a rejection of the same OS, but not that of another one.
	p.reject(id, "debian")
	p.reject(id, "synology-dsm")
	p.pin(id, &ManualOS{Family: osfamily.Linux, Name: "debian", Reason: "label"})
	history := p.osDecisions(id)
	require.Len(t, history, 4)
	second := pin(identity.Target{ProductID: "debian"}, identity.Release{Family: osfamily.Linux})
	second.Reason, second.Ended = "label", 2
	first.State = superseded
	assert.Equal(t, second, history[0])
	assert.Equal(t, identity.DecisionLive, history[1].State, "the rejection of DSM")
	assert.Equal(t, superseded, history[2].State, "the rejection of Debian")
	assert.Equal(t, first, history[3])

	// Resetting ends the pin only. Without a pin there is nothing to store.
	p.pin(id, nil)
	reset := osDecision{Action: identity.ActionRevoke, Ended: 1}
	second.State = revoked
	history = p.osDecisions(id)
	require.Len(t, history, 5)
	assert.Equal(t, []osDecision{reset, second}, history[:2])
	assert.Equal(t, identity.DecisionLive, history[2].State)
	p.pin(id, nil)
	assert.Len(t, p.osDecisions(id), 5)

	// Confirming keeps what the client displayed. A family alone has no target.
	require.True(t, p.detect(id, detection{osfamily.Linux, "", "", hoursAgo(1)}))
	_, err = p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: osfamily.Linux})
	require.NoError(t, err)
	confirmed := pin(identity.Target{}, identity.Release{Family: osfamily.Linux})
	confirmed.Confirmed = true
	assert.Equal(t, confirmed, p.osDecisions(id)[0])
	assert.Len(t, p.detections(id), 1)

	// So does an OS outside the catalog, by its name.
	p.pin(id, &ManualOS{Family: osfamily.Linux, Name: "Rocky Linux 9"})
	unlisted := pin(identity.Target{Label: "Rocky Linux 9"}, identity.Release{Family: osfamily.Linux})
	unlisted.Ended = 1
	assert.Equal(t, unlisted, p.osDecisions(id)[0])
}

// An OS and its decision are stored together or not at all, for all hosts of a bulk
// change.
func TestOSDecisions_FailureRollsBack(t *testing.T) {
	p := newPrecedence(t)
	hosts := []uuid.UUID{p.host("192.0.2.10"), p.host("192.0.2.11"), p.host("192.0.2.12")}
	slices.SortFunc(hosts, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	for _, id := range hosts[:2] {
		p.pin(id, &ManualOS{Family: osfamily.Linux, Name: "Debian"})
	}
	scanned := hosts[2]
	require.True(t, p.detect(scanned, detection{osfamily.Linux, "Ubuntu", "", hoursAgo(1)}))
	p.exec(`CREATE FUNCTION refuse_decision() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	p.exec(`CREATE TRIGGER refuse_decision BEFORE INSERT ON identity_decisions FOR EACH ROW
		WHEN (NEW.host_id <> '` + hosts[0].String() + `') EXECUTE FUNCTION refuse_decision()`)

	for name, change := range map[string]func() error{
		"set": func() error {
			_, err := p.hosts.BulkSetOS(p.ctx, hosts[:2], &ManualOS{Family: osfamily.Linux, Name: "Ubuntu"})
			return err
		},
		"reset": func() error { _, err := p.hosts.BulkSetOS(p.ctx, hosts[:2], nil); return err },
		"confirm": func() error {
			_, err := p.hosts.ConfirmOS(p.ctx, scanned, SeenOS{osfamily.Linux, "Ubuntu", ""})
			return err
		},
		"create": func() error {
			_, err := p.hosts.CreateHost(p.ctx, CreateHostInput{IPAddress: "192.0.2.13", OSFamily: osfamily.Linux})
			return err
		},
	} {
		require.Error(t, change(), name)
		for _, id := range hosts[:2] {
			assert.Equal(t, [3]string{osfamily.Linux, "Debian", "manual"}, p.os(id), name)
			assert.Len(t, p.osDecisions(id), 1, name)
		}
		assert.Equal(t, [3]string{osfamily.Linux, "Ubuntu", ""}, p.os(scanned), name)
	}
	assert.Zero(t, p.count(`SELECT count(*) FROM hosts WHERE ip_address = '192.0.2.13'`))
}

// Changes of the same hosts at the same time wait for each other, in whatever order
// they name the hosts. The columns show the live pin.
func TestOSDecisions_Concurrent(t *testing.T) {
	p := newPrecedence(t)
	p.db.SetMaxOpenConns(8)
	hosts := []uuid.UUID{p.host("192.0.2.10"), p.host("192.0.2.11"), p.host("192.0.2.12")}
	var wg sync.WaitGroup
	failed := make(chan error, 20)
	for i, name := range []string{"Debian", "Ubuntu", "Rocky Linux 9", ""} {
		ids := slices.Clone(hosts)
		if i%2 == 1 {
			slices.Reverse(ids)
		}
		wg.Go(func() {
			for range 5 {
				_, err := p.hosts.BulkSetOS(p.ctx, ids, &ManualOS{Family: osfamily.Linux, Name: name})
				failed <- err
			}
		})
	}
	wg.Wait()
	close(failed)
	for err := range failed {
		require.NoError(t, err)
	}
	catalog := testIdentityCatalog(t)
	for _, id := range hosts {
		history := p.osDecisions(id)
		require.Len(t, history, 20)
		live := slices.DeleteFunc(history, func(d osDecision) bool { return d.State != identity.DecisionLive })
		require.Len(t, live, 1)
		assert.Equal(t, catalog.OSTarget(p.os(id)[1]), live[0].Target)
	}
}

// The operator's OS classifies a host whether a scan saw it or not, and in place of the
// detected one. A reset clears an ineligible detection from the OS columns.
func TestOSPin_ClassifierInput(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	input := func() [2]string {
		sig, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
		require.NoError(t, err)
		assert.Equal(t, value(p.source(id)) != "", sig.OSManual)
		return [2]string{sig.OSFamily, sig.OSName}
	}
	p.pin(id, &ManualOS{Family: osfamily.BSD, Name: "OPNsense"})
	assert.Equal(t, [2]string{osfamily.BSD, "OPNsense"}, input())
	require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu", "", hoursAgo(2)}))
	assert.Equal(t, [2]string{osfamily.BSD, "OPNsense"}, input())
	p.pin(id, nil)
	assert.Equal(t, [2]string{osfamily.Linux, "Ubuntu"}, input())
	_, err := p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: osfamily.Linux, Name: "Ubuntu"})
	require.NoError(t, err)

	// The address changes hands. What the operator confirmed stays.
	p.exec(`UPDATE hosts SET ip_address = '192.0.2.20' WHERE id = $1`, id)
	assert.Equal(t, [2]string{osfamily.Linux, "Ubuntu"}, input())
	p.pin(id, nil)
	assert.Equal(t, [3]string{}, p.os(id))
	assert.Equal(t, [2]string{}, input())

	// A newer detection that says nothing certain replaces the one before it.
	require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu", "", hoursAgo(1)}))
	assert.Equal(t, [2]string{osfamily.Linux, "Ubuntu"}, input())
	require.True(t, p.detect(id, detection{"", "", "", time.Now().UTC()}))
	assert.Equal(t, [2]string{}, input())
}

func (p *precedence) source(id uuid.UUID) *string {
	p.t.Helper()
	host, err := p.hosts.GetHost(p.ctx, id)
	require.NoError(p.t, err)
	return host.OSSource
}

// A rejected OS is not detected any more. It can still be set by hand.
func TestConfirmOS_Rejected(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu", "", hoursAgo(1)}))
	p.reject(id, "ubuntu")
	_, err := p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: osfamily.Linux, Name: "Ubuntu"})
	require.True(t, errors.IsConflict(err), "%v", err)
	assert.ErrorContains(t, err, "no detected OS")
	p.pin(id, &ManualOS{Family: osfamily.Linux, Name: "Ubuntu"})
	assert.Equal(t, 1, p.osDecisions(id)[0].Ended)
}
