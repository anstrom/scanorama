//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// livePin is the ID of the only live OS pin of a host.
func (p *precedence) livePin(id uuid.UUID) string {
	p.t.Helper()
	live, err := NewDecisionRepository(p.db).Live(p.ctx, []uuid.UUID{id})
	require.NoError(p.t, err)
	var pins []string
	for i := range live[id] {
		if live[id][i].IsOSPin() {
			pins = append(pins, live[id][i].ID)
		}
	}
	require.Len(p.t, pins, 1)
	return pins[0]
}

// decide stores a decision that ends the live OS pin of a host.
func (p *precedence) decide(id uuid.UUID, d identity.OperatorDecision) {
	p.t.Helper()
	d.Supersedes = []string{p.livePin(id)}
	checked, err := identity.CheckDecision(d, testIdentityCatalog(p.t).ProductInfo)
	require.NoError(p.t, err)
	_, err = NewDecisionRepository(p.db).Decide(p.ctx, id, checked)
	require.NoError(p.t, err)
}

var appleTV = &ManualOS{Family: osfamily.IOS, Name: "tvOS", Reason: "AirPlay receiver"}

// However a pin ends, the host shows what was detected, its device type follows, and
// the next scan can change the OS again.
func TestOSPin_Ends(t *testing.T) {
	for name, end := range map[string]func(p *precedence, id uuid.UUID){
		"reset": func(p *precedence, id uuid.UUID) { p.pin(id, nil) },
		"revoked": func(p *precedence, id uuid.UUID) {
			p.decide(id, identity.OperatorDecision{Action: identity.ActionRevoke})
		},
		"rejected": func(p *precedence, id uuid.UUID) {
			p.decide(id, identity.OperatorDecision{Action: identity.ActionReject, Kind: productcatalog.OS,
				Scope: identity.HostScope(), Target: identity.Target{ProductID: "apple-tvos"}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPrecedence(t)
			id := p.host("192.0.2.10")
			require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu", "22.04", hoursAgo(2)}))
			p.pin(id, appleTV)
			require.Equal(t, string(devicetype.TVMedia), p.role(id)[0])

			end(p, id)
			assert.Equal(t, [3]string{osfamily.Linux, "Ubuntu", ""}, p.os(id))
			assert.NotEqual(t, string(devicetype.TVMedia), p.role(id)[0])
			host, err := p.hosts.GetHost(p.ctx, id)
			require.NoError(t, err)
			assert.NotContains(t, string(host.OSDetails), "manual_reason")

			require.True(t, p.detect(id, detection{osfamily.Linux, "Debian", "12", hoursAgo(1)}))
			assert.Equal(t, [3]string{osfamily.Linux, "Debian", ""}, p.os(id))
		})
	}
}

// Only the end of the pin changes the OS that is shown.
func TestOSPin_OtherDecisions(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu", "", hoursAgo(1)}))
	p.reject(id, "ubuntu")
	assert.Equal(t, [3]string{osfamily.Linux, "Ubuntu", ""}, p.os(id), "without a pin")
	p.pin(id, appleTV)
	p.reject(id, "debian")
	assert.Equal(t, [3]string{osfamily.IOS, "tvOS", "manual"}, p.os(id), "another OS")
}

// Clearing a pin shows the detection that counts now, and nothing without one.
func TestOSPin_RestoresWhatCounts(t *testing.T) {
	const ip = "192.0.2.11"
	type shown struct {
		os      [3]string
		version string
	}
	none := shown{}
	ubuntu := detection{osfamily.Linux, "Ubuntu Linux", "22.04", hoursAgo(5)}
	for name, tc := range map[string]struct {
		change func(p *precedence, id uuid.UUID)
		want   shown
	}{
		"the detection before the pin": {func(*precedence, uuid.UUID) {},
			shown{[3]string{osfamily.Linux, "Ubuntu Linux", ""}, "22.04"}},
		"a later one without details": {func(p *precedence, id uuid.UUID) {
			family, os, version, at := osfamily.Linux, "Debian", "12", hoursAgo(1)
			_, err := p.hosts.UpdateDetectedOS(p.ctx, ip, p.read(at),
				&Host{ID: id, OSFamily: &family, OSName: &os, OSVersion: &version, OSDetectedAt: &at})
			require.NoError(p.t, err)
		}, shown{[3]string{osfamily.Linux, "Debian", ""}, "12"}},
		"a later one of nothing certain": {func(p *precedence, id uuid.UUID) {
			p.detect(id, detection{"", "", "", hoursAgo(1)})
		}, none},
		"a later import": {func(p *precedence, id uuid.UUID) {
			p.report(id, ip, "Ubuntu", "24.04", hoursAgo(1))
		}, shown{[3]string{"", "Ubuntu", ""}, "24.04"}},
		"sources that differ": {func(p *precedence, id uuid.UUID) {
			p.report(id, ip, "Debian", "12", hoursAgo(1))
		}, none},
		"a rejected OS":     {func(p *precedence, id uuid.UUID) { p.reject(id, "ubuntu") }, none},
		"the device before": {func(p *precedence, id uuid.UUID) { p.reclaim(id) }, none},
		"another address": {func(p *precedence, id uuid.UUID) {
			p.exec(`UPDATE hosts SET ip_address = '192.0.2.20' WHERE id = $1`, id)
		}, none},
		"an old one": {func(p *precedence, id uuid.UUID) {
			p.exec(`UPDATE identity_observations SET observed_at = now() - interval '31 days' WHERE host_id = $1`, id)
		}, none},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPrecedence(t)
			id := p.host(ip)
			p.settle()
			require.True(t, p.detect(id, ubuntu))
			p.pin(id, appleTV)
			tc.change(p, id)
			p.pin(id, nil)
			host, err := p.hosts.GetHost(p.ctx, id)
			require.NoError(t, err)
			assert.Equal(t, tc.want, shown{p.os(id), value(host.OSVersion)})
			sig, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
			require.NoError(t, err)
			assert.False(t, sig.OSManual)
		})
	}
}

