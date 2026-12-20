//go:build integration

package db

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// Use actual inventory rows. No device or suggestion is needed to find a pair.
func TestHostIdentityMatches(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	selected, peer, keyOnly, certOnly := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO hosts (id, ip_address, hostname, mdns_name, mac_address) VALUES
		($1,'192.0.2.217',NULL,'Studio-217.Example.','02:00:00:00:02:17'),
		($2,'192.0.2.220',NULL,'studio-217.example','02:00:00:00:02:20'),
		($3,'192.0.2.218',NULL,NULL,NULL), ($4,'192.0.2.219',NULL,NULL,NULL)`,
		selected, peer, keyOnly, certOnly)
	t.Cleanup(func() {
		exec("DELETE FROM hosts WHERE id IN ($1,$2,$3,$4)", selected, peer, keyOnly, certOnly)
	})
	exec(`INSERT INTO host_dns_records (host_id, record_type, value) VALUES
		($1,'PTR','STUDIO-217.EXAMPLE.'), ($2,'TXT','studio-217.example')`, peer, keyOnly)
	const fingerprint = "SHA256:ABCDEF0123456789ABCDEF0123456789ABCDEF01234"
	exec(`INSERT INTO port_banners (host_id, port, ssh_key_fingerprint) VALUES
		($1,22,$4), ($1,2222,$4), ($2,22,replace($4,'ABC','abc')),
		($3,2222,'2048 ' || $4 || ' (RSA)'), ($3,22,'4096 ' || $4 || ' (RSA)')`,
		selected, peer, keyOnly, fingerprint)
	exec(`INSERT INTO certificates (host_id, port, subject_cn, issuer, not_before, not_after)
		SELECT id, 443, 'studio-217.example','Lab','2025-01-01 UTC','2026-01-01 UTC'
		FROM hosts WHERE id IN ($1,$2,$3)`, selected, peer, certOnly)

	first, total, err := repo.GetHostIdentityMatches(ctx, selected, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, first, 1)
	row := first[0]
	assert.Equal(t, peer, row.HostID, "two shared kinds outrank repeated ports")
	assert.Equal(t, "192.0.2.220", row.IPAddress)
	assert.Nil(t, row.DeviceID)
	assert.Nil(t, row.Hostname)
	require.Len(t, row.Shared, 2)
	assert.Equal(t, "certificate_metadata", row.Shared[0].Kind)
	require.Len(t, row.Shared[0].Values, 1)
	assert.Contains(t, row.Shared[0].Values[0], "studio-217.example")
	assert.Equal(t, HostIdentityEvidence{Kind: "name", Values: []string{"studio-217.example"}}, row.Shared[1])
	assert.Equal(t, []HostIdentityEvidence{
		{Kind: "mac", Values: []string{"02:00:00:00:02:17"}, OtherValues: []string{"02:00:00:00:02:20"}},
	}, row.Differences)

	rest, total, err := repo.GetHostIdentityMatches(ctx, selected, 1, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	require.Len(t, rest, 2)
	assert.Equal(t, keyOnly, rest[0].HostID)
	assert.Equal(t, []HostIdentityEvidence{{Kind: "ssh_key", Values: []string{fingerprint}}}, rest[0].Shared)
	assert.Equal(t, []HostIdentityEvidence{}, rest[0].Differences, "absent evidence is not contradictory")
	assert.Equal(t, certOnly, rest[1].HostID)
	assert.Equal(t, row.Shared[:1], rest[1].Shared)

	exec("UPDATE certificates SET not_after=not_after + interval '1 second' WHERE host_id=$1", certOnly)
	empty, total, err := repo.GetHostIdentityMatches(ctx, selected, 2, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total, "common name and issuer alone do not establish matching metadata")
	assert.Equal(t, []HostIdentityMatch{}, empty)
}

func TestHostIdentityMatchesRespectDeviceDecisions(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	devices := NewDeviceRepository(database)
	a, b := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, mac_address) VALUES
		($1,'192.0.2.221','02:00:00:00:02:21'), ($2,'192.0.2.222','02:00:00:00:02:21')`, a, b)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, "DELETE FROM device_suggestion_decisions WHERE host_id=$1", a)
		assert.NoError(t, err)
		_, err = database.ExecContext(ctx, "DELETE FROM hosts WHERE id IN ($1,$2)", a, b)
		assert.NoError(t, err)
	})
	device, err := devices.CreateDevice(ctx, CreateDeviceInput{Name: "Printer 221"})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, devices.DeleteDevice(ctx, device.ID)) })
	require.NoError(t, devices.AttachHost(ctx, device.ID, b))
	read := func(host uuid.UUID, count int) []HostIdentityMatch {
		t.Helper()
		data, total, err := repo.GetHostIdentityMatches(ctx, host, 0, 5)
		require.NoError(t, err)
		require.Len(t, data, count)
		assert.Equal(t, int64(count), total)
		return data
	}
	match := read(a, 1)[0]
	assert.Equal(t, &device.ID, match.DeviceID)
	assert.Equal(t, &device.Name, match.DeviceName)
	assert.Equal(t, []HostIdentityEvidence{{Kind: "mac", Values: []string{"02:00:00:00:02:21"}}}, match.Shared)
	require.NoError(t, devices.UpsertSuggestion(ctx, a, device.ID, 60, "Shared MAC"))
	pending, err := devices.GetSuggestionsForDiscovery(ctx, []uuid.UUID{a})
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, devices.DismissSuggestion(ctx, pending[0].ID, DecisionActor{Kind: "config_key"}))
	read(a, 0)
	read(b, 0)
	require.NoError(t, devices.UpsertSuggestion(ctx, a, device.ID, 70, "Shared MAC"))
	read(a, 0)
	require.NoError(t, devices.UpsertSuggestion(ctx, a, device.ID, 85, "Additional evidence"))
	read(a, 1)
	require.NoError(t, devices.AttachHost(ctx, device.ID, a))
	read(a, 0)
	read(b, 0)
}

