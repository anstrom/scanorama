//go:build integration

package scanning

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// osScanResult is what a scan reports for a host on which it detected an OS of
// the given family, when nmap was done with the host at end.
func osScanResult(t *testing.T, ip, family, name string, end time.Time) *Host {
	t.Helper()
	h := makeNmapHost(ip, nil, []nmap.OSMatch{{Name: name, Accuracy: 95, Classes: []nmap.OSClass{
		{Vendor: family, Family: family, Type: "general purpose", OSGeneration: "10"},
	}}})
	h.StartTime, h.EndTime = nmap.Timestamp(end.Add(-time.Minute)), nmap.Timestamp(end)
	host := convertNmapHost(&h)
	require.NotNil(t, host)
	return host
}

// #1941: scan A reads a host and is delayed. A discovery run and scan B, which
// detected its OS later, write to the host before A writes its own OS.
func TestPersistOSData_KeepsFieldsChangedSinceUpsert(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	hostRepo := db.NewHostRepository(database)
	const ip = "198.51.100.41"
	cleanupHost(t, database, ip)
	ipAddr := db.IPAddr{IP: net.ParseIP(ip)}
	detected := time.Now().Add(-time.Hour).Truncate(time.Second)
	scanA := osScanResult(t, ip, "Linux", "Linux 6.1", detected)
	scanB := osScanResult(t, ip, "Windows", "Windows 10", detected.Add(time.Minute))

	copyA, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, scanA)
	require.NoError(t, err)
	require.Nil(t, copyA.ResponseTimeMS)
	require.Nil(t, copyA.DiscoveryMethod)

	require.NoError(t, db.NewDiscoveryRepository(database).UpdateDiscoveredHost(ctx, &db.DiscoveredHost{
		IPAddress: ip, Status: db.HostStatusUp, Method: db.DiscoveryMethodPing, ResponseTimeMS: 1,
	}))
	copyB, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, scanB)
	require.NoError(t, err)
	persistOSData(ctx, hostRepo, copyB, scanB)
	require.NoError(t, hostRepo.MarkDownForScan(ctx, ipAddr))
	want, err := hostRepo.GetByIP(ctx, ipAddr)
	require.NoError(t, err)
	require.NotNil(t, want.OSName)
	require.Equal(t, "Windows 10", *want.OSName)

	persistOSData(ctx, hostRepo, copyA, scanA)

	got, err := hostRepo.GetByIP(ctx, ipAddr)
	require.NoError(t, err)
	if assert.NotNil(t, got.ResponseTimeMS, "the response time discovery measured") {
		assert.Equal(t, 1, *got.ResponseTimeMS)
	}
	assert.Equal(t, db.HostStatusDown, got.Status)
	if assert.NotNil(t, got.DiscoveryMethod) {
		assert.Equal(t, db.DiscoveryMethodPing, *got.DiscoveryMethod)
	}
	require.NotNil(t, got.OSName)
	assert.Equal(t, "Windows 10", *got.OSName, "the later detection")
	assert.Equal(t, want, got, "an older detection changes nothing")
}

