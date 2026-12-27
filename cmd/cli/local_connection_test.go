package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalAPIConnection(t *testing.T) {
	useServerEnv(t, "", "")
	t.Setenv("SCANORAMA_API_KEY", "")
	t.Setenv("SCANORAMA_CLI_API_KEY", "")
	t.Setenv(apiKeyFileEnv, "")
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := "database: {database: test, username: test}\napi: {host: 127.0.0.1, port: 8181}\n"
	require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))
	viper.SetConfigFile(path)
	t.Cleanup(viper.Reset)

	for _, command := range []string{"discover", "scan"} {
		t.Run(command, func(t *testing.T) {
			sweep := newFakeSweep()
			nmap := useFakeNmap(t)
			run := func(client *APIClient) error {
				if command == "discover" {
					opts := localOpts(sweep, discoverOptions{NetworkName: "Example"})
					return discoverRun(client, io.Discard, io.Discard, opts, time.Millisecond)
				}
				opts := &scanOptions{Local: true, Targets: []string{"192.0.2.1"}, Ports: "22", ScanType: "connect"}
				return scanLocalRun(t.Context(), client, io.Discard, opts, fastLocalRun)
			}

			client, err := NewAPIClient()
			require.NoError(t, err)
			client.httpClient.Transport.(*http.Transport).DialContext = func(
				_ context.Context, network, addr string,
			) (net.Conn, error) {
				assert.Equal(t, "127.0.0.1:8181", addr)
				return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
			}
			err = run(client)
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
			for _, want := range []string{
				"connection refused", "--local", "API server", "exclusions",
				"report storage", serverURLEnv, "configured API address",
			} {
				assert.ErrorContains(t, err, want)
			}
			if command == "discover" {
				assert.ErrorContains(t, err, "network lookup")
			} else {
				assert.ErrorContains(t, err, "inventory snapshot")
			}
			assert.NotContains(t, err.Error(), "API key")
			assert.NotContains(t, err.Error(), "SCANORAMA_API_KEY")

			_, err = client.Get("/health")
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
			assert.NotContains(t, err.Error(), "--local")

			unauthorized := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			})
			client.httpClient.Transport = handlerTransport{unauthorized}
			err = run(client)
			require.True(t, isAPIStatus(err, http.StatusUnauthorized))
			assert.ErrorContains(t, err, missingAPIKeyMessage)
			assert.NotContains(t, err.Error(), serverURLEnv)
			client.apiKey = "secret-test-key"
			err = run(client)
			require.ErrorContains(t, err, "unauthorized")
			assert.NotContains(t, err.Error(), client.apiKey)
			assert.NotContains(t, err.Error(), missingAPIKeyMessage)
			assert.Empty(t, sweep.configs)
			assert.Empty(t, nmap.runs)
		})
	}
}
