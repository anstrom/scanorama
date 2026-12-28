//go:build integration

package db

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

// scanReportsOS records an OS detection result the way the scanner does:
// UpsertForScan, then the detected fields and os_details through
// UpdateDetectedOS.
func scanReportsOS(t *testing.T, repo *HostRepository, ip IPAddr, family, name string) {
	t.Helper()
	ctx := context.Background()
	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	acc := 100
	details, err := json.Marshal(map[string]any{
		"name": name, "os_family": family, "family": "Xbox 360", "device_class": "game console",
		"open_and_closed_tcp": true, "accuracy": acc,
	})
	require.NoError(t, err)
	snapshot, err := repo.ScanSnapshot(ctx)
	require.NoError(t, err)
	now := time.Now()
	stored, err := repo.UpdateDetectedOS(ctx, ip.String(), EvidenceRead{Snapshot: snapshot, ObservedAt: now}, &Host{
		ID: h.ID, OSFamily: &family, OSName: &name, OSConfidence: &acc, OSDetails: details, OSDetectedAt: &now})
	require.NoError(t, err)
	require.True(t, stored)
}

// #1941: storing a detected OS writes the OS columns and nothing else.
func TestUpdateDetectedOS_WritesOnlyOSColumns(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()
	const ip = "203.0.113.64"
	id := addProductTestHost(t, db, ip)
	_, err := db.ExecContext(ctx, `
		UPDATE hosts SET status = 'down', discovery_method = 'ping', response_time_ms = 1,
			hostname = 'typed.example.com', hostname_source = 'manual', vendor = 'Example Vendor',
			last_seen = NOW() - INTERVAL '1 hour', discovery_count = 3
		WHERE id = $1`, id)
	require.NoError(t, err)
	// row returns the host's OS columns and all its other ones.
	row := func() (osColumns, others map[string]any) {
		t.Helper()
		var raw []byte
		require.NoError(t, db.QueryRowContext(ctx, `SELECT to_jsonb(h) FROM hosts h WHERE id = $1`, id).Scan(&raw))
		require.NoError(t, json.Unmarshal(raw, &others))
		osColumns = map[string]any{}
		for _, column := range []string{"os_family", "os_name", "os_version", "os_confidence", "os_method",
			"os_details", "os_detected_at"} {
			osColumns[column] = others[column]
			delete(others, column)
		}
		return osColumns, others
	}
	_, before := row()

	family, name, version, confidence, method := "Linux", "Linux 6.1", "6.X", 95, "nmap"
	detectedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	stored, err := repo.UpdateDetectedOS(ctx, ip, EvidenceRead{}, &Host{
		ID: id, OSFamily: &family, OSName: &name, OSVersion: &version, OSConfidence: &confidence,
		OSMethod: &method, OSDetails: JSONB(`{"name":"Linux 6.1"}`), OSDetectedAt: &detectedAt,
	})
	require.NoError(t, err)
	assert.True(t, stored)

	osColumns, after := row()
	assert.Equal(t, before, after)
	assert.Equal(t, map[string]any{
		"os_family": family, "os_name": name, "os_version": version, "os_confidence": float64(confidence),
		"os_method": method, "os_details": map[string]any{"name": name}, "os_detected_at": "2026-01-02T03:04:05+00:00",
	}, osColumns)

	// A detection without a version, confidence, method or details clears the
	// version with the OS it belonged to and keeps the rest.
	empty, later := "", detectedAt.Add(time.Second)
	stored, err = repo.UpdateDetectedOS(ctx, ip, EvidenceRead{}, &Host{
		ID: id, OSFamily: &family, OSName: &empty, OSDetectedAt: &later,
	})
	require.NoError(t, err)
	assert.True(t, stored)
	osColumns, _ = row()
	assert.Equal(t, map[string]any{
		"os_family": family, "os_name": nil, "os_version": nil, "os_confidence": float64(confidence),
		"os_method": method, "os_details": map[string]any{"name": name}, "os_detected_at": "2026-01-02T03:04:06+00:00",
	}, osColumns)

	stored, err = repo.UpdateDetectedOS(ctx, ip, EvidenceRead{},
		&Host{ID: id, OSName: &name, OSDetectedAt: &detectedAt})
	require.NoError(t, err)
	assert.False(t, stored, "an older detection")
	unchanged, _ := row()
	assert.Equal(t, osColumns, unchanged)

	stored, err = repo.UpdateDetectedOS(ctx, ip, EvidenceRead{},
		&Host{ID: uuid.New(), OSName: &name, OSDetectedAt: &later})
	require.NoError(t, err)
	assert.False(t, stored, "a host that no longer exists")
}

