//go:build integration

package db

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
)

type precedence struct {
	*retentionFixture
	hosts    *HostRepository
	identity *IdentityRepository
}

func newPrecedence(t *testing.T) *precedence {
	f := newMigratedRetentionFixture(t)
	return &precedence{f, NewHostRepository(f.db), NewIdentityRepository(f.db)}
}

// current lists the scoped answers of a host as "product state".
func (p *precedence) current(id uuid.UUID) []string {
	p.t.Helper()
	os := p.resolve(id).Identity.OS
	out := []string{}
	if os.ProductID != nil {
		out = append(out, *os.ProductID+" "+string(os.State))
	}
	return out
}

func (p *precedence) pin(id uuid.UUID, os *ManualOS) {
	p.t.Helper()
	_, err := p.hosts.SetManualOS(p.ctx, id, os)
	require.NoError(p.t, err)
}

// os is the stored OS: family, name and source.
func (p *precedence) os(id uuid.UUID) [3]string {
	p.t.Helper()
	host, err := p.hosts.GetHost(p.ctx, id)
	require.NoError(p.t, err)
	return [3]string{value(host.OSFamily), value(host.OSName), value(host.OSSource)}
}

// role is the stored device type and its source.
func (p *precedence) role(id uuid.UUID) [2]string {
	p.t.Helper()
	host, err := p.hosts.GetHost(p.ctx, id)
	require.NoError(p.t, err)
	return [2]string{value(host.DeviceType), value(host.DeviceTypeSource)}
}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (p *precedence) advertise(id uuid.UUID, ip IPAddr, model string) {
	p.t.Helper()
	snapshot, err := p.hosts.MDNSSnapshot(p.ctx)
	require.NoError(p.t, err)
	saved, err := p.hosts.UpdateMDNSInfo(p.ctx, id, ip, MDNSInfo{
		Model: model, Snapshot: snapshot, ObservedAt: time.Now(),
	})
	require.NoError(p.t, err)
	require.True(p.t, saved)
}

func (p *precedence) merge(target, source uuid.UUID) {
	p.t.Helper()
	_, err := p.hosts.MergeHosts(p.ctx, target, source)
	require.NoError(p.t, err)
}

func TestPrecedence_LateOlderReport(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.10"
	id := p.host(ip)
	p.settle()
	report := func(name string, age time.Duration) {
		_, err := p.identity.Host(p.ctx, id, &identity.Observation{
			Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Add(-age),
			Evidence: []identity.Evidence{{Signal: "os", Name: name}},
		})
		require.NoError(t, err)
	}
	report("Debian", time.Hour)
	report("Ubuntu", 2*time.Hour)
	assert.Equal(t, []string{"debian accepted"}, p.current(id))
}

func TestPrecedence_PinnedOS(t *testing.T) {
	p := newPrecedence(t)
	ip := IPAddr{IP: net.ParseIP("192.0.2.10")}
	id := p.host(ip.String())
	p.pin(id, &ManualOS{Family: "Linux", Name: "Ubuntu"})
	assert.Equal(t, []string{"ubuntu accepted"}, p.current(id))

	// A later detection is kept as evidence and doesn't replace the pin.
	scanReportsOS(t, p.hosts, ip, "Linux", "Debian")
	assert.Equal(t, [3]string{"Linux", "Ubuntu", "manual"}, p.os(id))
	assert.Equal(t, []string{"ubuntu accepted"}, p.current(id))
	seen := p.detections(id)
	require.Len(t, seen, 1)
	assert.Equal(t, "Debian", seen[0].Name)

	// Neither does a reset of another host.
	other := p.host("192.0.2.11")
	p.pin(other, &ManualOS{Family: "Linux", Name: "RouterOS"})
	p.pin(other, nil)
	assert.Empty(t, p.current(other))
	assert.Equal(t, []string{"ubuntu accepted"}, p.current(id))

	// A reset returns to the detection with its own time.
	p.pin(id, nil)
	assert.Equal(t, [3]string{"Linux", "Debian", ""}, p.os(id))
	os := p.resolve(id).Identity.OS
	require.Equal(t, "debian", *os.ProductID)
	assert.True(t, seen[0].At.Equal(os.Evidence.ObservedAt))
}

