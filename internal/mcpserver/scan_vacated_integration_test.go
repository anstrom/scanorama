//go:build integration

package mcpserver

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/profiles"
	"github.com/anstrom/scanorama/internal/services"
	"github.com/anstrom/scanorama/test/helpers"
)

// recordingEnqueuer records the scans it is given and runs none.
type recordingEnqueuer struct{ ids []uuid.UUID }

func (e *recordingEnqueuer) Enqueue(_ context.Context, id uuid.UUID) (*db.Scan, error) {
	e.ids = append(e.ids, id)
	return &db.Scan{ID: id}, nil
}

// Without a profile the refusal is the server's, so run its real handler and
// service behind the tool.
func TestStartHostScan_SmartScanRefusesAVacatedHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database, _, err := helpers.ConnectToTestDatabase(ctx)
	if err != nil {
		t.Skipf("test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	hostID := uuid.New()
	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, status, ip_vacated, first_seen, last_seen)
		VALUES ($1, '198.51.100.210', 'up', TRUE, NOW(), NOW())`, hostID)
	require.NoError(t, err)
	queued := &recordingEnqueuer{}
	t.Cleanup(func() {
		for _, id := range queued.ids {
			_, _ = database.ExecContext(context.Background(), `DELETE FROM scan_jobs WHERE id = $1`, id)
		}
		_, _ = database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, hostID)
	})

	logger := slog.New(slog.DiscardHandler)
	h := handlers.NewSmartScanHandler(
		services.NewSmartScanService(database, profiles.NewManager(database), queued, logger), logger)
	a := auth.NewAuthenticator(true, []string{testKey}, nil)
	r := mux.NewRouter()
	r.Use(middleware.AuthenticationWith(a, logger))
	r.HandleFunc(apiPrefix+"/auth/session", handlers.NewAuthSessionHandler(a, logger).GetSession)
	r.HandleFunc(apiPrefix+"/smart-scan/hosts/{id}/trigger", h.TriggerHost).Methods(http.MethodPost)

	cs := connect(t, r, Options{AllowScans: true})
	res := call(t, cs, "start_host_scan", map[string]any{"host_id": hostID.String()})

	assert.True(t, res.IsError)
	assert.Contains(t, text(t, res), "taken over by another host")
	assert.Empty(t, queued.ids)
}