// An empty OS field is stored as NULL, also when no host has the address.
func TestCreateOrUpdate_StoresEmptyOSFieldsAsNull(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()
	const ipStr = "203.0.113.62"
	remove := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	}
	remove()
	t.Cleanup(remove)

	str := func(s string) *string { return &s }
	// write saves one value in all three fields; want is what they then hold.
	write := func(value, want *string) {
		t.Helper()
		ip := IPAddr{IP: net.ParseIP(ipStr)}
		require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
			IPAddress: ip, Status: HostStatusUp, OSFamily: value, OSName: value, OSVersion: value,
		}))
		got, err := repo.GetByIP(ctx, ip)
		require.NoError(t, err)
		assert.Equal(t, want, got.OSFamily, "os_family")
		assert.Equal(t, want, got.OSName, "os_name")
		assert.Equal(t, want, got.OSVersion, "os_version")
	}
	set := func(assignments string) {
		t.Helper()
		_, err := db.ExecContext(ctx, `UPDATE hosts SET `+assignments+` WHERE ip_address = $1::inet`, ipStr)
		require.NoError(t, err)
	}

	write(str(""), nil) // inserts the host
	write(str("Linux"), str("Linux"))
	write(nil, str("Linux"))
	write(str("BSD"), str("BSD"))
	write(str(""), nil)
	set(`os_family = '', os_name = '', os_version = ''`)
	write(nil, nil)

	for _, source := range []string{"manual", "confirmed"} {
		set(`os_family = 'BSD', os_name = 'BSD', os_version = 'BSD', os_source = '` + source + `'`)
		write(str(""), str("BSD"))
		write(str("Linux"), str("BSD"))
	}
}

// An update without a detection time keeps the stored one (#1908).
func TestCreateOrUpdate_KeepsOSDetectedAt(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()
	id := addProductTestHost(t, db, "203.0.113.63")

	first := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	later := first.Add(time.Hour)
	for _, tt := range []struct {
		name        string
		write, want *time.Time
	}{
		{"none stored", nil, nil},
		{"first detection", &first, &first},
		{"no detection", nil, &first},
		{"later detection", &later, &later},
	} {
		require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
			IPAddress: IPAddr{IP: net.ParseIP("203.0.113.63")}, Status: HostStatusUp, OSDetectedAt: tt.write,
		}))
		got, err := repo.GetHost(ctx, id)
		require.NoError(t, err)
		if tt.want == nil {
			assert.Nil(t, got.OSDetectedAt, tt.name)
			continue
		}
		require.NotNil(t, got.OSDetectedAt, tt.name)
		assert.True(t, tt.want.Equal(*got.OSDetectedAt), "%s: got %s", tt.name, got.OSDetectedAt)
	}
}