func TestHostIdentityMatchesIgnoreMissingAndManualEvidence(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	_, _, err := repo.GetHostIdentityMatches(ctx, uuid.New(), 0, 5)
	assert.True(t, errors.IsNotFound(err))
	name := "desk-223.example"
	first, err := repo.CreateHost(ctx, CreateHostInput{IPAddress: "192.0.2.223", Hostname: name})
	require.NoError(t, err)
	a := first.ID
	t.Cleanup(func() { assert.NoError(t, repo.DeleteHost(ctx, a)) })
	second, err := repo.CreateHost(ctx, CreateHostInput{IPAddress: "192.0.2.224"})
	require.NoError(t, err)
	b := second.ID
	t.Cleanup(func() { assert.NoError(t, repo.DeleteHost(ctx, b)) })
	_, err = database.ExecContext(ctx, `UPDATE hosts SET custom_name='Room 223', mdns_name='localhost.',
		hostname_source='ptr', mac_address='00:00:00:00:00:00' WHERE id IN ($1,$2)`, a, b)
	require.NoError(t, err)
	_, err = repo.UpdateHost(ctx, b, UpdateHostInput{Hostname: &name})
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO certificates (host_id, port, subject_cn, issuer)
		VALUES ($1,443,'desk-223.example','Lab'), ($2,443,'desk-223.example','Lab')`, a, b)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `INSERT INTO port_banners (host_id, port, ssh_key_fingerprint)
		VALUES ($1,22,'ERROR: no key'), ($2,22,'ERROR: no key'), ($1,2222,' '), ($2,2222,' ')`, a, b)
	require.NoError(t, err)
	data, total, err := repo.GetHostIdentityMatches(ctx, a, 0, 5)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Equal(t, []HostIdentityMatch{}, data)

	// Only independent name records count, even with stale hostname_source metadata.
	_, err = database.ExecContext(ctx, `INSERT INTO host_dns_records (host_id, record_type, value)
		VALUES ($1,'PTR','DESK-223.EXAMPLE.'), ($2,'PTR','desk-223.example')`, a, b)
	require.NoError(t, err)
	data, total, err = repo.GetHostIdentityMatches(ctx, a, 0, 5)
	require.NoError(t, err)
	require.Len(t, data, 1)
	assert.Equal(t, int64(1), total)
	assert.Equal(t, b, data[0].HostID)
	assert.Equal(t, []HostIdentityEvidence{{Kind: "name", Values: []string{"desk-223.example"}}}, data[0].Shared)
	assert.Empty(t, data[0].Differences)
}

func TestHostIdentityMatchesSSHFormats(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	a, b := uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address) VALUES
		($1,'192.0.2.225'), ($2,'192.0.2.226')`, a, b)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := database.ExecContext(ctx, "DELETE FROM hosts WHERE id IN ($1,$2)", a, b)
		assert.NoError(t, cleanupErr)
	})
	const (
		md5Text = "01:23:45:67:89:ab:cd:ef:01:23:45:67:89:ab:cd:ef"
		shaText = "SHA256:ABCDEF0123456789ABCDEF0123456789ABCDEF01234"
	)
	for _, tc := range []struct{ name, left, right, want string }{
		{"legacy", "2048 " + md5Text + " (RSA)", "MD5:" + strings.ToUpper(md5Text), "MD5:" + md5Text},
		{"modern", shaText, "256 " + shaText + "= (ED25519)", shaText},
		{"hybrid key label", "0 " + shaText + " (MLDSA44-ED25519)", shaText, shaText},
		{"incomparable", shaText, md5Text, ""},
		{"different case", shaText, strings.ReplaceAll(shaText, "ABC", "abc"), ""},
		{"unrecognized", "ERROR: " + shaText, "ERROR: " + shaText, ""},
		{"truncated", "MD5:00:01", "MD5:00:01", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := database.ExecContext(ctx, `INSERT INTO port_banners (host_id,port,ssh_key_fingerprint)
				VALUES ($1,22,$3), ($2,2222,$4) ON CONFLICT (host_id,port,protocol)
				DO UPDATE SET ssh_key_fingerprint=EXCLUDED.ssh_key_fingerprint`, a, b, tc.left, tc.right)
			require.NoError(t, err)
			rows, _, err := repo.GetHostIdentityMatches(ctx, a, 0, 5)
			require.NoError(t, err)
			if tc.want == "" {
				assert.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			assert.Equal(t, b, rows[0].HostID)
			assert.Equal(t, []HostIdentityEvidence{{Kind: "ssh_key", Values: []string{tc.want}}}, rows[0].Shared)
		})
	}
}
