//go:build integration

package db

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestSSHListenerOS(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.81"
	id := p.host(ip)
	p.exec("UPDATE hosts SET device_type='server', device_type_source='manual' WHERE id=$1", id)
	repo := NewBannerRepository(p.db)
	at := time.Now().Add(-time.Minute)
	grab := func(port int, greeting string) {
		t.Helper()
		requireHeld(t)(repo.UpsertSSHPortData(p.ctx, ip, &PortBanner{
			HostID: id, Port: port, Protocol: ProtocolTCP, Service: new("ssh"),
			RawBanner: &greeting, Read: p.read(at),
		}))
	}
	grab(2221, "SSH OpenSSH_90.1p2 SHA256:old-format")
	grab(2222, "SSH-2.0-dropbear_80.1")
	grab(2223, "SSH-2.0-OpenSSH_90.1p2 Ubuntu-1ubuntu1\x1b")
	grab(2224, "SSH-2.0-OpenSSH_90.1p2 Ubuntu-"+strings.Repeat("9", 260))
	assert.Empty(t, p.current(id))

	grab(22, debianSSHGreeting)
	os := p.resolve(id).Identity.OS
	require.Equal(t, new("debian"), os.ProductID)
	assert.Equal(t, new("15"), os.Version)
	require.NotNil(t, os.Evidence)
	assert.Equal(t, "ssh-banner", os.Evidence.Source)
	assert.WithinDuration(t, at, os.Evidence.ObservedAt, time.Microsecond)
	assert.False(t, p.resolve(id).Established.OS.Settled())
	page, total, err := p.hosts.ListHosts(p.ctx, &HostFilters{OSFamily: "Linux"}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, page, 1)
	assert.Equal(t, new("Debian"), page[0].OSName)

	// A later inconclusive grab has no reply to replace.
	at = at.Add(time.Second)
	requireHeld(t)(repo.UpsertPortBanner(p.ctx, ip, &PortBanner{
		HostID: id, Port: 22, Protocol: ProtocolTCP, Service: new("ssh"), ServiceGuessed: true, Read: p.read(at),
	}))
	assert.Equal(t, []string{"debian accepted"}, p.current(id))

	grab(2200, "SSH-2.0-OpenSSH_90.1p2 Ubuntu-4ubuntu7")
	os = p.resolve(id).Identity.OS
	assert.Nil(t, os.ProductID)
	assert.Equal(t, identity.SuggestionsConflicting, os.SuggestionState)

	at = at.Add(time.Second)
	require.True(t, p.store(id, ip, p.read(at), PortScan{Port: 2200, State: PortStateClosed}))
	assert.Equal(t, []string{"debian accepted"}, p.current(id))

	p.exec("UPDATE hosts SET device_type='router', device_type_source='manual' WHERE id=$1", id)
	requireHeld(t)(NewSNMPRepository(p.db).UpsertSNMPData(p.ctx, ip, &HostSNMPData{
		HostID: id, SysDescr: new("RouterOS 70.1"), Read: p.read(at),
	}))
	os = p.resolve(id).Identity.OS
	assert.Equal(t, new("RouterOS"), os.Label)
	assert.Equal(t, new("70.1"), os.Version)
	assert.Empty(t, os.Suggestions)
}

func TestSSHRefinesLinuxFingerprint(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.82"
	id := p.host(ip)
	p.exec("UPDATE hosts SET device_type='server', device_type_source='manual' WHERE id=$1", id)
	const kernel = "90.2.4"
	at := time.Now().Add(-time.Minute)
	p.detect(id, detection{"Linux", "Linux 90.2 - 91.4 or Linux 92.X", kernel, at})
	before := p.resolve(id).Identity.OS
	require.Equal(t, identity.AnswerAccepted, before.State)
	require.Nil(t, before.ProductID)
	require.Equal(t, new("Linux"), before.Family)

	storeSSHPackage(p, id, ip, at, debianSSHGreeting)
	resolution := p.resolve(id)
	os := resolution.Identity.OS
	require.Equal(t, new("Debian"), os.Label)
	assert.Equal(t, new("15"), os.Version)
	require.NotNil(t, os.Evidence)
	assert.Equal(t, "ssh-banner", os.Evidence.Source)
	require.NotNil(t, os.NmapGuess)
	assert.Equal(t, before.NmapGuess, os.NmapGuess)
	assert.Equal(t, kernel, os.NmapGuess.Version)
	assert.False(t, os.FingerprintAccepted)

	established := resolution.Established.OS
	assert.True(t, established.Known)
	assert.False(t, established.Settled())
	assert.Equal(t, os.Version, established.Version)
	assert.Nil(t, established.Accuracy)

	checkSSHInventory(p, id, os)

	requireHeld(t)(NewSNMPRepository(p.db).UpsertSNMPData(p.ctx, ip, &HostSNMPData{
		HostID: id, SysDescr: new("Ubuntu 90.04"), Read: p.read(at),
	}))
	assert.Equal(t, new("Ubuntu"), p.resolve(id).Identity.OS.Label)
	p.pin(id, &ManualOS{Family: "Linux", Name: "Debian", Version: "77"})
	assert.Equal(t, new("77"), p.resolve(id).Identity.OS.Version)
}

