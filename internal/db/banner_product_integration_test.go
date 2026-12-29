//go:build integration

package db

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func (f *retentionFixture) grabProduct(id uuid.UUID, ip string, at time.Time, b PortBanner) {
	f.t.Helper()
	b.HostID, b.Protocol, b.Read = id, ProtocolTCP, f.read(at)
	requireHeld(f.t)(NewBannerRepository(f.db).UpsertPortBanner(f.ctx, ip, &b))
}

func TestBannerProducts(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.24"
	id := f.host(ip)
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
	grab := func(b PortBanner) { f.grabProduct(id, ip, at, b) }
	grab(PortBanner{Port: 22, Service: strPtr("ssh"), Version: strPtr("OpenSSH_9.6p1"),
		RawBanner: strPtr("SSH OpenSSH_9.6p1 SHA256:private")})
	// A plain fingerprint can call any SSH greeting OpenSSH.
	grab(PortBanner{Port: 2222, Service: strPtr("OpenSSH"), RawBanner: strPtr("SSH-2.0-dropbear_2022.83 example")})
	grab(PortBanner{Port: 80, Service: strPtr("http"), Version: strPtr("nginx/1.24.0 (Ubuntu)")})
	grab(PortBanner{Port: 443, HTTPResponseHeaders: JSONB(`{"Server":"nginx","X-Powered-By":"GitLab"}`)})
	grab(PortBanner{Port: 8080, HTTPResponseHeaders: JSONB(`{"Server":"lighttpd/1.4.75"}`)})
	grab(PortBanner{Port: 8081, HTTPResponseHeaders: JSONB(`{"Server":"envoy"}`)})
	grab(PortBanner{Port: 8082, HTTPResponseHeaders: JSONB(`{"Server":"lighttpd-test/1.4.75"}`)})
	grab(PortBanner{Port: 8083, HTTPResponseHeaders: JSONB(`{"Server":"envoy-test"}`)})
	script := &PortBanner{HostID: id, Protocol: ProtocolTCP, Port: 2223, Read: f.read(at),
		RawBanner: strPtr("SSH-2.0-OpenSSH_8.9p1 Ubuntu")}
	requireHeld(t)(NewBannerRepository(f.db).UpsertNSEPortData(f.ctx, ip, script))

	got := f.resolve(id).Identity
	assert.Equal(t, identity.AnswerUnidentified, got.OS.State)
	assert.Equal(t, identity.AnswerUnidentified, got.Hardware.State)
	require.Len(t, got.Software, 7)
	for i, want := range []struct {
		port            int
		product, source string
		version         *string
	}{
		{22, "openbsd-openssh", SourceBannerGrab, strPtr("9.6p1")},
		{80, "nginx", SourceBannerGrab, strPtr("1.24.0")},
		{443, "nginx", SourceBannerGrab, nil},
		{2222, "dropbear", SourceBannerGrab, strPtr("2022.83")},
		{2223, "openbsd-openssh", SourceNmapScript, strPtr("8.9p1")},
		{8080, "lighttpd", SourceBannerGrab, strPtr("1.4.75")},
		{8081, "envoy-proxy", SourceBannerGrab, nil},
	} {
		a := got.Software[i]
		assert.Equal(t, identity.AnswerAccepted, a.State)
		assert.Equal(t, strPtr(want.product), a.ProductID)
		assert.Equal(t, want.version, a.Version)
		ep := identity.Endpoint{Address: ip, Port: want.port, Transport: "tcp"}
		assert.Equal(t, identity.EndpointScope(ep), a.Scope)
		assert.Equal(t, &identity.AnswerEvidence{
			State: identity.EvidenceFresh, Source: want.source, ObservedAt: at,
		}, a.Evidence)
	}
	assert.Zero(t, f.count("SELECT count(*) FROM identity_observations WHERE host_id=$1", id))
}

