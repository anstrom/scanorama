//go:build integration

package db

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hostnameTestIP returns an unused address whose host is deleted after the test.
func hostnameTestIP(t *testing.T, database *DB) IPAddr {
	t.Helper()
	id := uuid.NewString()
	ip := IPAddr{IP: net.ParseIP("2001:db8:" + id[:4] + ":" + id[4:8] + "::1915")}
	t.Cleanup(func() {
		_, err := database.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ip.String())
		assert.NoError(t, err)
	})
	return ip
}

// nameAndSource is a host's stored hostname and its source, "" for NULL.
type nameAndSource struct{ name, source string }

func addNamedHost(t *testing.T, database *DB, stored nameAndSource) (uuid.UUID, IPAddr) {
	t.Helper()
	ip, id := hostnameTestIP(t, database), uuid.New()
	_, err := database.ExecContext(context.Background(), `
		INSERT INTO hosts (id, ip_address, status, hostname, hostname_source)
		VALUES ($1, $2, 'up', NULLIF($3, ''), NULLIF($4, ''))`, id, ip.String(), stored.name, stored.source)
	require.NoError(t, err)
	return id, ip
}

func nameOf(host *Host) nameAndSource {
	var got nameAndSource
	if host.Hostname != nil {
		got.name = *host.Hostname
	}
	if host.HostnameSource != nil {
		got.source = *host.HostnameSource
	}
	return got
}

func storedName(t *testing.T, database *DB, ip IPAddr) nameAndSource {
	t.Helper()
	host, err := NewHostRepository(database).GetByIP(context.Background(), ip)
	require.NoError(t, err)
	return nameOf(host)
}

func TestSetPTRHostname(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	const old, ptr = "old.example.com", "ptr.example.com"

	for name, tc := range map[string]struct {
		stored nameAndSource
		ptr    string
		want   nameAndSource
	}{
		"no name yet":              {nameAndSource{}, ptr, nameAndSource{ptr, "ptr"}},
		"no name yet, no record":   {nameAndSource{}, "", nameAndSource{}},
		"record changed":           {nameAndSource{old, "ptr"}, ptr, nameAndSource{ptr, "ptr"}},
		"record unchanged":         {nameAndSource{ptr, "ptr"}, ptr, nameAndSource{ptr, "ptr"}},
		"record removed":           {nameAndSource{old, "ptr"}, "", nameAndSource{}},
		"manual, record changed":   {nameAndSource{old, "manual"}, ptr, nameAndSource{old, "manual"}},
		"manual, record removed":   {nameAndSource{old, "manual"}, "", nameAndSource{old, "manual"}},
		"unknown, record changed":  {nameAndSource{old, ""}, ptr, nameAndSource{old, ""}},
		"unknown, record the same": {nameAndSource{ptr, ""}, ptr, nameAndSource{ptr, ""}},
		"unknown, record removed":  {nameAndSource{old, ""}, "", nameAndSource{old, ""}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ip := addNamedHost(t, database, tc.stored)
			host, err := repo.GetByIP(context.Background(), ip)
			require.NoError(t, err)
			current, err := repo.SetPTRHostname(context.Background(), host, tc.ptr)
			require.NoError(t, err)
			assert.True(t, current)
			assert.Equal(t, tc.want, storedName(t, database, ip))
		})
	}
}

// An answer for a host that changed since it was read is not written.
func TestSetPTRHostname_HostChangedSinceRead(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	const old = "old.example.com"

	for name, tc := range map[string]struct {
		read   nameAndSource
		change string
		want   nameAndSource
	}{
		"named by a scan": {nameAndSource{},
			`hostname = 'scan.example.com', hostname_source = 'ptr'`, nameAndSource{"scan.example.com", "ptr"}},
		"renamed by a scan": {nameAndSource{old, "ptr"},
			`hostname = 'scan.example.com'`, nameAndSource{"scan.example.com", "ptr"}},
		"same name typed by a user": {nameAndSource{old, "ptr"},
			`hostname_source = 'manual'`, nameAndSource{old, "manual"}},
		"name cleared":          {nameAndSource{old, "ptr"}, `hostname = NULL, hostname_source = NULL`, nameAndSource{}},
		"moved":                 {nameAndSource{old, "ptr"}, `ip_address = ip_address + 1`, nameAndSource{old, "ptr"}},
		"moved, without a name": {nameAndSource{}, `ip_address = ip_address + 1`, nameAndSource{}},
		"gave up its address":   {nameAndSource{old, "ptr"}, `ip_vacated = TRUE`, nameAndSource{old, "ptr"}},
	} {
		for _, ptr := range []string{"", "ptr.example.com"} {
			t.Run(name+"/"+ptr, func(t *testing.T) {
				id, ip := addNamedHost(t, database, tc.read)
				t.Cleanup(func() { _, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, id) })
				host, err := repo.GetByIP(ctx, ip)
				require.NoError(t, err)
				_, err = database.ExecContext(ctx, `UPDATE hosts SET `+tc.change+` WHERE id = $1`, id)
				require.NoError(t, err)

				current, err := repo.SetPTRHostname(ctx, host, ptr)
				require.NoError(t, err)
				assert.False(t, current)
				after, err := repo.GetHost(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, tc.want, nameOf(after))
			})
		}
	}
}