func TestSSHOSPrecedence(t *testing.T) {
	for _, tc := range []struct {
		title, role, applicability string
		fingerprint                detection
		label, family              *string
	}{
		{title: "unknown role", role: "unknown", applicability: identity.OSUndetermined,
			label: new("Debian"), family: new("Linux")},
		{title: "smart home", role: "smart_home", applicability: identity.OSEmbedded},
		{title: "windows fingerprint", role: "server", applicability: identity.OSGeneral,
			fingerprint: detection{Family: "Windows", Name: "Windows"}, family: new("Windows")},
		{title: "distribution fingerprint", role: "server", applicability: identity.OSGeneral,
			fingerprint: detection{Family: "Linux", Name: "Ubuntu"}, label: new("Ubuntu"), family: new("Linux")},
		{title: "legacy tie with an uncataloged distribution", role: "server", applicability: identity.OSGeneral,
			fingerprint: detection{Family: "Linux", Name: "Linux 92.X or Example Linux 90"},
			label:       new("Debian"), family: new("Linux")},
	} {
		t.Run(tc.title, func(t *testing.T) {
			p := newPrecedence(t)
			const ip = "192.0.2.83"
			id := p.host(ip)
			p.exec("UPDATE hosts SET device_type=$2, device_type_source='manual' WHERE id=$1", id, tc.role)
			at := time.Now().Add(-time.Minute)
			if tc.fingerprint.Name != "" {
				tc.fingerprint.At = at
				p.detect(id, tc.fingerprint)
			}
			storeSSHPackage(p, id, ip, at, debianSSHGreeting)
			os := p.resolve(id).Identity.OS
			assert.Equal(t, tc.applicability, os.Applicability)
			assert.Equal(t, tc.label, os.Label)
			assert.Equal(t, tc.family, os.Family)
			if tc.role == "unknown" {
				checkSSHInventory(p, id, os)
			}
		})
	}
}

func TestSSHRefinesTiedLinuxFingerprint(t *testing.T) {
	const kernel = "Linux 90.15 - 91.19"
	const router = "MikroTik RouterOS 90.2 - 90.5 (Linux 91.6.3)"
	const openWrt = "OpenWrt 90.02 (Linux 91.4)"
	for _, tc := range []struct {
		name, greeting string
		matches        []string
		label          *string
	}{
		{"Debian", debianSSHGreeting, []string{kernel, openWrt, router}, new("Debian")},
		{"Ubuntu", "SSH-2.0-OpenSSH_90.1p2 Ubuntu-4ubuntu7", []string{kernel, openWrt, router}, new("Ubuntu")},
		{"products only", debianSSHGreeting, []string{openWrt, router}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPrecedence(t)
			const ip = "192.0.2.84"
			id := p.host(ip)
			p.exec("UPDATE hosts SET device_type='server', device_type_source='manual' WHERE id=$1", id)
			at := time.Now().Add(-time.Minute)
			p.detect(id, detection{Family: "Linux", Name: strings.Join(tc.matches, " or "), At: at})
			p.exec(`UPDATE identity_observations
				SET evidence=jsonb_set(evidence, '{0,match_names}', to_jsonb($2::text[]))
				WHERE host_id=$1 AND source='host-os'`, id, pq.Array(tc.matches))
			before := p.resolve(id).Identity.OS
			require.Equal(t, identity.AnswerAccepted, before.State)
			require.Equal(t, new("Linux"), before.Family)
			require.Nil(t, before.Label)
			require.NotNil(t, before.NmapGuess)
			require.Equal(t, tc.matches, before.NmapGuess.MatchNames)

			storeSSHPackage(p, id, ip, at, tc.greeting)
			os := p.resolve(id).Identity.OS
			assert.Equal(t, tc.label, os.Label)
			assert.Equal(t, new("Linux"), os.Family)
			assert.Equal(t, before.NmapGuess, os.NmapGuess)
		})
	}
}

const debianSSHGreeting = "SSH-2.0-OpenSSH_90.1p2 Debian-4+deb15u2"

func storeSSHPackage(p *precedence, id uuid.UUID, ip string, at time.Time, greeting string) {
	p.t.Helper()
	requireHeld(p.t)(NewBannerRepository(p.db).UpsertSSHPortData(p.ctx, ip, &PortBanner{
		HostID: id, Port: 22, Protocol: ProtocolTCP, Service: new("ssh"),
		RawBanner: &greeting, Read: p.read(at),
	}))
}

func checkSSHInventory(p *precedence, id uuid.UUID, os identity.OSAnswer) {
	p.t.Helper()
	host, err := p.hosts.GetHost(p.ctx, id)
	require.NoError(p.t, err)
	assert.Equal(p.t, os.Label, host.OSName)
	assert.Equal(p.t, os.Version, host.OSVersion)

	page, total, err := p.hosts.ListHosts(p.ctx, &HostFilters{OSFamily: "Linux"}, 0, 10)
	require.NoError(p.t, err)
	require.EqualValues(p.t, 1, total)
	require.Len(p.t, page, 1)
	assert.Equal(p.t, id, page[0].ID)
	assert.Equal(p.t, os.Label, page[0].OSName)
	assert.Equal(p.t, os.Version, page[0].OSVersion)

	counts, err := NewStatsRepository(p.db).HostsByOSFamily(p.ctx)
	require.NoError(p.t, err)
	assert.Equal(p.t, []OSFamilyCount{{Family: "Linux", Count: 1}}, counts)
}