// A clock that was ahead must not block later detections: a stored time in the
// future gives way to any detection, and none is stored.
func TestUpdateDetectedOS_FutureTime(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()
	// The database decides what is in the future, so its clock is the one to go by.
	clock := func() (now time.Time) {
		t.Helper()
		require.NoError(t, db.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now))
		return now
	}
	past := clock().Add(-time.Hour)
	future := clock().Add(time.Hour)

	for _, tt := range []struct {
		name             string
		stored, detected time.Time
		source           *string
		wantOS           string
	}{
		{"stored time ahead", future, past, nil, "Linux"},
		{"stored time ahead, manual OS", future, past, new("manual"), "BSD"},
		{"detection ahead", past, future, nil, "Linux"},
		{"both ahead", future.Add(time.Hour), future, nil, "Linux"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			id := addProductTestHost(t, db, "203.0.113.65")
			_, err := db.ExecContext(ctx,
				`UPDATE hosts SET os_name = 'BSD', os_detected_at = $2, os_source = $3 WHERE id = $1`,
				id, tt.stored, tt.source)
			require.NoError(t, err)

			name := "Linux"
			before := clock()
			stored, err := repo.UpdateDetectedOS(ctx, "203.0.113.65", EvidenceRead{},
				&Host{ID: id, OSName: &name, OSDetectedAt: &tt.detected})
			after := clock()
			require.NoError(t, err)
			assert.True(t, stored)

			var gotName string
			var gotTime time.Time
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT os_name, os_detected_at FROM hosts WHERE id = $1`, id).Scan(&gotName, &gotTime))
			assert.Equal(t, tt.wantOS, gotName)
			if tt.detected.Equal(past) {
				assert.True(t, past.Equal(gotTime), "want %s, got %s", past, gotTime)
			} else {
				assert.WithinRange(t, gotTime, before, after, "a time in the future is stored as now")
			}
		})
	}
}

// TestHostRepository_ManualOS_SurvivesScans covers #1414: a manual OS
// survives a scan reporting a different OS, the scan's match still lands in
// os_details, the manual OS drives the device type, and "automatic"
// restores the detected values.
func TestHostRepository_ManualOS_SurvivesScans(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.57"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	scanReportsOS(t, repo, ip, "Embedded", "Microsoft Xbox 360 Dashboard")
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)

	got, err := repo.SetManualOS(ctx, stored.ID,
		&ManualOS{Family: "iOS", Name: "Apple tvOS", Version: "17", Reason: "AirPlay on 7000/tcp"})
	require.NoError(t, err)
	assert.Equal(t, "iOS", *got.OSFamily)
	assert.Equal(t, "Apple tvOS", *got.OSName)
	assert.Equal(t, "17", *got.OSVersion)
	require.NotNil(t, got.OSSource)
	assert.Equal(t, "manual", *got.OSSource)
	require.NotNil(t, got.DeviceType)
	assert.Equal(t, "tv_media", *got.DeviceType, "a manual tvOS is enough to classify the host")

	// A later scan reports the old guess again (with a different name).
	scanReportsOS(t, repo, ip, "Embedded", "Microsoft Xbox One")
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "iOS", *got.OSFamily, "the scan must not overwrite a manual OS")
	assert.Equal(t, "Apple tvOS", *got.OSName)
	assert.Equal(t, "17", *got.OSVersion)
	var details map[string]any
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.Equal(t, "Microsoft Xbox One", details["name"], "the scan's raw match is still recorded")
	assert.Equal(t, "AirPlay on 7000/tcp", details["manual_reason"], "the scan must keep the reason")

	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "tv_media", *got.DeviceType, "the classifier keeps trusting the manual OS")

	// Automatic restores the last detected values straight away.
	got, err = repo.SetManualOS(ctx, stored.ID, nil)
	require.NoError(t, err)
	assert.Nil(t, got.OSSource)
	assert.Equal(t, "Embedded", *got.OSFamily)
	assert.Equal(t, "Microsoft Xbox One", *got.OSName)
	assert.Nil(t, got.OSVersion)
	details = nil
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.NotContains(t, details, "manual_reason", "automatic drops the reason")

	// And the next scan updates them again.
	scanReportsOS(t, repo, ip, "Linux", "Linux 5.4")
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "Linux", *got.OSFamily)
	assert.Equal(t, "Linux 5.4", *got.OSName)

	// PUT /hosts/{id} with an OS also makes it manual.
	family := "Windows"
	got, err = repo.UpdateHost(ctx, stored.ID, UpdateHostInput{OSFamily: &family})
	require.NoError(t, err)
	require.NotNil(t, got.OSSource)
	assert.Equal(t, "manual", *got.OSSource)
}

// TestHostRepository_ManualOS_LegacyHostRestores covers a host scanned
// before scans stored the match name in os_details: setting a manual OS
// saves the detected one there first, so "automatic" brings it back.
func TestHostRepository_ManualOS_LegacyHostRestores(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.58"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	// The shape older scans stored: detected columns, class-only details.
	_, err = db.ExecContext(ctx, `
		UPDATE hosts SET os_family = 'Linux', os_name = 'Linux 4.15', os_version = '4.X',
		       os_details = '{"family":"Linux","device_class":"general purpose"}'
		WHERE id = $1`, h.ID)
	require.NoError(t, err)

	_, err = repo.SetManualOS(ctx, h.ID, &ManualOS{Family: "Embedded", Name: "Shelly"})
	require.NoError(t, err)
	// Setting it again must not overwrite the saved detection with the manual values.
	_, err = repo.SetManualOS(ctx, h.ID, &ManualOS{Family: "Embedded", Name: "Shelly Plus"})
	require.NoError(t, err)

	got, err := repo.SetManualOS(ctx, h.ID, nil)
	require.NoError(t, err)
	assert.Nil(t, got.OSSource)
	require.NotNil(t, got.OSFamily)
	assert.Equal(t, "Linux", *got.OSFamily)
	require.NotNil(t, got.OSName)
	assert.Equal(t, "Linux 4.15", *got.OSName)
	require.NotNil(t, got.OSVersion)
	assert.Equal(t, "4.X", *got.OSVersion)
	var details map[string]any
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.Equal(t, "general purpose", details["device_class"], "the stored class is kept")
}

// TestHostRepository_ManualOS_ClearsConfidence: nmap's confidence describes
// the guess a manual OS replaces, so os_confidence is NULL while the OS is
// manual, scans do not bring it back, and "automatic" restores it from
// os_details.accuracy.
func TestHostRepository_ManualOS_ClearsConfidence(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.58"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	scan := func(accuracy int) {
		h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
		require.NoError(t, err)
		family, name := "BSD", "FreeBSD 14.1"
		details, err := json.Marshal(map[string]any{"name": name, "os_family": family, "accuracy": accuracy})
		require.NoError(t, err)
		now := time.Now()
		stored, err := repo.UpdateDetectedOS(ctx, ip.String(), EvidenceRead{}, &Host{ID: h.ID,
			OSFamily: &family, OSName: &name, OSConfidence: &accuracy, OSDetails: details, OSDetectedAt: &now})
		require.NoError(t, err)
		require.True(t, stored)
	}
	scan(88)
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)
	require.NotNil(t, stored.OSConfidence)

	got, err := repo.SetManualOS(ctx, stored.ID, &ManualOS{Family: "BSD", Name: "pfSense"})
	require.NoError(t, err)
	assert.Nil(t, got.OSConfidence, "a manual OS has no detection confidence")

	scan(91)
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Nil(t, got.OSConfidence, "a scan must not bring the confidence back under a manual OS")

	got, err = repo.SetManualOS(ctx, stored.ID, nil)
	require.NoError(t, err)
	require.NotNil(t, got.OSConfidence)
	assert.Equal(t, 91, *got.OSConfidence, "automatic restores the last detected confidence")
}

// TestHostRepository_UpdateHost_ManualOSKeepsConfidenceInDetails: saving an OS
// through UpdateHost clears os_confidence but keeps nmap's value in
// os_details.accuracy.
func TestHostRepository_UpdateHost_ManualOSKeepsConfidenceInDetails(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.59"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	family, acc := "Linux", 77
	h.OSFamily, h.OSConfidence = &family, &acc
	require.NoError(t, repo.CreateOrUpdate(ctx, h))

	newFamily := "BSD"
	got, err := repo.UpdateHost(ctx, h.ID, UpdateHostInput{OSFamily: &newFamily})
	require.NoError(t, err)
	assert.Nil(t, got.OSConfidence)
	var details map[string]any
	require.NoError(t, json.Unmarshal(got.OSDetails, &details))
	assert.EqualValues(t, 77, details["accuracy"])
}

// TestHostRepository_ConfirmOS covers #1733: a confirmed OS is not a manual
// one, but scans keep it all the same; editing it makes it manual, and
// "automatic" hands it back to detection.
func TestHostRepository_ConfirmOS(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.60"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	linux := SeenOS{Family: "Linux", Name: "Linux 5.4"}
	_, err := repo.ConfirmOS(ctx, uuid.New(), linux)
	assert.True(t, errors.IsNotFound(err), "unknown host: %v", err)

	h, err := repo.UpsertForScan(ctx, ip, HostStatusUp, "", "", time.Time{})
	require.NoError(t, err)
	_, err = repo.ConfirmOS(ctx, h.ID, linux)
	assert.True(t, errors.IsConflict(err), "no detected OS yet: %v", err)
	assert.ErrorContains(t, err, "no detected OS")

	// The user saw Linux 4.x, and a scan has replaced it since.
	scanReportsOS(t, repo, ip, "Linux", "Linux 5.4")
	for _, stale := range []SeenOS{
		{Family: "Linux", Name: "Linux 4.x"},
		{Family: "BSD", Name: "Linux 5.4"},
		{Family: "Linux", Name: "Linux 5.4", Version: "5.X"},
		{Family: "Linux"},
	} {
		_, err = repo.ConfirmOS(ctx, h.ID, stale)
		assert.True(t, errors.IsConflict(err), "%+v is not the stored OS: %v", stale, err)
		assert.ErrorContains(t, err, "has changed")
	}
	got, err := repo.GetHost(ctx, h.ID)
	require.NoError(t, err)
	assert.Nil(t, got.OSSource, "a stale confirmation changes nothing")

	got, err = repo.ConfirmOS(ctx, h.ID, linux)
	require.NoError(t, err)
	require.NotNil(t, got.OSSource)
	assert.Equal(t, "confirmed", *got.OSSource)
	assert.Equal(t, "Linux 5.4", *got.OSName)
	assert.Nil(t, got.OSConfidence)

	// Confirming twice changes nothing.
	got, err = repo.ConfirmOS(ctx, h.ID, linux)
	require.NoError(t, err)
	assert.Equal(t, "confirmed", *got.OSSource)

	scanReportsOS(t, repo, ip, "Embedded", "Microsoft Xbox One")
	got, err = repo.GetHost(ctx, h.ID)
	require.NoError(t, err)
	assert.Equal(t, "confirmed", *got.OSSource)
	assert.Equal(t, "Linux 5.4", *got.OSName, "a scan must not overwrite a confirmed OS")
	assert.Nil(t, got.OSConfidence)

	got, err = repo.SetManualOS(ctx, h.ID, &ManualOS{Family: "Linux", Name: "Debian"})
	require.NoError(t, err)
	assert.Equal(t, "manual", *got.OSSource, "editing a confirmed OS makes it manual")
	_, err = repo.ConfirmOS(ctx, h.ID, SeenOS{Family: "Linux", Name: "Debian"})
	assert.True(t, errors.IsConflict(err), "a manual OS is not a detected one: %v", err)

	_, err = repo.SetManualOS(ctx, h.ID, nil)
	require.NoError(t, err)
	_, err = repo.ConfirmOS(ctx, h.ID, SeenOS{Family: "Embedded", Name: "Microsoft Xbox One"})
	require.NoError(t, err)
	got, err = repo.SetManualOS(ctx, h.ID, nil)
	require.NoError(t, err)
	assert.Nil(t, got.OSSource)
	assert.Equal(t, "Microsoft Xbox One", *got.OSName, "automatic restores the last detected OS")
	require.NotNil(t, got.OSConfidence)
	assert.Equal(t, 100, *got.OSConfidence)
}

// TestConfirmedOSMigration pins migration 077: an OS confirmed before it, which
// was stored as manual with a fixed reason, becomes confirmed; other manual ones
// stay. The test re-runs the migration in a transaction it rolls back.
func TestConfirmedOSMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	migration, err := migrationFiles.ReadFile("077_confirmed_os.sql")
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	insert := func(ip, details string) (id string) {
		require.NoError(t, tx.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, os_family, os_source, os_details)
			VALUES ($1, 'Linux', 'manual', $2) RETURNING id`, ip, details).Scan(&id))
		return id
	}
	confirmed := insert("198.18.77.1", `{"name":"Linux 5.4","manual_reason":"Confirmed by user"}`)
	explained := insert("198.18.77.2", `{"manual_reason":"SSH banner"}`)
	unexplained := insert("198.18.77.3", `{}`)

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	for id, want := range map[string][2]string{
		confirmed:   {"confirmed", `{"name": "Linux 5.4"}`},
		explained:   {"manual", `{"manual_reason": "SSH banner"}`},
		unexplained: {"manual", `{}`},
	} {
		var source, details string
		require.NoError(t, tx.QueryRowContext(ctx,
			`SELECT os_source, os_details::text FROM hosts WHERE id = $1`, id).Scan(&source, &details))
		assert.Equal(t, want[0], source)
		assert.JSONEq(t, want[1], details)
	}
}
