//go:build integration

package scanning

import (
	"context"
	"encoding/json"
	"net"
	"strings"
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
	h := makeNmapHost(ip, nil, []nmap.OSMatch{{Name: name, Accuracy: 100, Classes: []nmap.OSClass{
		{Vendor: family, Family: family, Type: "general purpose", OSGeneration: "10"},
	}}})
	h.OS.PortsUsed = parseNmapHost(t, nmapPortsUsed).OS.PortsUsed
	h.StartTime, h.EndTime = nmap.Timestamp(end.Add(-time.Minute)), nmap.Timestamp(end)
	host := convertNmapHost(&h)
	require.NotNil(t, host)
	host.answeredAt = end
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
	ctx := context.Background()
	const ip = "192.0.2.42"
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
		{"manual, in order", first.Add(time.Second), "manual", "FreeBSD", "Linux 6.1"},
		{"manual, out of order", first.Add(-time.Second), "manual", "FreeBSD", "Windows 10"},
		{"confirmed, in order", first.Add(time.Second), "confirmed", "", "Linux 6.1"},
		{"confirmed, out of order", first.Add(-time.Second), "confirmed", "", "Windows 10"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			database := setupTestDB(t)
			hostRepo := db.NewHostRepository(database)
			jobID := uuid.New()
			createScanJobForTest(t, ctx, database, jobID, ip+"/32")
			store := func(host *Host) *db.Host {
				t.Helper()
				host.ownershipSnapshot = scanSnapshot(t, database)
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
				require.Error(t, err, "the raw match is not the displayed OS")
				_, err = hostRepo.ConfirmOS(ctx, stored.ID, db.SeenOS{Family: "Windows"})
				require.NoError(t, err)
				wantSource = str("confirmed")
			}

			got := store(osScanResult(t, ip, "Linux", "Linux 6.1", tt.linux))

			if tt.source == "confirmed" {
				assert.Equal(t, str("Windows"), got.OSFamily)
				assert.Nil(t, got.OSName)
				assert.Nil(t, got.OSVersion)
			} else {
				assert.Equal(t, str(tt.wantOS), got.OSName)
			}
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
		assert.Nil(t, scanned.OSName, "nothing tells which of the two was scanned")
	})
}

func TestInventoryOSAgreement(t *testing.T) {
	for _, tc := range []struct {
		name, alternative, smb, want string
		reliable                     bool
	}{
		{"SMB and weak guess", "", "Windows Server", "Windows", false},
		{"SMB and exact guess", "", "Windows Server", "Windows", true},
		{"tied families", "Windows", "", "", true},
		{"same family", "Debian", "", "Linux", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := setupTestDB(t)
			const ip = "192.0.2.71"
			job := uuid.New()
			ctx := t.Context()
			createScanJobForTest(t, ctx, database, job, ip+"/32")
			h := makeNmapHost(ip, nil, []nmap.OSMatch{{Name: "Ubuntu", Accuracy: 100,
				Classes: []nmap.OSClass{{Family: "Linux"}}}})
			if tc.alternative != "" {
				family := "Linux"
				if tc.alternative == "Windows" {
					family = tc.alternative
				}
				h.OS.Matches = append(h.OS.Matches, nmap.OSMatch{Name: tc.alternative, Accuracy: 100,
					Classes: []nmap.OSClass{{Family: family}}})
			}
			if tc.reliable {
				h.OS.PortsUsed = parseNmapHost(t, nmapPortsUsed).OS.PortsUsed
			}
			host := convertNmapHost(&h)
			host.answeredAt = time.Now().Add(-time.Minute)
			if tc.smb != "" {
				applySSBOSDiscovery(&nmap.Script{Elements: []nmap.Element{{Key: "os", Value: tc.smb}}}, host)
			}
			host.ownershipSnapshot = scanSnapshot(t, database)
			_, _, err := storeHostResults(ctx, database, job, []Host{*host})
			require.NoError(t, err)
			got, _, err := db.NewHostRepository(database).ListHosts(ctx, &db.HostFilters{}, 0, 1)
			require.NoError(t, err)
			require.Len(t, got, 1)
			var family, name *string
			if tc.want != "" {
				family = &tc.want
			}
			if tc.smb != "" {
				name = &tc.smb
			}
			assert.Equal(t, family, got[0].OSFamily)
			assert.Equal(t, name, got[0].OSName)
			assert.Contains(t, string(got[0].OSDetails), "Ubuntu")
		})
	}
}

