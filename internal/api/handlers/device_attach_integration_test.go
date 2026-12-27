//go:build integration

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
	"github.com/anstrom/scanorama/test/helpers"
)

// The missing device is only detected by the foreign key on hosts.device_id, so
// this needs a real database.
func TestAttachHost_Database(t *testing.T) {
	if testing.Short() {
		t.Skip("requires PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	devices := db.NewDeviceRepository(database)
	router := newDeviceRouter(NewDeviceHandler(
		services.NewDeviceService(devices, createTestLogger()), createTestLogger(), metrics.NewRegistry()))

	// 192.0.2.0/24 is reserved for documentation.
	const ip = "192.0.2.189"
	removeHost := func() {
		_, err := database.ExecContext(context.Background(), "DELETE FROM hosts WHERE ip_address = $1::inet", ip)
		assert.NoError(t, err)
	}
	removeHost() // a killed earlier run may have left it
	t.Cleanup(removeHost)

	host, err := db.NewHostRepository(database).CreateHost(ctx,
		db.CreateHostInput{IPAddress: ip, Status: db.HostStatusUp})
	require.NoError(t, err)
	device, err := devices.CreateDevice(ctx, db.CreateDeviceInput{Name: "attach-" + uuid.NewString()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, devices.DeleteDevice(context.Background(), device.ID)) })

	known, attached := device.ID.String(), host.ID.String()
	unknown := uuid.NewString()

	// Every case runs against the same host, and the successful attach comes
	// first, so a rejected request must leave that attachment in place.
	for _, tt := range []struct {
		name, device, host string
		status             int
		message            string
	}{
		{"success", known, attached, http.StatusNoContent, ""},
		{"missing device", unknown, attached, http.StatusNotFound, "device not found"},
		{"missing host", known, unknown, http.StatusNotFound, "host not found"},
		{"both missing", unknown, unknown, http.StatusNotFound, "host not found"},
		{"malformed device ID", "bad-id", attached, http.StatusBadRequest, ""},
		{"malformed host ID", known, "bad-id", http.StatusBadRequest, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := "/devices/" + tt.device + "/hosts/" + tt.host
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, http.NoBody).WithContext(ctx))

			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.message != "" {
				var raw map[string]any
				require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
				assert.Equal(t, tt.message, raw["message"])
			}

			var deviceID uuid.UUID
			require.NoError(t, database.QueryRowContext(ctx,
				"SELECT device_id FROM hosts WHERE id = $1", host.ID).Scan(&deviceID))
			assert.Equal(t, device.ID, deviceID)
		})
	}
}