func TestPrecedence_OSPinWithoutProduct(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	p.pin(id, &ManualOS{Family: "Linux", Name: "Ubuntu"})
	p.pin(id, &ManualOS{Family: "Linux", Name: "Rocky Linux 9"})
	assert.Equal(t, [3]string{"Linux", "Rocky Linux 9", "manual"}, p.os(id))
	assert.Empty(t, p.current(id), "a name outside the catalog replaces Ubuntu")
	p.pin(id, &ManualOS{Family: "Linux"})
	assert.Equal(t, [3]string{"Linux", "", "manual"}, p.os(id))
	assert.Empty(t, p.current(id), "so does a family")
	p.pin(id, &ManualOS{Family: "Linux", Name: "Debian"})
	assert.Equal(t, []string{"debian accepted"}, p.current(id))
}

func TestPrecedence_ScopedChoice(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.10"
	id := p.host(ip)
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	assert.Equal(t, [2]string{"unknown", "inferred"}, p.role(id))
	d := hardwareChoice("")
	d.Target.ProductID = "apple-iphone-6"
	p.choose(id, d)
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	assert.Equal(t, [2]string{"phone", "inferred"}, p.role(id))
	p.pin(id, &ManualOS{Family: "Linux", Name: "Ubuntu"})
	_, err := p.identity.Host(p.ctx, id, &identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Add(-time.Hour),
		Evidence: []identity.Evidence{{Signal: "hardware", Name: "iPhone 13"}, {Signal: "os", Name: "Debian"}},
	})
	require.NoError(t, err)
	got := p.resolve(id).Identity
	assert.Equal(t, "apple-iphone-6", *got.Hardware.ProductID)
	assert.Equal(t, "ubuntu", *got.OS.ProductID)
	p.exec(`UPDATE identity_decisions SET decided_at=now()-interval '40 days' WHERE host_id=$1`, id)
	answer := p.resolve(id).Identity.Hardware
	require.Equal(t, identity.AnswerAccepted, answer.State)
	assert.Equal(t, identity.EvidenceStale, answer.Evidence.State)
}

func TestPrecedence_DeviceType(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	p.exec(`UPDATE hosts SET vendor = 'Synology Incorporated' WHERE id = $1`, id)
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	require.Equal(t, [2]string{"nas", "inferred"}, p.role(id))
	set := func(role *devicetype.Type) {
		_, err := p.hosts.SetManualDeviceType(p.ctx, id, role, "")
		require.NoError(t, err)
	}
	server, camera := devicetype.Server, devicetype.Camera
	set(&server)
	set(&camera)
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	assert.True(t, errors.IsConflict(p.hosts.ReclassifyDeviceType(p.ctx, id)))
	assert.Equal(t, [2]string{"camera", "manual"}, p.role(id))
	set(nil)
	assert.Equal(t, [2]string{"nas", "inferred"}, p.role(id), "clearing infers again and restores no earlier choice")
}

func TestPrecedence_RejectReportedModel(t *testing.T) {
	p := newPrecedence(t)
	ip := IPAddr{IP: net.ParseIP("192.0.2.10")}
	id := p.host(ip.String())
	p.advertise(id, ip, "iPhone15,4")
	before := p.resolve(id).Identity.Hardware
	require.Equal(t, identity.AnswerAccepted, before.State)
	require.Equal(t, "apple-iphone-15", value(before.ProductID))
	require.Empty(t, before.Suggestions)
	d := hardwareChoice("")
	d.Action, d.Target.ProductID = identity.ActionReject, "apple-iphone-15"
	p.choose(id, d)
	after := p.resolve(id).Identity.Hardware
	assert.Nil(t, after.ProductID)
	assert.Equal(t, identity.SupportNotAssessed, after.Support)
	assert.Empty(t, after.Suggestions)
	assert.Len(t, after.Rejected, 1)
}

