//go:build integration

// Package db — integration tests for host device type storage.
// These tests require a running Postgres instance and will be skipped
// automatically in short mode or when no database is reachable.

package db

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/errors"
)

// TestHostRepository_DeviceType_RoundTrip covers inference, the manual
// override, the classifier skipping manual hosts, clearing the override, and
// the list filter.
func TestHostRepository_DeviceType_RoundTrip(t *testing.T) {
	db := connectTestDB(t)

	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.41"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	vendor := "Synology Incorporated"
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
		ID: uuid.New(), IPAddress: ip, Status: HostStatusUp, Vendor: &vendor,
	}))
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)

	// Inference.
	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	got, err := repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	require.NotNil(t, got.DeviceType)
	assert.Equal(t, "nas", *got.DeviceType)
	assert.Equal(t, "inferred", *got.DeviceTypeSource)
	require.NotNil(t, got.DeviceTypeConfidence)
	assert.GreaterOrEqual(t, *got.DeviceTypeConfidence, devicetype.Threshold)
	var evidence []map[string]any
	require.NoError(t, json.Unmarshal(got.DeviceTypeEvidence, &evidence))
	require.Len(t, evidence, 1)
	assert.Equal(t, "vendor", evidence[0]["source"])
	assert.Equal(t, vendor, evidence[0]["detail"])

	// Manual override, and inference leaves it alone.
	camera := devicetype.Camera
	got, err = repo.SetManualDeviceType(ctx, stored.ID, &camera, "")
	require.NoError(t, err)
	assert.Equal(t, "camera", *got.DeviceType)
	assert.Equal(t, "manual", *got.DeviceTypeSource)
	assert.Nil(t, got.DeviceTypeConfidence)
	assert.Nil(t, got.DeviceTypeEvidence, "a manual type has no evidence")

	got, err = repo.SetManualDeviceType(ctx, stored.ID, &camera, "RTSP on 554/tcp")
	require.NoError(t, err)
	evidence = nil
	require.NoError(t, json.Unmarshal(got.DeviceTypeEvidence, &evidence))
	require.Len(t, evidence, 1, "a manual type keeps only its reason")
	assert.Equal(t, "manual_reason", evidence[0]["source"])
	assert.Equal(t, "RTSP on 554/tcp", evidence[0]["detail"])

	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	got, err = repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "camera", *got.DeviceType, "inference must not overwrite a manual type")

	// List filter sees the manual type.
	listed, _, err := repo.ListHosts(ctx, &HostFilters{DeviceType: "camera", Search: ipStr}, 0, 10)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "camera", *listed[0].DeviceType)

	// Clearing hands the host back to the classifier.
	got, err = repo.SetManualDeviceType(ctx, stored.ID, nil, "")
	require.NoError(t, err)
	assert.Equal(t, "nas", *got.DeviceType)
	assert.Equal(t, "inferred", *got.DeviceTypeSource)

	// The CHECK constraint rejects types outside the fixed set.
	_, err = db.ExecContext(ctx, `UPDATE hosts SET device_type = 'toaster' WHERE id = $1`, stored.ID)
	assert.Error(t, err)
}