// What a reset shows can be confirmed as it is shown.
func TestOSPin_RestoredCanBeConfirmed(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	p.settle()
	at := hoursAgo(1)
	require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu Linux", "22.04", at}))
	p.report(id, "192.0.2.10", "Ubuntu", "24.04", at)
	p.pin(id, appleTV)
	p.pin(id, nil)
	host, err := p.hosts.GetHost(p.ctx, id)
	require.NoError(t, err)
	assert.Empty(t, value(host.OSVersion), "two sources differ")
	require.NotNil(t, host.OSDetectedAt)
	assert.True(t, at.Equal(*host.OSDetectedAt))
	_, err = p.hosts.ConfirmOS(p.ctx, id, SeenOS{value(host.OSFamily), value(host.OSName), value(host.OSVersion)})
	require.NoError(t, err)
}

// A host edit stores everything or nothing.
func TestUpdateHost_WithOS(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	notes := func() string {
		host, err := p.hosts.GetHost(p.ctx, id)
		require.NoError(t, err)
		return value(host.Notes)
	}
	update := func(text string, os *ManualOS) error {
		_, err := p.hosts.UpdateHost(p.ctx, id, UpdateHostInput{Notes: &text, OS: os})
		return err
	}
	require.NoError(t, update("first", appleTV))
	assert.Equal(t, "first", notes())
	assert.Equal(t, [3]string{osfamily.IOS, "tvOS", "manual"}, p.os(id))
	assert.Equal(t, string(devicetype.TVMedia), p.role(id)[0])
	assert.Len(t, p.osDecisions(id), 1)

	require.Error(t, update("second", &ManualOS{Family: osfamily.Linux, Name: "a\tb"}))
	assert.Equal(t, "first", notes(), "an OS that is refused")
	p.exec(`CREATE FUNCTION refuse_decision() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	p.exec(`CREATE TRIGGER refuse_decision BEFORE INSERT ON identity_decisions
		FOR EACH ROW EXECUTE FUNCTION refuse_decision()`)
	require.Error(t, update("third", &ManualOS{Family: osfamily.Linux}))
	assert.Equal(t, "first", notes(), "a decision that can't be stored")

	_, err := p.hosts.UpdateHost(p.ctx, id, UpdateHostInput{})
	assert.ErrorContains(t, err, "no valid fields")
}

// A new host with an OS has the device type that the OS stands for.
func TestCreateHost_ClassifiesManualOS(t *testing.T) {
	p := newPrecedence(t)
	host, err := p.hosts.CreateHost(p.ctx, CreateHostInput{
		IPAddress: "192.0.2.10", OSFamily: osfamily.IOS, OSName: "tvOS"})
	require.NoError(t, err)
	assert.Equal(t, string(devicetype.TVMedia), value(host.DeviceType))
	assert.Equal(t, string(devicetype.SourceInferred), value(host.DeviceTypeSource))

	host, err = p.hosts.CreateHost(p.ctx, CreateHostInput{IPAddress: "192.0.2.11"})
	require.NoError(t, err)
	assert.Nil(t, host.DeviceType, "nothing is known about it yet")
}
