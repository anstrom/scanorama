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

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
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

	unclassified, err := repo.ListUnclassifiedHostIDs(ctx, 1000)
	require.NoError(t, err)
	assert.Contains(t, unclassified, stored.ID, "a new host is unclassified")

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
		INSERT INTO port_banners (host_id, port, protocol, service, service_guessed) VALUES
			($1, 40001, 'tcp', 'http',  false),
			($1, 40002, 'tcp', 'dahua', true),
			($1, 40003, 'tcp', 'rtsp',  false),
			($1, 40004, 'tcp', '',      false)`, hostID)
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
		INSERT INTO port_banners (host_id, port, protocol, raw_banner, http_title) VALUES
			($1, 80,   'tcp', 'HTTP 200 http - Devialet Configuration', '  Devialet Configuration '),
			($1, 443,  'tcp', NULL, 'Devialet Configuration'),
			($1, 8080, 'tcp', NULL, '   '),
			($1, 8443, 'tcp', NULL, NULL),
			($1, 9000, 'tcp', NULL, repeat('x', 300))`, hostID)
	require.NoError(t, err)

	sig, _, err := repo.LoadDeviceTypeSignals(ctx, hostID)
	require.NoError(t, err)
	assert.Equal(t, []string{"Devialet Configuration", strings.Repeat("x", maxTitleChars)}, sig.HTTPTitles,
		"titles are trimmed, de-duplicated and capped; blank and NULL titles are dropped")
	assert.Equal(t, devicetype.TVMedia, devicetype.Classify(sig).Type)
}
