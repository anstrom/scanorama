//go:build integration

package db

import (
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
)

// These tests record which answer about a host wins today when evidence arrives
// late, an operator changes an answer or two hosts are merged. A comment with an
// issue number marks behavior that the issue changes. Update the test with that
// change and don't read it as a rule. The agreed rules are in
// docs/PRODUCT_INVENTORY.md, with examples in test/fixtures/identity.
type precedence struct {
	*retentionFixture
	hosts    *HostRepository
	identity *IdentityRepository
}

func newPrecedence(t *testing.T) *precedence {
	f := newRetentionFixture(t).migrate()
	return &precedence{f, NewHostRepository(f.db), NewIdentityRepository(f.db)}
}

// current lists the scoped answers of a host as "product state".
func (p *precedence) current(id uuid.UUID) []string {
	p.t.Helper()
	report, err := p.identity.Host(p.ctx, id, nil)
	require.NoError(p.t, err)
	out := make([]string, 0, len(report.Current))
	for i := range report.Current {
		out = append(out, report.Current[i].Product+" "+report.Current[i].State)
	}
	slices.Sort(out)
	return out
}

// choose records an operator's scoped choice.
func (p *precedence) choose(id uuid.UUID, product string) *IdentityReport {
	p.t.Helper()
	report, err := p.identity.Host(p.ctx, id, &IdentityChange{
		Actor: "operator", Manual: &identity.Evidence{Name: product},
	})
	require.NoError(p.t, err)
	return report
}

func (p *precedence) answer(id uuid.UUID, c HostProductConfirmation) {
	p.t.Helper()
	_, err := p.hosts.SetHostProductConfirmation(p.ctx, id, c)
	require.NoError(p.t, err)
}