func TestBannerProductEligibility(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.25"
	id := f.host(ip)
	at := time.Now().Add(-time.Hour)
	for port, seen := range map[int]time.Time{80: at, 81: at.Add(-31 * 24 * time.Hour), 82: at} {
		f.grabProduct(id, ip, seen, PortBanner{Port: port, Version: strPtr("nginx/1.24.0")})
	}
	f.listener(id, 82, "closed", at.Add(time.Minute))
	f.listener(id, 82, "open", at.Add(2*time.Minute))
	assert.Equal(t, []string{"banner-grab|observed|80/tcp|nginx|1.24.0"}, f.reported(id, defaultRules(t)))
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", id)
	assert.Empty(t, f.resolve(id).Identity.Software)
	f.exec("UPDATE hosts SET ip_vacated=false WHERE id=$1", id)
	assert.Empty(t, f.resolve(id).Identity.Software)
}

func TestBannerProductPrecedence(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.26"
	id := f.host(ip)
	at := time.Now().Add(-time.Hour)
	f.product(id, ip, at.Add(-time.Minute), 443, "nginx httpd", "1.22")
	f.grabProduct(id, ip, at, PortBanner{Port: 443, Version: strPtr("nginx/1.24")})
	only := func() identity.SoftwareAnswer {
		t.Helper()
		got := f.resolve(id).Identity.Software
		require.Len(t, got, 1)
		return got[0]
	}
	assert.Equal(t, strPtr("1.24"), only().Version)
	assert.Equal(t, SourceBannerGrab, only().Evidence.Source)
	reject := softwareChoice(ip, "", 443)
	reject.Action, reject.Target.ProductID = identity.ActionReject, "nginx"
	d := f.choose(id, reject)
	f.grabProduct(id, ip, at.Add(time.Minute), PortBanner{Port: 443, Version: strPtr("nginx/1.25")})
	assert.Nil(t, only().ProductID)
	assert.Len(t, only().Rejected, 1)
	f.choose(id, identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{d.ID}})
	assert.Equal(t, strPtr("1.25"), only().Version)
	f.product(id, ip, at.Add(2*time.Minute), 443, "nginx", "1.26")
	assert.Equal(t, strPtr("1.26"), only().Version)
	assert.Equal(t, SourcePortScan, only().Evidence.Source)
	f.product(id, ip, at.Add(3*time.Minute), 443, "Apache httpd", "2.4")
	assert.Len(t, f.resolve(id).Identity.Software, 2, "each product has its own answer")
}

func TestBannerProductFindings(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, other = "192.0.2.27", "192.0.2.28"
	id, unknown := f.host(ip), f.host(other)
	at := time.Now().Add(-time.Hour)
	f.grabProduct(id, ip, at, PortBanner{Port: 443, HTTPResponseHeaders: JSONB(`{"Server":"GitLab/17.8.2"}`)})
	for i, b := range []PortBanner{
		{Version: strPtr("Example/17.8.2")},
		{Service: strPtr("GitLab"), Version: strPtr("17.8.2")},
		{ServiceGuessed: true, Service: strPtr("GitLab"), Version: strPtr("GitLab/17.8.2")},
		{RawBanner: strPtr("Welcome to GitLab/17.8.2"), HTTPTitle: strPtr("GitLab/17.8.2")},
		{Version: strPtr("SSH")},
		{Version: strPtr("GitLab/17.8.2"),
			HTTPResponseHeaders: JSONB(`{"Server":"GitLab/17.8.2 ` + strings.Repeat("x", 100) + `"}`)},
	} {
		b.Port = 8000 + i
		f.grabProduct(unknown, other, at, b)
	}
	f.certificate(unknown, other, "GitLab", "Example")
	assert.Empty(t, f.resolve(unknown).Identity.Software)
	repo := NewIdentityRepository(f.db)
	repo.Policy.SnapshotMaxAge = 100 * 365 * 24 * time.Hour
	require.NoError(t, repo.Reevaluate(f.ctx, false))
	assert.Zero(t, f.count("SELECT count(*) FROM identity_findings WHERE host_id=$1", unknown))
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM identity_findings WHERE host_id=$1
		AND findings->0->>'state'='open' AND findings->0->>'product'='gitlab'`, id))
}