// TestHostRepository_LoadDeviceTypeSignals_PortServices pins the port
// service the classifier sees (#1416): the latest scan's service name, else
// the banner enrichment's service, else empty.
func TestHostRepository_LoadDeviceTypeSignals_PortServices(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.42"
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})
	var hostID uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up') RETURNING id`, ipStr,
	).Scan(&hostID))

	newScan := func(name string) uuid.UUID {
		scans := NewScanRepository(db)
		scan, err := scans.CreateScan(ctx, CreateScanInput{
			Name: name, Targets: []string{ipStr}, ScanType: "connect", Ports: "22",
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = scans.DeleteScan(context.Background(), scan.ID) })
		return scan.ID
	}
	older, latest := newScan("test-device-type-services-older"), newScan("test-device-type-services-latest")

	_, err := db.ExecContext(ctx, `
		INSERT INTO port_scans (job_id, host_id, port, protocol, state, service_name, scanned_at) VALUES
			($1, $3, 37777, 'tcp', 'open', 'dvr',     NOW() - INTERVAL '1 hour'),
			($2, $3, 22,    'tcp', 'open', 'ssh',     NOW()),
			($2, $3, 37777, 'tcp', 'open', '',        NOW()),
			($2, $3, 40001, 'tcp', 'open', 'unknown', NOW()),
			($2, $3, 40002, 'tcp', 'open', 'unknown', NOW()),
			($2, $3, 40003, 'tcp', 'open', NULL,      NOW()),
			($2, $3, 40004, 'tcp', 'open', NULL,      NOW()),
			($2, $3, 41000, 'tcp', 'open', 'unknown', NOW())`,
		older, latest, hostID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		UPDATE port_scans s
		SET origin = ROW(h.ip_address, h.mac_address, s.scanned_at, address_period(h.ip_address))::evidence_origin
		FROM hosts h WHERE h.id = s.host_id AND h.id = $1`, hostID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO port_banners (host_id, port, protocol, service, service_guessed, origin)
		SELECT $1, port, 'tcp', service, guessed,
		       ROW($2::inet, NULL, NOW(), address_period($2::inet))::evidence_origin
		FROM (VALUES (40001, 'http', false), (40002, 'dahua', true), (40003, 'rtsp', false), (40004, '', false))
			AS seen(port, service, guessed)`, hostID, ipStr)
	require.NoError(t, err)

	sig, _, err := repo.LoadDeviceTypeSignals(ctx, hostID)
	require.NoError(t, err)
	services := map[int]string{}
	for _, p := range sig.OpenPorts {
		services[p.Number] = p.Service
	}
	assert.Equal(t, map[int]string{
		22:    "ssh",  // from the scan
		37777: "",     // the latest scan identified nothing
		40001: "http", // scan said unknown; banner enrichment identified it
		40002: "",     // scan said unknown; the banner's service is a catalog guess
		40003: "rtsp", // no scan service; banner enrichment identified it
		40004: "",     // neither says anything
		41000: "",     // nmap's "unknown" is not a service
	}, services)
}

func TestHostRepository_LoadDeviceTypeSignals_HTTPTitles(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.43"
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})
	var hostID uuid.UUID
	require.NoError(t, db.QueryRowContext(ctx,
		`INSERT INTO hosts (ip_address, status) VALUES ($1::inet, 'up') RETURNING id`, ipStr,
	).Scan(&hostID))
	_, err := db.ExecContext(ctx, `
		INSERT INTO port_banners (host_id, port, protocol, raw_banner, http_title, origin)
		SELECT $1, port, 'tcp', banner, title, origin
		FROM (VALUES
			(80, 'HTTP 200 http - Devialet Configuration', '  Devialet Configuration '),
			(443, NULL, 'Devialet Configuration'),
			(8080, NULL, '   '),
			(8443, NULL, NULL),
			(9000, NULL, repeat('x', 300))) AS seen(port, banner, title),
			(SELECT
			       ROW($2::inet, NULL, NOW(), address_period($2::inet))::evidence_origin AS origin) o`, hostID, ipStr)
	require.NoError(t, err)

	sig, _, err := repo.LoadDeviceTypeSignals(ctx, hostID)
	require.NoError(t, err)
	assert.Equal(t, []string{"Devialet Configuration", strings.Repeat("x", maxTitleChars)}, sig.HTTPTitles,
		"titles are trimmed, de-duplicated and capped; blank and NULL titles are dropped")
	assert.Equal(t, devicetype.TVMedia, devicetype.Classify(sig).Type)
}

