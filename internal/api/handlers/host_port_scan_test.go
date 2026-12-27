package handlers

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
)

func TestHostToResponse_LastPortScan(t *testing.T) {
	h := NewHostHandler(nilHostServicer{}, createTestLogger(), metrics.NewRegistry())
	at := time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)
	ports := 1000

	wire := func(host *db.Host) map[string]any {
		body, err := json.Marshal(h.hostToResponse(host))
		require.NoError(t, err)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(body, &raw))
		return raw
	}

	scanned := wire(&db.Host{LastPortScanAt: &at, LastPortScanPorts: &ports})
	assert.Equal(t, "2026-12-20T08:30:00Z", scanned["last_port_scan_at"])
	assert.EqualValues(t, 1000, scanned["last_port_scan_ports"])

	never := wire(&db.Host{})
	assert.NotContains(t, never, "last_port_scan_at")
	assert.NotContains(t, never, "last_port_scan_ports")
}