// The model of a printer that a laptop shares is not one of the laptop.
func TestPrecedence_SharedPrinterKeepsModel(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.10"
	id := p.host(ip)
	p.advertise(id, IPAddr{IP: net.ParseIP(ip)}, "MacBookPro18,3")
	model := func() string {
		signals, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, id)
		require.NoError(t, err)
		return signals.MDNSModel
	}
	require.Equal(t, "MacBookPro18,3", model())
	snapshot, err := p.hosts.MDNSSnapshot(p.ctx)
	require.NoError(t, err)
	saved, err := p.hosts.SaveMDNSServices(p.ctx, ip, snapshot, time.Now(),
		[]MDNSService{{Type: "_ipp._tcp", Port: 631, Model: "HP LaserJet"}})
	require.NoError(t, err)
	require.True(t, saved)
	assert.Equal(t, "MacBookPro18,3", model())
}

func TestPrecedence_Merge(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		name := map[bool]string{false: "forward", true: "reverse"}[reverse]
		t.Run(name, func(t *testing.T) {
			p := newPrecedence(t)
			older, newer := p.host("192.0.2.10"), p.host("192.0.2.11")
			camera, server := devicetype.Camera, devicetype.Server
			for _, h := range []struct {
				id              uuid.UUID
				os, model, note string
				role            devicetype.Type
			}{
				{older, "Debian", "apple-iphone-13", "older", camera},
				{newer, "Ubuntu", "apple-iphone-6", "newer", server},
			} {
				p.pin(h.id, &ManualOS{Family: "Linux", Name: h.os})
				d := hardwareChoice("")
				d.Target.ProductID, d.Reason = h.model, h.note
				p.choose(h.id, d)
				_, err := p.hosts.SetManualDeviceType(p.ctx, h.id, &h.role, "")
				require.NoError(t, err)
			}
			target, source, role := older, newer, "camera"
			if reverse {
				target, source, role = newer, older, "server"
			}
			p.merge(target, source)

			assert.Equal(t, [3]string{"", "", "manual"}, p.os(target))
			knowledge, err := NewSmartScanRepository(p.db).Knowledge(p.ctx, []uuid.UUID{target})
			require.NoError(t, err)
			assert.False(t, knowledge[target].HasOS(), "a disputed pin cannot select a profile")
			signals, _, err := p.hosts.LoadDeviceTypeSignals(p.ctx, target)
			require.NoError(t, err)
			assert.False(t, signals.OSManual)
			assert.Empty(t, signals.OSFamily)
			scheduled, err := NewSchedulerRepository(p.db).HostsForScheduledScan(p.ctx,
				ScheduledScanFilter{OSFamily: []string{"Linux"}})
			require.NoError(t, err)
			assert.Empty(t, scheduled)
			assert.Equal(t, [2]string{role, "manual"}, p.role(target))
			got := p.resolve(target).Identity
			assert.Equal(t, identity.AnswerDisputed, got.OS.State)
			require.NotNil(t, got.OS.Shown)
			assert.Equal(t, "Ubuntu", got.OS.Shown.Label)
			assert.Equal(t, identity.AnswerDisputed, got.Hardware.State)
			assert.Len(t, got.Hardware.Choices, 2)
		})
	}
}

// A merge keeps the certificate evidence of the address that stays.
func TestPrecedence_MergeKeepsCertificateEvidence(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		name := map[bool]string{false: "forward", true: "reverse"}[reverse]
		t.Run(name, func(t *testing.T) {
			p := newPrecedence(t)
			printer, duplicate := p.host("192.0.2.10"), p.host("192.0.2.11")
			p.exec(`UPDATE hosts SET status = 'down', last_seen = now() - interval '2 hours' WHERE id = $1`, duplicate)
			p.certificate(printer, "192.0.2.10", "HPIABC123", "HPIABC123")
			issuers := func(id uuid.UUID) []string {
				page, err := p.identity.HostPlatform(p.ctx, []uuid.UUID{id})
				require.NoError(t, err)
				return page[id].CertIssuers
			}
			require.Equal(t, []string{"HPIABC123"}, issuers(printer))
			target, source := printer, duplicate
			if reverse {
				target, source = duplicate, printer
			}
			p.merge(target, source)
			host, err := p.hosts.GetHost(p.ctx, target)
			require.NoError(t, err)
			require.Equal(t, "192.0.2.10", host.IPAddress.String())
			assert.Equal(t, []string{"HPIABC123"}, issuers(target))
		})
	}
}