func TestLongTiedMatchesWithSMB(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const ip = "192.0.2.72"
	job := uuid.New()
	createScanJobForTest(t, ctx, database, job, ip+"/32")
	repo := db.NewHostRepository(database)
	store := func(host *Host) *db.Host {
		t.Helper()
		host.ownershipSnapshot = scanSnapshot(t, database)
		_, _, err := storeHostResults(ctx, database, job, []Host{*host})
		require.NoError(t, err)
		row, err := repo.GetByIP(ctx, db.IPAddr{IP: net.ParseIP(ip)})
		require.NoError(t, err)
		return row
	}
	at := time.Now().Add(-time.Hour)
	store(osScanResult(t, ip, "Linux", "Debian", at))
	names := []string{strings.Repeat("A", 90), strings.Repeat("B", 90), strings.Repeat("é", 90)}
	h := makeNmapHost(ip, nil, nil)
	for _, name := range names {
		h.OS.Matches = append(h.OS.Matches, nmap.OSMatch{
			Name: name, Accuracy: 100, Classes: []nmap.OSClass{{Family: "Linux"}},
		})
	}
	host := convertNmapHost(&h)
	host.answeredAt = at.Add(time.Minute)
	applySSBOSDiscovery(&nmap.Script{Elements: []nmap.Element{{Key: "os", Value: "Windows Server"}}}, host)
	row := store(host)
	full := strings.Join(names, " or ")
	assert.Equal(t, new(string([]rune(full)[:255])), row.OSName)
	var raw string
	var alternatives []byte
	require.NoError(t, database.QueryRowContext(ctx, `SELECT evidence->0->>'name', evidence->0->'match_names'
		FROM identity_observations WHERE source='host-os' AND host_id=$1
		ORDER BY observed_at DESC LIMIT 1`, row.ID).Scan(&raw, &alternatives))
	assert.Equal(t, full, raw)
	var saved []string
	require.NoError(t, json.Unmarshal(alternatives, &saved))
	assert.Equal(t, names, saved)
	got, err := repo.GetHost(ctx, row.ID)
	require.NoError(t, err)
	assert.Equal(t, new("Windows Server"), got.OSName)
}

func TestEmptyOSAttempt(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const ip = "192.0.2.74"
	smart := db.NewSmartScanRepository(database)
	job := uuid.New()
	createScanJobForTest(t, ctx, database, job, ip+"/32")
	run := func(detect bool) db.ScanKnowledge {
		results := &ScanResult{StartTime: time.Now().Add(-time.Minute),
			ownershipSnapshot: scanSnapshot(t, database), Hosts: []Host{{
				Address: ip, Status: "up",
			}}}
		_, err := storeResults(ctx, database, &ScanConfig{OSDetection: detect}, results, &job)
		require.NoError(t, err)
		row, err := db.NewHostRepository(database).GetByIP(ctx, db.IPAddr{IP: net.ParseIP(ip)})
		require.NoError(t, err)
		facts, err := smart.Knowledge(ctx, []uuid.UUID{row.ID})
		require.NoError(t, err)
		return facts[row.ID]
	}
	assert.True(t, run(false).OSDue)
	got := run(true)
	assert.False(t, got.OSDue)
	assert.False(t, got.HasOS())
	assert.False(t, run(false).OSDue)
}