// A scan reads an empty hostname as none; it is the same host all the same.
func TestSetPTRHostname_EmptyHostname(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()
	id, ip := addNamedHost(t, database, nameAndSource{})
	_, err := database.ExecContext(ctx, `UPDATE hosts SET hostname = '' WHERE id = $1`, id)
	require.NoError(t, err)
	host, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	require.Nil(t, host.Hostname)

	current, err := repo.SetPTRHostname(ctx, host, "ptr.example.com")
	require.NoError(t, err)
	assert.True(t, current)
	assert.Equal(t, nameAndSource{"ptr.example.com", "ptr"}, storedName(t, database, ip))
}

func TestUpsertForScan_HostnameSource(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	const old, seen = "old.example.com", "seen.example.com"

	for name, tc := range map[string]struct {
		stored  nameAndSource
		scanned string
		fromPTR bool
		want    nameAndSource
	}{
		"no name yet, PTR":           {nameAndSource{}, seen, true, nameAndSource{seen, "ptr"}},
		"no name yet, target":        {nameAndSource{}, seen, false, nameAndSource{seen, ""}},
		"the scan has no name":       {nameAndSource{old, "ptr"}, "", false, nameAndSource{old, "ptr"}},
		"ptr follows PTR":            {nameAndSource{old, "ptr"}, seen, true, nameAndSource{seen, "ptr"}},
		"target replaces ptr":        {nameAndSource{old, "ptr"}, seen, false, nameAndSource{seen, ""}},
		"target is the ptr name":     {nameAndSource{seen, "ptr"}, seen, false, nameAndSource{seen, "ptr"}},
		"unknown follows PTR":        {nameAndSource{old, ""}, seen, true, nameAndSource{seen, "ptr"}},
		"unknown is the PTR name":    {nameAndSource{seen, ""}, seen, true, nameAndSource{seen, "ptr"}},
		"manual stays, PTR":          {nameAndSource{old, "manual"}, seen, true, nameAndSource{old, "manual"}},
		"manual stays, target":       {nameAndSource{old, "manual"}, seen, false, nameAndSource{old, "manual"}},
		"manual stays, same PTR":     {nameAndSource{seen, "manual"}, seen, true, nameAndSource{seen, "manual"}},
		"mdns stays, PTR":            {nameAndSource{old, "mdns"}, seen, true, nameAndSource{old, "mdns"}},
		"source without a name, PTR": {nameAndSource{"", "manual"}, seen, true, nameAndSource{seen, "ptr"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ip := addNamedHost(t, database, tc.stored)
			upsert := repo.UpsertForScan
			if tc.fromPTR {
				upsert = repo.UpsertForScanWithPTR
			}
			host, err := upsert(context.Background(), ip, HostStatusUp, tc.scanned, "", time.Time{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, nameOf(host), "returned")
			assert.Equal(t, tc.want, storedName(t, database, ip), "stored")
		})
	}
}

func TestUpsertForScan_NewHostHostnameSource(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	fromPTR, named, unnamed := hostnameTestIP(t, database), hostnameTestIP(t, database), hostnameTestIP(t, database)
	_, err := repo.UpsertForScanWithPTR(ctx, fromPTR, HostStatusUp, "ptr.example.com", "", time.Time{})
	require.NoError(t, err)
	_, err = repo.UpsertForScan(ctx, named, HostStatusUp, "target.example.com", "", time.Time{})
	require.NoError(t, err)
	_, err = repo.UpsertForScanWithPTR(ctx, unnamed, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)

	assert.Equal(t, nameAndSource{"ptr.example.com", "ptr"}, storedName(t, database, fromPTR))
	assert.Equal(t, nameAndSource{"target.example.com", ""}, storedName(t, database, named))
	assert.Equal(t, nameAndSource{}, storedName(t, database, unnamed))
}

// A hostname entered through the API is recorded as manual, also over a PTR
// name, and clearing it clears the source.
func TestUserHostnameSource(t *testing.T) {
	database := connectTestDB(t)
	repo := NewHostRepository(database)
	ctx := context.Background()

	ip := hostnameTestIP(t, database)
	created, err := repo.CreateHost(ctx, CreateHostInput{IPAddress: ip.String(), Hostname: "typed.example.com"})
	require.NoError(t, err)
	assert.Equal(t, nameAndSource{"typed.example.com", "manual"}, nameOf(created))

	ip = hostnameTestIP(t, database)
	created, err = repo.CreateHost(ctx, CreateHostInput{IPAddress: ip.String()})
	require.NoError(t, err)
	assert.Equal(t, nameAndSource{}, nameOf(created))

	id, _ := addNamedHost(t, database, nameAndSource{"ptr.example.com", "ptr"})
	notes := "rack 4"
	updated, err := repo.UpdateHost(ctx, id, UpdateHostInput{Notes: &notes})
	require.NoError(t, err)
	assert.Equal(t, nameAndSource{"ptr.example.com", "ptr"}, nameOf(updated), "an edit of another field")

	typed, empty := "typed.example.com", ""
	updated, err = repo.UpdateHost(ctx, id, UpdateHostInput{Hostname: &typed})
	require.NoError(t, err)
	assert.Equal(t, nameAndSource{typed, "manual"}, nameOf(updated))

	updated, err = repo.UpdateHost(ctx, id, UpdateHostInput{Hostname: &empty})
	require.NoError(t, err)
	assert.Equal(t, nameAndSource{}, nameOf(updated))
}