// Two detections leave the later one, whichever is stored last. What counts is
// when nmap was done with the host. On a host whose OS a user set or confirmed,
// that is the detection in os_details, and the user's OS stays.
func TestStoreHostResults_LaterOSDetectionWins(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	hostRepo := db.NewHostRepository(database)
	const ip = "198.51.100.42"
	ipAddr := db.IPAddr{IP: net.ParseIP(ip)}
	first := time.Now().Add(-time.Hour).Truncate(time.Second)
	str := func(s string) *string { return &s }

	for _, tt := range []struct {
		name          string
		linux         time.Time // The Windows detection is at first and is stored first.
		source        string
		wantOS        string
		wantDetection string
	}{
		{"stored in order", first.Add(time.Second), "", "Linux 6.1", "Linux 6.1"},
		{"stored out of order", first.Add(-time.Second), "", "Windows 10", "Windows 10"},
		{"same second", first, "", "Linux 6.1", "Linux 6.1"},
		{"manual, in order", first.Add(time.Second), "manual", "FreeBSD", "Linux 6.1"},
		{"manual, out of order", first.Add(-time.Second), "manual", "FreeBSD", "Windows 10"},
		{"confirmed, in order", first.Add(time.Second), "confirmed", "Windows 10", "Linux 6.1"},
		{"confirmed, out of order", first.Add(-time.Second), "confirmed", "Windows 10", "Windows 10"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cleanupHost(t, database, ip)
			jobID := uuid.New()
			createScanJobForTest(t, ctx, database, jobID, ip+"/32")
			// Tests that look up the newest scan job must not find this one.
			t.Cleanup(func() {
				_, _ = database.ExecContext(context.Background(), `DELETE FROM scan_jobs WHERE id = $1`, jobID)
			})
			store := func(host *Host) *db.Host {
				t.Helper()
				_, _, err := storeHostResults(ctx, database, jobID, []Host{*host})
				require.NoError(t, err)
				got, err := hostRepo.GetByIP(ctx, ipAddr)
				require.NoError(t, err)
				return got
			}

			stored := store(osScanResult(t, ip, "Windows", "Windows 10", first))
			var wantSource *string
			switch tt.source {
			case "manual":
				_, err := hostRepo.SetManualOS(ctx, stored.ID, &db.ManualOS{Family: "BSD", Name: "FreeBSD"})
				require.NoError(t, err)
				wantSource = str("manual")
			case "confirmed":
				_, err := hostRepo.ConfirmOS(ctx, stored.ID,
					db.SeenOS{Family: "Windows", Name: "Windows 10", Version: "10"})
				require.NoError(t, err)
				wantSource = str("confirmed")
			}

			got := store(osScanResult(t, ip, "Linux", "Linux 6.1", tt.linux))

			assert.Equal(t, str(tt.wantOS), got.OSName)
			assert.Equal(t, wantSource, got.OSSource)
			var details map[string]any
			require.NoError(t, json.Unmarshal(got.OSDetails, &details))
			assert.Equal(t, tt.wantDetection, details["name"])
			wantTime := first
			if tt.wantDetection == "Linux 6.1" {
				wantTime = tt.linux
			}
			require.NotNil(t, got.OSDetectedAt)
			assert.True(t, wantTime.Equal(*got.OSDetectedAt), "want %s, got %s", wantTime, got.OSDetectedAt)
		})
	}
}

// The host can be deleted, or lose its address to another host, after the scan
// read it. The OS belongs to the host the scan read, as its ports do: no host is
// created and the new holder of the address gets nothing.
func TestPersistOSData_HostChangedSinceUpsert(t *testing.T) {
	database := setupTestDB(t)
	if database == nil {
		return
	}
	ctx := context.Background()
	hostRepo := db.NewHostRepository(database)
	const ip = "198.51.100.43"
	ipAddr := db.IPAddr{IP: net.ParseIP(ip)}

	t.Run("deleted", func(t *testing.T) {
		cleanupHost(t, database, ip)
		scan := osScanResult(t, ip, "Linux", "Linux 6.1", time.Now())
		read, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, scan)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `DELETE FROM hosts WHERE id = $1`, read.ID)
		require.NoError(t, err)

		persistOSData(ctx, hostRepo, read, scan)

		var hosts int
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM hosts WHERE ip_address = $1::inet`, ip).Scan(&hosts))
		assert.Zero(t, hosts, "the OS write must not bring the host back")
	})

	t.Run("address taken over", func(t *testing.T) {
		cleanupHost(t, database, ip)
		scan := osScanResult(t, ip, "Linux", "Linux 6.1", time.Now())
		read, err := getOrCreateHostSafely(ctx, database, hostRepo, ipAddr, scan)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, read.ID)
		require.NoError(t, err)
		_, err = database.ExecContext(ctx, `INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up')`, ip)
		require.NoError(t, err)

		persistOSData(ctx, hostRepo, read, scan)

		holder, err := hostRepo.GetByIP(ctx, ipAddr)
		require.NoError(t, err)
		require.NotEqual(t, read.ID, holder.ID)
		assert.Nil(t, holder.OSName)
		scanned, err := hostRepo.GetHost(ctx, read.ID)
		require.NoError(t, err)
		require.NotNil(t, scanned.OSName)
		assert.Equal(t, "Linux 6.1", *scanned.OSName)
	})
}