func TestSMBOnlySurvivesSameNamedFingerprint(t *testing.T) {
	database := setupTestDB(t)
	const ip = "192.0.2.72"
	ctx := t.Context()
	const name = "Windows Server"
	h := makeNmapHost(ip, nil, nil)
	first := convertNmapHost(&h)
	applySSBOSDiscovery(&nmap.Script{Elements: []nmap.Element{{Key: "os", Value: name}}}, first)
	first.answeredAt = time.Now().Add(-time.Hour)
	next := osScanResult(t, ip, "Windows", name, time.Now().Add(-time.Minute))
	next.OSPortEvidence = new(false)
	job := uuid.New()
	createScanJobForTest(t, ctx, database, job, ip+"/32")
	for _, host := range []*Host{first, next} {
		host.ownershipSnapshot = scanSnapshot(t, database)
		_, _, err := storeHostResults(ctx, database, job, []Host{*host})
		require.NoError(t, err)
	}
	var sources []string
	require.NoError(t, database.SelectContext(ctx, &sources, `SELECT source FROM identity_observations
		WHERE address=$1 AND source IN ('smb','host-os') ORDER BY observed_at`, ip))
	assert.Equal(t, []string{"smb", "host-os"}, sources)
	page, _, err := db.NewHostRepository(database).ListHosts(ctx, &db.HostFilters{}, 0, 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, new(name), page[0].OSName)
	assert.Equal(t, new("Windows"), page[0].OSFamily)
}

func TestClassFamilyWithoutCatalogRelease(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const ip = "192.0.2.73"
	job := uuid.New()
	createScanJobForTest(t, ctx, database, job, ip+"/32")
	repo := db.NewHostRepository(database)
	for i, tc := range []struct{ vendor, family, class, name, want string }{
		{"Apple", "macOS", "general purpose", "Apple macOS 14.5 (Sonoma) (Darwin 23.5.0)", "macOS"},
		{"Apple", "macOS", "general purpose", "Apple macOS 26.1 (Tahoe) (Darwin 25.1.0)", "macOS"},
		{"Apple", "iOS", "phone", "Apple iOS 14.0 - 15.6 or tvOS 14.3 - 16.1 (Darwin 20.0.0 - 22.1.0)", ""},
		{"Apple", "tvOS", "media device", "Apple tvOS 13 or tvOS 14", ""},
		{"Apple", "watchOS", "specialized", "Apple watchOS 6 or watchOS 7", ""},
		{"Google", "Android", "phone", "Android 12 - 14 (Linux 5.10 - 6.1)", ""},
		{"Linux", "Linux", "general purpose", "Android 10 - 11 (Linux 4.9 - 4.14)", ""},
		{"Example", "OpenVMS", "general purpose", "Example OpenVMS 8.4 (update 2)", ""},
		{"IBM", "z/OS", "general purpose", "IBM z/OS 2.4", ""},
		{"IBM", "i", "general purpose", "IBM i 7.4", ""},
		{"Example", "Android", "printer", "Android 13", ""},
		{"Google", "Android", "camera", "Android 11", ""},
		{"Example", "Android", "media device", "Example camera (Android 8)", ""},
		{"Example", "iOS", "specialized", "Example printer", ""},
		{"Example", "Linux", "specialized", "Example camera (Linux 5.4)", "Linux"},
		{"Example", "lwIP", "general purpose", "lwIP 2.1", ""},
	} {
		h := makeNmapHost(ip, nil, []nmap.OSMatch{{Name: tc.name, Accuracy: 100,
			Classes: []nmap.OSClass{{Vendor: tc.vendor, Type: tc.class, Family: tc.family}}}})
		h.OS.PortsUsed = parseNmapHost(t, nmapPortsUsed).OS.PortsUsed
		host := convertNmapHost(&h)
		host.answeredAt = time.Now().Add(-time.Hour + time.Duration(i)*time.Minute)
		host.ownershipSnapshot = scanSnapshot(t, database)
		_, _, err := storeHostResults(ctx, database, job, []Host{*host})
		require.NoError(t, err)
		rows, _, err := repo.ListHosts(ctx, &db.HostFilters{}, 0, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		var family *string
		if tc.want != "" {
			family = &tc.want
		}
		assert.Equal(t, family, rows[0].OSFamily, tc.name)
		if tc.class == "printer" || tc.want == "" {
			assert.Nil(t, rows[0].OSName, tc.name)
		}
	}
}
