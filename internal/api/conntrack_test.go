package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/scanning"
)

func conntrackFiles(count, limit string) fstest.MapFS {
	return fstest.MapFS{
		"nf_conntrack_count": {Data: []byte(count + "\n")},
		"nf_conntrack_max":   {Data: []byte(limit + "\n")},
	}
}

func TestHealthConntrackWarning(t *testing.T) {
	s, mock := healthServer(t)
	s.netfilter = conntrackFiles("80", "100")
	mock.ExpectPing()
	code, body := getHealth(t, s)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "healthy", body["status"])
	checks := body["checks"].(map[string]any)
	assert.Equal(t, "ok", checks["database"])
	assert.Contains(t, checks["conntrack"], "80 of 100 entries")
	assert.NoError(t, mock.ExpectationsWereMet())

	for name, files := range map[string]fstest.MapFS{
		"absent":     {},
		"no max":     {"nf_conntrack_count": {Data: []byte("99")}},
		"bad count":  conntrackFiles("bad", "100"),
		"bad limit":  conntrackFiles("99", "-1"),
		"zero limit": conntrackFiles("99", "0"),
		"recovered":  conntrackFiles("79", "100"),
	} {
		t.Run(name, func(t *testing.T) {
			code, body := getHealth(t, &Server{netfilter: files})
			assert.Equal(t, http.StatusOK, code)
			assert.NotContains(t, body["checks"], "conntrack")
		})
	}
}

func TestConntrackLogDuringScans(t *testing.T) {
	var log bytes.Buffer
	s := &Server{netfilter: conntrackFiles("99", "100"), logger: slog.New(slog.NewTextHandler(&log, nil))}
	var monitor conntrackMonitor
	now := time.Now()
	var stats scanning.QueueStats
	monitor.sample(s, stats, now)
	assert.Empty(t, log.String())
	stats.ActiveScans = 1
	monitor.sample(s, stats, now)
	assert.Contains(t, log.String(), "level=WARN")
	assert.Contains(t, log.String(), "99 of 100 entries")
	for range 3 {
		monitor.sample(s, stats, now.Add(time.Second))
		getHealth(t, s)
	}
	assert.Equal(t, 1, strings.Count(log.String(), "level=WARN"))
	stats.ActiveScans = 0
	stats.TotalCompleted++
	monitor.sample(s, stats, now.Add(time.Minute))
	assert.Equal(t, 2, strings.Count(log.String(), "level=WARN"))
	monitor.sample(s, stats, now.Add(2*time.Minute))
	assert.Equal(t, 2, strings.Count(log.String(), "level=WARN"))
}
