package daemon

import (
	"bytes"
	"log"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

// statusDump returns what d.dumpStatus logs.
func statusDump(d *Daemon) string {
	var out bytes.Buffer
	d.logger = log.New(&out, "", 0)
	d.dumpStatus()
	return out.String()
}

func TestDumpStatus(t *testing.T) {
	srv, ok := tryFakeAPIServer(t)
	require.True(t, ok, "api.New must succeed without a database")

	tests := []struct {
		name       string
		debug      bool
		apiEnabled bool
		apiServer  bool
		want       []string
	}{
		{
			name: "defaults",
			want: []string{"Debug Mode: false\n", "API Server: DISABLED\n"},
		},
		{
			name:  "debug mode",
			debug: true,
			want:  []string{"Debug Mode: true\n"},
		},
		{
			name:       "API server running",
			apiEnabled: true,
			apiServer:  true,
			want:       []string{"API Server: RUNNING on 192.0.2.1:8099\n"},
		},
		{
			name:       "API enabled but not started",
			apiEnabled: true,
			want:       []string{"API Server: DISABLED\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.API.Enabled = tt.apiEnabled
			cfg.API.Host = "192.0.2.1"
			cfg.API.Port = 8099
			cfg.Daemon.WorkDir = "/srv/scanorama-test"
			d := silentDaemon2(t, cfg)
			if tt.debug {
				d.toggleDebugMode()
			}
			if tt.apiServer {
				d.apiServer = srv
			}

			out := statusDump(d)

			assert.Contains(t, out, "Database Status: NOT CONFIGURED\n")
			assert.Contains(t, out, "Working Directory: /srv/scanorama-test\n")
			for _, want := range tt.want {
				assert.Contains(t, out, want)
			}
		})
	}
}
