//go:build integration

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
	"github.com/anstrom/scanorama/test/helpers"
)

func TestBulkSlowFiltersMatchHostList(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx := context.Background()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	hosts := db.NewHostRepository(database)
	logger := createTestLogger()
	h := NewHostHandler(services.NewHostService(hosts, logger), logger, metrics.NewRegistry()).
		WithHostIdentities(mockHostIdentities{})

	for _, tc := range []struct {
		name, filter  string
		status, count int
	}{
		{"invalid scan ID", "slow_scan_id=invalid", 400, 0},
		{"missing scan", "slow_scan_id=" + uuid.NewString(), 404, 0},
		{"both filters", "slow_scan_id=%SCAN%&slow_targets=192.0.2.193", 400, 0},
		{"no slow hosts", "slow_targets=192.0.2.194", 200, 0},
		{"targets and status", "slow_targets=192.0.2.192/30&status=up", 200, 1},
		{"stored exclusions", "slow_scan_id=%SCAN%", 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, scanID, slow, fast, down := bulkSlowHosts(t, database)
			filter := strings.ReplaceAll(tc.filter, "%SCAN%", scanID.String())
			query := "?search=" + name + "&" + filter
			list := httptest.NewRecorder()
			h.ListHosts(list, httptest.NewRequest(http.MethodGet, "/hosts"+query, nil))
			require.Equal(t, tc.status, list.Code, list.Body.String())
			if list.Code == http.StatusOK {
				var page struct {
					Data []HostResponse `json:"data"`
				}
				require.NoError(t, json.Unmarshal(list.Body.Bytes(), &page))
				require.Len(t, page.Data, tc.count)
				if tc.count == 1 {
					require.Equal(t, slow.String(), page.Data[0].ID)
				}
			}
			for _, op := range []struct {
				path, body string
				handle     http.HandlerFunc
			}{
				{"os", `{"all_matching":true,"family":"Embedded"}`, h.BulkSetHostOS},
				{"device-type", `{"all_matching":true,"device_type":"nas"}`, h.BulkSetDeviceType},
			} {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/"+op.path+query, strings.NewReader(op.body))
				op.handle(w, req)
				assert.Equal(t, list.Code, w.Code, "%s: %s", op.path, w.Body.String())
				if w.Code == http.StatusOK {
					var result struct {
						Updated int `json:"updated"`
					}
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
					assert.Equal(t, tc.count, result.Updated, op.path)
				}
			}
			for _, id := range []uuid.UUID{slow, fast, down} {
				host, err := hosts.GetHost(ctx, id)
				require.NoError(t, err)
				if id == slow && tc.count == 1 {
					require.NotNil(t, host.OSFamily)
					require.NotNil(t, host.DeviceType)
					assert.Equal(t, "Embedded", *host.OSFamily)
					assert.Equal(t, "nas", *host.DeviceType)
				} else {
					assert.Nil(t, host.OSFamily)
					assert.Nil(t, host.DeviceType)
				}
			}
		})
	}
}

func bulkSlowHosts(t *testing.T, database *db.DB) (
	name string, scanID, slow, fast, down uuid.UUID,
) {
	t.Helper()
	ctx := context.Background()
	// Keep even a bulk request that ignores the slow filter inside this fixture.
	name = uuid.NewString()
	slow, fast, down, job := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `INSERT INTO hosts (id, ip_address, status, hostname) VALUES
		($1, '192.0.2.193', 'up', $4), ($2, '192.0.2.194', 'up', $4), ($3, '192.0.2.195', 'down', $4)`,
		slow, fast, down, name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := database.ExecContext(ctx, "DELETE FROM hosts WHERE id IN ($1,$2,$3)", slow, fast, down)
		assert.NoError(t, err)
	})
	_, err = database.ExecContext(ctx, `INSERT INTO scan_jobs (id, status, started_at, completed_at)
		VALUES ($1, 'completed', now(), now())`, job)
	require.NoError(t, err)
	scans := db.NewScanRepository(database)
	t.Cleanup(func() { assert.NoError(t, scans.DeleteScan(ctx, job)) })
	jobs := db.NewScanJobRepository(database)
	require.NoError(t, jobs.RecordHostTiming(ctx, job, slow, 12000, 100))
	require.NoError(t, jobs.RecordHostTiming(ctx, job, fast, 100, 100))
	require.NoError(t, jobs.RecordHostTiming(ctx, job, down, 12000, 100))
	scan, err := scans.CreateScan(ctx, db.CreateScanInput{
		Name: name, ScanType: "connect", Ports: "22", Targets: []string{"192.0.2.192/30"},
		RunOptions: &db.ScanRunOptions{ExcludedIPs: []string{"192.0.2.195"}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, scans.DeleteScan(ctx, scan.ID)) })
	return name, scan.ID, slow, fast, down
}