// TestHostRepository_ConfirmDeviceType covers #1733: a confirmed type keeps the
// classifier's evidence, is not reclassified, and can be handed back.
func TestHostRepository_ConfirmDeviceType(t *testing.T) {
	db := connectTestDB(t)
	repo := NewHostRepository(db)
	ctx := context.Background()

	const ipStr = "203.0.113.61"
	ip := IPAddr{IP: net.ParseIP(ipStr)}
	_, _ = db.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE ip_address = $1::inet`, ipStr)
	})

	_, err := repo.ConfirmDeviceType(ctx, uuid.New(), devicetype.NAS)
	assert.True(t, errors.IsNotFound(err), "unknown host: %v", err)

	vendor := "Synology Incorporated"
	require.NoError(t, repo.CreateOrUpdate(ctx, &Host{
		ID: uuid.New(), IPAddress: ip, Status: HostStatusUp, Vendor: &vendor,
	}))
	stored, err := repo.GetByIP(ctx, ip)
	require.NoError(t, err)
	_, err = repo.ConfirmDeviceType(ctx, stored.ID, devicetype.NAS)
	assert.True(t, errors.IsConflict(err), "not classified yet: %v", err)
	assert.ErrorContains(t, err, "no inferred device type")

	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	// The user saw another type, and a refresh has replaced it since.
	_, err = repo.ConfirmDeviceType(ctx, stored.ID, devicetype.Server)
	assert.True(t, errors.IsConflict(err), "nas is stored, not server: %v", err)
	assert.ErrorContains(t, err, "has changed")
	got, err := repo.GetHost(ctx, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, "inferred", *got.DeviceTypeSource, "a stale confirmation changes nothing")

	got, err = repo.ConfirmDeviceType(ctx, stored.ID, devicetype.NAS)
	require.NoError(t, err)
	assert.Equal(t, "nas", *got.DeviceType)
	assert.Equal(t, "confirmed", *got.DeviceTypeSource)
	assert.Nil(t, got.DeviceTypeConfidence)
	assert.Contains(t, string(got.DeviceTypeEvidence), vendor, "the evidence is kept")

	_, err = db.ExecContext(ctx, `UPDATE hosts SET vendor = 'Hikvision' WHERE id = $1`, stored.ID)
	require.NoError(t, err)
	require.NoError(t, repo.RefreshDeviceType(ctx, stored.ID))
	assert.True(t, errors.IsConflict(repo.ReclassifyDeviceType(ctx, stored.ID)))
	reclassifiable, err := repo.ListReclassifiableHostIDs(ctx, &HostFilters{Search: ipStr})
	require.NoError(t, err)
	assert.Empty(t, reclassifiable)
	listed, _, err := repo.ListHosts(ctx, &HostFilters{DeviceTypeSource: "confirmed", Search: ipStr}, 0, 10)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "nas", *listed[0].DeviceType, "inference must not overwrite a confirmed type")

	// Clearing the confirmation re-runs the classifier on the current signals.
	got, err = repo.SetManualDeviceType(ctx, stored.ID, nil, "")
	require.NoError(t, err)
	assert.Equal(t, "camera", *got.DeviceType)
	assert.Equal(t, "inferred", *got.DeviceTypeSource)
	assert.NotNil(t, got.DeviceTypeConfidence)
	assert.Contains(t, string(got.DeviceTypeEvidence), "Hikvision")

	camera := devicetype.Camera
	_, err = repo.SetManualDeviceType(ctx, stored.ID, &camera, "")
	require.NoError(t, err)
	_, err = repo.ConfirmDeviceType(ctx, stored.ID, camera)
	assert.True(t, errors.IsConflict(err), "a manual type is not an inferred one: %v", err)
}

// TestConfirmedDeviceTypeMigration pins migration 078: a type confirmed before
// it, stored as manual with a fixed reason, becomes confirmed; other manual ones
// stay. The test re-runs the migration in a transaction it rolls back.
func TestConfirmedDeviceTypeMigration(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	migration, err := migrationFiles.ReadFile("078_confirmed_device_type.sql")
	require.NoError(t, err)

	tx, err := database.BeginTxx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	insert := func(ip string, evidence any) (id string) {
		require.NoError(t, tx.QueryRowContext(ctx, `
			INSERT INTO hosts (ip_address, device_type, device_type_source, device_type_evidence)
			VALUES ($1, 'nas', 'manual', $2::jsonb) RETURNING id`, ip, evidence).Scan(&id))
		return id
	}
	confirmed := insert("198.18.78.1", `[{"source":"manual_reason","detail":"Confirmed by user","points":0}]`)
	explained := insert("198.18.78.2", `[{"source":"manual_reason","detail":"SSH banner","points":0}]`)
	unexplained := insert("198.18.78.3", nil)

	_, err = tx.ExecContext(ctx, string(migration))
	require.NoError(t, err)

	for id, want := range map[string]struct {
		source      string
		hasEvidence bool
	}{
		confirmed:   {"confirmed", false},
		explained:   {"manual", true},
		unexplained: {"manual", false},
	} {
		var source string
		var hasEvidence bool
		require.NoError(t, tx.QueryRowContext(ctx,
			`SELECT device_type_source, device_type_evidence IS NOT NULL FROM hosts WHERE id = $1`, id,
		).Scan(&source, &hasEvidence))
		assert.Equal(t, want.source, source)
		assert.Equal(t, want.hasEvidence, hasEvidence)
	}
}

func TestHardwareOverrideAndCurrentPorts(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewHostRepository(f.db)
	id := f.host("192.0.2.137")
	f.port(f.job("completed", 2, "initial"), id, 22, "open", "")
	f.port(f.job("completed", 1, "latest"), id, 22, "closed", "")
	f.port(f.job("completed", 1, "database"), id, 5432, "open", "")
	value := "physical"
	host, err := repo.UpdateHost(f.ctx, id, UpdateHostInput{HardwareOverride: &value})
	require.NoError(t, err)
	require.Equal(t, &value, host.HardwareOverride)
	require.NoError(t, repo.RefreshDeviceType(f.ctx, id))
	rows, _, err := repo.ListHosts(f.ctx, &HostFilters{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, &value, rows[0].HardwareOverride)
	assert.Equal(t, []string{"5432/tcp"}, rows[0].OpenPortKeys)
	automatic := ""
	host, err = repo.UpdateHost(f.ctx, id, UpdateHostInput{HardwareOverride: &automatic})
	require.NoError(t, err)
	assert.Nil(t, host.HardwareOverride)
}

func TestMergeHostsHardwareOverride(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	repo := NewHostRepository(f.db)
	for _, tc := range []struct{ targetIP, sourceIP, targetOverride, want string }{
		{"192.0.2.41", "192.0.2.42", "unknown", "unknown"},
		{"192.0.2.43", "192.0.2.44", "", "virtual"},
	} {
		target, source := f.host(tc.targetIP), f.host(tc.sourceIP)
		f.exec("UPDATE hosts SET hardware_override = 'virtual' WHERE id = $1", source)
		if tc.targetOverride != "" {
			f.exec("UPDATE hosts SET hardware_override = $1 WHERE id = $2", tc.targetOverride, target)
		}
		_, err := repo.MergeHosts(f.ctx, target, source)
		require.NoError(t, err)
		host, err := repo.GetHost(f.ctx, target)
		require.NoError(t, err)
		require.Equal(t, &tc.want, host.HardwareOverride)
	}
}

func TestDeviceTypeUsesTheReverseLookupTime(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.37"
	id := f.host(ip)
	at := time.Now().UTC().Truncate(time.Microsecond)
	f.listener(id, 4070, "open", at)
	f.exec(`UPDATE hosts SET hostname='sonos-kitchen', hostname_source='ptr' WHERE id=$1`, id)
	f.exec(`INSERT INTO host_dns_records(host_id,record_type,value) VALUES($1,'PTR','sonos-kitchen')`, id)
	repo := NewHostRepository(f.db)
	check := func(want devicetype.Type) {
		t.Helper()
		signals, err := repo.DeviceTypeSignals(f.ctx, []uuid.UUID{id}, at)
		require.NoError(t, err)
		assert.Equal(t, want, devicetype.Classify(signals[id].Signals).Type)
	}
	check(devicetype.Unknown) // neither copy dates a lookup
	f.exec(`UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2`, at.Add(-time.Minute), ip)
	f.exec(`INSERT INTO dns_cache(direction, lookup_key, resolved_value, resolved_at)
	        VALUES ('reverse', $1, 'sonos-kitchen.example', $2)`, ip, at)
	check(devicetype.TVMedia)
	for _, invalid := range []time.Time{at.Add(time.Minute), at.Add(-time.Minute)} {
		f.exec(`UPDATE dns_cache SET resolved_at=$1`, invalid)
		check(devicetype.Unknown)
	}
	f.exec(`UPDATE address_periods SET changed_at=$1 WHERE ip_address=$2`, at.Add(-32*day*time.Hour), ip)
	f.exec(`UPDATE dns_cache SET resolved_at=$1`, at.Add(-31*day*time.Hour))
	check(devicetype.Unknown)
}