func (p *precedence) saved(id uuid.UUID) *HostProductConfirmation {
	p.t.Helper()
	got, err := p.hosts.GetHostProductConfirmation(p.ctx, id)
	require.NoError(p.t, err)
	return got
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
	report := func(name string, age time.Duration) {
		_, err := p.identity.Host(p.ctx, id, &IdentityChange{Import: &identity.Observation{
			Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Add(-age),
			Evidence: []identity.Evidence{{Signal: "os", Name: name}},
		}})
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
	assert.Equal(t, []string{"debian candidate", "ubuntu accepted"}, p.current(id))
	seen := p.detections(id)
	require.Len(t, seen, 1)
	assert.Equal(t, "Debian", seen[0].Name)

	// Neither does a reset of another host.
	other := p.host("192.0.2.11")
	p.pin(other, &ManualOS{Family: "Linux", Name: "RouterOS"})
	p.pin(other, nil)
	assert.Empty(t, p.current(other))
	assert.Equal(t, []string{"debian candidate", "ubuntu accepted"}, p.current(id))

	// A reset returns to the detection with its own time.
	p.pin(id, nil)
	assert.Equal(t, [3]string{"Linux", "Debian", ""}, p.os(id))
	report, err := p.identity.Host(p.ctx, id, nil)
	require.NoError(t, err)
	require.Len(t, report.Current, 1)
	assert.Equal(t, "debian", report.Current[0].Product)
	assert.True(t, seen[0].At.Equal(report.Current[0].ObservedAt))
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

func TestPrecedence_DeviceProductAnswer(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	role := p.role(id)
	for _, c := range []HostProductConfirmation{
		{Status: ProductConfirmed, ProductID: "devialet", Model: "Phantom I 108 dB", Reason: "label"},
		{Status: ProductConfirmed, ProductID: "apple-iphone"},
		{Status: ProductUnknown},
		{Status: ProductNone},
	} {
		p.answer(id, c)
		got := p.saved(id)
		require.NotNil(t, got)
		// Each answer replaces all of the one before it, which is not kept (#2158).
		assert.Equal(t, [4]string{c.Status, c.ProductID, c.Model, c.Reason},
			[4]string{got.Status, got.ProductID, got.Model, got.Reason})
		require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
		assert.Equal(t, role, p.role(id), "an answer about the product is no evidence of the role")
		assert.Empty(t, p.current(id), "the scoped inventory does not know this answer (#2158)")
	}
	require.NoError(t, p.hosts.ClearHostProductConfirmation(p.ctx, id))
	assert.Nil(t, p.saved(id))
}

func TestPrecedence_ScopedChoiceReplacedAndCleared(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	p.choose(id, "apple-iphone-13")
	report := p.choose(id, "apple-iphone-6")
	assert.Equal(t, []string{"apple-iphone-6 accepted"}, p.current(id))
	last := report.Decisions[len(report.Decisions)-1]
	last.Verdict, last.Supersedes = "revoked", last.ID
	_, err := p.identity.Host(p.ctx, id, &IdentityChange{Actor: "operator", Decision: &last})
	require.NoError(t, err)
	// The choice that was just cleared is offered again as a candidate. The agreed
	// rule suggests only what was observed (#2158).
	assert.Equal(t, []string{"apple-iphone-6 candidate"}, p.current(id))
}

// A fresh claim from another source disputes a scoped choice, where the agreed rule
// keeps the operator's answer (#2158). A pinned OS stays.
func TestPrecedence_OtherSourceDisputesChoice(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.10"
	id := p.host(ip)
	p.choose(id, "apple-iphone-6")
	p.pin(id, &ManualOS{Family: "Linux", Name: "Ubuntu"})
	require.Equal(t, []string{"apple-iphone-6 accepted", "ubuntu accepted"}, p.current(id))
	_, err := p.identity.Host(p.ctx, id, &IdentityChange{Import: &identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: time.Now().Add(-time.Hour),
		Evidence: []identity.Evidence{{Signal: "hardware", Name: "iPhone 13"}, {Signal: "os", Name: "Debian"}},
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"apple-iphone-13 disputed", "apple-iphone-6 disputed", "debian candidate", "ubuntu accepted",
	}, p.current(id))
}

// An expired scoped choice is stale in the report and missing from the host
// summary. The same model saved as the device product stays accepted. #2158 keeps
// the choice accepted and marks its evidence as stale.
func TestPrecedence_ChoiceWithExpiredEvidence(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.10")
	p.choose(id, "apple-iphone-6")
	p.answer(id, HostProductConfirmation{Status: ProductConfirmed, ProductID: "apple-iphone", Model: "iPhone 6"})
	summary := func() HostProducts {
		page, err := p.identity.HostProducts(p.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		return page[id]
	}
	require.Len(t, summary().Current, 1)

	// Stored claims repeat the time of their observation, so shorten the window
	// instead of changing times.
	p.identity.Policy.ObservationMaxAge = time.Nanosecond
	assert.Equal(t, []string{"apple-iphone-6 stale"}, p.current(id))
	assert.Empty(t, summary().Current)
	assert.Equal(t, "iPhone 6", summary().Model)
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

// The inferred role outlives the only signal for it until something refreshes the
// host (#2161).
func TestPrecedence_InferredRoleAfterThirtyDays(t *testing.T) {
	p := newPrecedence(t)
	ip := IPAddr{IP: net.ParseIP("192.0.2.10")}
	id := p.host(ip.String())
	p.advertise(id, ip, "iPhone15,4")
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	require.Equal(t, [2]string{"phone", "inferred"}, p.role(id))
	p.exec(`UPDATE identity_observations SET observed_at = now() - interval '31 days' WHERE host_id = $1`, id)
	assert.Equal(t, [2]string{"phone", "inferred"}, p.role(id))
	require.NoError(t, p.hosts.RefreshDeviceType(p.ctx, id))
	assert.Equal(t, [2]string{"unknown", "inferred"}, p.role(id))
}

// A model hint makes no claim, so no decision can name it (#2158).
func TestPrecedence_HintCannotBeRejected(t *testing.T) {
	p := newPrecedence(t)
	ip := IPAddr{IP: net.ParseIP("192.0.2.10")}
	id := p.host(ip.String())
	p.advertise(id, ip, "iPhone15,4")
	var basis string
	require.NoError(t, p.db.QueryRowContext(p.ctx,
		`SELECT id FROM identity_observations WHERE host_id = $1 AND source = 'mdns.device'`, id).Scan(&basis))
	_, err := p.identity.Host(p.ctx, id, &IdentityChange{Actor: "operator", Decision: &identity.Decision{
		BasisObservation: basis, Component: "hardware", Product: "apple-iphone-15",
		Field: "identity", Verdict: "rejected",
	}})
	assert.ErrorIs(t, err, ErrInvalidIdentity)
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
				p.answer(h.id, HostProductConfirmation{
					Status: ProductConfirmed, ProductID: "apple-iphone", Reason: h.note,
				})
				p.choose(h.id, h.model)
				_, err := p.hosts.SetManualDeviceType(p.ctx, h.id, &h.role, "")
				require.NoError(t, err)
			}
			target, source, os, role, note := older, newer, "Debian", "camera", "older"
			if reverse {
				target, source, os, role, note = newer, older, "Ubuntu", "server", "newer"
			}
			p.merge(target, source)

			// The target's answer wins and the other one is lost (#2160).
			assert.Equal(t, [3]string{"Linux", os, "manual"}, p.os(target))
			assert.Equal(t, [2]string{role, "manual"}, p.role(target))
			require.NotNil(t, p.saved(target))
			assert.Equal(t, note, p.saved(target).Reason)
			// The scoped inventory disputes the newest model and doesn't list the other
			// one (#2160). Its OS is the pin in the OS columns.
			assert.Equal(t, []string{"apple-iphone-6 disputed", strings.ToLower(os) + " accepted"}, p.current(target))
			report, err := p.identity.Host(p.ctx, target, nil)
			require.NoError(t, err)
			assert.Len(t, report.Decisions, 2, "both choices are in the history")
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
				page, err := p.identity.HostProducts(p.ctx, []uuid.UUID{id})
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
