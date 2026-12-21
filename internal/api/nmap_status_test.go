package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

// fakeNmap returns a detectNmap that reports info and err.
func fakeNmap(info nmapexec.Info, err error) func(context.Context) (nmapexec.Info, error) {
	return func(context.Context) (nmapexec.Info, error) { return info, err }
}

// getAdminStatusNmap runs GET /admin/status on s and returns its nmap object.
func getAdminStatusNmap(t *testing.T, s *Server) map[string]any {
	t.Helper()
	s.httpServer = &http.Server{Addr: "127.0.0.1:8080"}
	rec := httptest.NewRecorder()
	s.adminStatusHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/status", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	nmapInfo, ok := body["nmap"].(map[string]any)
	require.True(t, ok, "admin status must carry an nmap object")
	return nmapInfo
}

func TestAdminStatus_NmapOutdated(t *testing.T) {
	s := &Server{detectNmap: fakeNmap(nmapexec.Info{
		Path: "/usr/bin/nmap", Version: "7.94SVN", Platform: "x86_64-pc-linux-gnu",
	}, nil)}

	got := getAdminStatusNmap(t, s)

	assert.Equal(t, true, got["found"])
	assert.Equal(t, "/usr/bin/nmap", got["path"])
	assert.Equal(t, "7.94SVN", got["version"])
	assert.Equal(t, "x86_64-pc-linux-gnu", got["platform"])
	assert.Equal(t, true, got["outdated"])
	assert.Equal(t, nmapexec.RecommendedMinVersion, got["recommended_minimum"])
	assert.NotContains(t, got, "error")
}

func TestAdminStatus_NmapCurrent(t *testing.T) {
	s := &Server{detectNmap: fakeNmap(nmapexec.Info{Path: "/usr/local/bin/nmap", Version: "7.993"}, nil)}

	got := getAdminStatusNmap(t, s)

	assert.Equal(t, "7.993", got["version"])
	assert.Equal(t, false, got["outdated"])
}

func TestAdminStatus_NmapConfiguredMinimum(t *testing.T) {
	cfg := config.Default()
	cfg.Scanning.NmapMinVersion = "7.991"
	s := &Server{config: cfg, detectNmap: fakeNmap(nmapexec.Info{Path: "/usr/bin/nmap", Version: "7.99"}, nil)}

	got := getAdminStatusNmap(t, s)

	assert.Equal(t, "7.991", got["recommended_minimum"])
	assert.Equal(t, true, got["outdated"])
}

func TestAdminStatus_NmapUnrecognizedVersionIsNotOutdated(t *testing.T) {
	s := &Server{detectNmap: fakeNmap(nmapexec.Info{Path: "/opt/nmap", Version: "custom-build"}, nil)}

	got := getAdminStatusNmap(t, s)

	assert.Equal(t, "custom-build", got["version"])
	assert.Equal(t, false, got["outdated"])
}

func TestAdminStatus_NmapMissing(t *testing.T) {
	s := &Server{detectNmap: fakeNmap(nmapexec.Info{}, nmapexec.ErrNmapNotFound)}

	got := getAdminStatusNmap(t, s)

	assert.Equal(t, false, got["found"])
	assert.Contains(t, got, "version")
	assert.Nil(t, got["version"], "a missing nmap reports version null, not an empty string")
	assert.Equal(t, false, got["outdated"])
	assert.Equal(t, "nmap not found in PATH", got["error"])
	assert.NotContains(t, got, "path")
}

func TestAdminStatus_NmapVersionUnreadable(t *testing.T) {
	s := &Server{detectNmap: fakeNmap(nmapexec.Info{Path: "/usr/bin/nmap"}, errors.New("exit status 2"))}

	got := getAdminStatusNmap(t, s)

	assert.Equal(t, true, got["found"])
	assert.Nil(t, got["version"])
	assert.Equal(t, "exit status 2", got["error"])
}

// logNmap runs logNmapVersion with detect and returns what it logged.
func logNmap(t *testing.T, info nmapexec.Info, err error) string {
	t.Helper()
	var buf bytes.Buffer
	s := &Server{
		logger:     slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		detectNmap: fakeNmap(info, err),
	}
	s.logNmapVersion(context.Background())
	return buf.String()
}

func TestLogNmapVersion(t *testing.T) {
	tests := []struct {
		name    string
		info    nmapexec.Info
		err     error
		want    []string
		notWant []string
	}{
		{
			name: "current",
			info: nmapexec.Info{Path: "/usr/local/bin/nmap", Version: "7.993"},
			want: []string{"level=INFO", `msg="Using nmap"`, "version=7.993", "path=/usr/local/bin/nmap"},
		},
		{
			name: "outdated",
			info: nmapexec.Info{Path: "/usr/bin/nmap", Version: "7.94SVN"},
			want: []string{"level=WARN", "older than the recommended minimum", "version=7.94SVN",
				"recommended_minimum=7.95", nmapDocsHint},
		},
		{
			name:    "unrecognized",
			info:    nmapexec.Info{Path: "/opt/nmap", Version: "custom-build"},
			want:    []string{"level=INFO", "unrecognized version"},
			notWant: []string{"level=WARN"},
		},
		{
			name: "missing",
			err:  nmapexec.ErrNmapNotFound,
			want: []string{"level=WARN", "nmap not found in PATH"},
		},
		{
			name: "unreadable",
			info: nmapexec.Info{Path: "/usr/bin/nmap"},
			err:  errors.New("exit status 2"),
			want: []string{"level=WARN", "Cannot read the nmap version", "exit status 2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := logNmap(t, tt.info, tt.err)
			for _, w := range tt.want {
				assert.Contains(t, out, w)
			}
			for _, w := range tt.notWant {
				assert.NotContains(t, out, w)
			}
		})
	}
}

func TestLogNmapVersion_SilentInTests(t *testing.T) {
	assert.Empty(t, logNmap(t, nmapexec.Info{}, nmapexec.ErrDisabledInTests))
}
