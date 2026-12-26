package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureWarnings collects what the test logs, one map per entry.
func captureWarnings(t *testing.T) func() []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	return func() []map[string]any {
		var entries []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if line == "" {
				continue
			}
			var entry map[string]any
			require.NoError(t, json.Unmarshal([]byte(line), &entry))
			entries = append(entries, entry)
		}
		return entries
	}
}

// loadFile writes content to a file called name and loads it.
func loadFile(t *testing.T, name, content string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return Load(path)
}

const databaseYAML = "database: {database: scanorama, username: scanorama}\n"

func TestLoad_RemovedYAMLKeysWarnOnce(t *testing.T) {
	warnings := captureWarnings(t)

	cfg, err := loadFile(t, "config.yaml", databaseYAML+`scanning:
  worker_pool_size: 7
  default_ports: "22,80"
  retry:
    max_retries: 3
api:
  request_timeout: 30s
logging:
  structured: true
  color: true
`)

	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Scanning.WorkerPoolSize)

	entries := warnings()
	require.Len(t, entries, 5, "one warning per removed key and one for the unknown key: %v", entries)
	for i, want := range []struct {
		key  string
		line float64
	}{
		{"scanning.default_ports", 4},
		{"scanning.retry", 5},
		{"api.request_timeout", 8},
		{"logging.structured", 10},
	} {
		assert.Equal(t, "Config key has no effect and was removed; delete it from the file", entries[i]["msg"])
		assert.Equal(t, want.key, entries[i]["key"])
		assert.Equal(t, want.line, entries[i]["line"])
		assert.Equal(t, removedKeys[want.key], entries[i]["instead"])
	}
	assert.Equal(t, "Ignoring unknown config key", entries[4]["msg"])
	assert.Contains(t, entries[4]["detail"], "field color not found")
}

func TestLoad_RemovedJSONKeysWarn(t *testing.T) {
	warnings := captureWarnings(t)

	cfg, err := loadFile(t, "config.json", `{
		"database": {"database": "scanorama", "username": "scanorama"},
		"scanning": {"worker_pool_size": 7, "snmp_community": "x", "rate_limit": {"enabled": true}},
		"logging": {"rotation": {"enabled": true}}
	}`)

	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Scanning.WorkerPoolSize)

	entries := warnings()
	keys := make([]any, 0, len(entries))
	for _, entry := range entries {
		keys = append(keys, entry["key"])
		assert.NotContains(t, entry, "line")
	}
	assert.Equal(t, []any{"scanning.snmp_community", "scanning.rate_limit", "logging.rotation"}, keys)
}

func TestLoad_UnknownJSONKeyIsStillRejected(t *testing.T) {
	_, err := loadFile(t, "config.json", `{
		"database": {"database": "scanorama", "username": "scanorama"},
		"scanning": {"default_ports": "22", "worker_pool_sise": 7}
	}`)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "worker_pool_sise")
}

// TestRemovedKeys_AreNotSettings fails when a key is brought back as a setting
// and stays listed as removed.
func TestRemovedKeys_AreNotSettings(t *testing.T) {
	for key, instead := range removedKeys {
		section, name, _ := strings.Cut(key, ".")
		unknown := unknownYAMLKeys([]byte(section + ":\n  " + name + ": x\n"))
		assert.Len(t, unknown, 1, key)
		assert.NotEmpty(t, instead, key)
	}
}

// The JSON decoder ignores the case of keys and reads a section listed twice
// from both, so removing keys must do the same.
func TestLoad_RemovedJSONKeysInAnyCase(t *testing.T) {
	warnings := captureWarnings(t)

	cfg, err := loadFile(t, "config.json", `{
		"database": {"database": "scanorama", "username": "scanorama"},
		"Scanning": {"worker_pool_size": 7, "Default_Ports": "22"},
		"scanning": {"max_concurrent_targets": 9, "RETRY": {"max_retries": 3}},
		"scanning": {"scan_mode": "connect"},
		"LOGGING": {"Structured": true, "level": "debug"}
	}`)

	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Scanning.WorkerPoolSize)
	assert.Equal(t, 9, cfg.Scanning.MaxConcurrentTargets)
	assert.Equal(t, "connect", cfg.Scanning.ScanMode)
	assert.Equal(t, "debug", cfg.Logging.Level)
	entries := warnings()
	require.Len(t, entries, 3)
	for i, key := range []string{"scanning.default_ports", "scanning.retry", "logging.structured"} {
		assert.Equal(t, key, entries[i]["key"])
	}
}

func TestStripRemovedJSONKeys_LeavesOtherDataAlone(t *testing.T) {
	for _, data := range []string{
		`{"scanning": {"worker_pool_size": 7}}`,
		`{"scanning": null, "logging": [1]}`,
		`{"scanning": {"retry": {}`,
		`{"scanning": {"retry": 1},}`,
		`[1]`,
		``,
	} {
		stripped, found := stripRemovedJSONKeys([]byte(data))
		assert.Equal(t, data, string(stripped))
		assert.Empty(t, found, data)
	}
}

// A removed key that reaches its section through an alias or a merge key gets
// the same warning, with the line it is written on.
func TestLoad_RemovedYAMLKeysThroughAliases(t *testing.T) {
	warnings := captureWarnings(t)

	cfg, err := loadFile(t, "config.yaml", databaseYAML+`x-loop: &loop
  again: *loop
x-ports: &ports {default_ports: "22"}
x-retry: &retry
  worker_pool_size: 7
  retry: {max_retries: 3}
x-logging: &logging
  structured: true
scanning:
  <<: [*ports, *retry]
  snmp_community: x
logging: *logging
`)

	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Scanning.WorkerPoolSize)
	got := map[any]any{}
	for _, entry := range warnings() {
		if key, ok := entry["key"]; ok {
			got[key] = entry["line"]
		} else {
			assert.Contains(t, entry["detail"], "field x-", "only the anchors are unknown keys")
		}
	}
	assert.Equal(t, map[any]any{
		"scanning.default_ports":  4.0,
		"scanning.retry":          7.0,
		"scanning.snmp_community": 12.0,
		"logging.structured":      9.0,
	}, got)
}

// Load decodes the file twice when a variable is malformed. Neither pass may
// reject a removed key.
func TestLoad_RemovedJSONKeyWithMalformedVariable(t *testing.T) {
	warnings := captureWarnings(t)
	t.Setenv("SCANORAMA_API_PORT", "http")

	cfg, err := loadFile(t, "config.json", `{
		"database": {"database": "scanorama", "username": "scanorama"},
		"api": {"port": 9090, "request_timeout": 30000000000}
	}`)

	require.NoError(t, err)
	assert.Equal(t, 9090, cfg.API.Port)
	require.NotEmpty(t, warnings())
	assert.Equal(t, "api.request_timeout", warnings()[0]["key"])
}

// A variable for a removed setting is reported by name, never with its value,
// once per file.
func TestLoad_RemovedEnvironmentVariablesWarnOnce(t *testing.T) {
	warnings := captureWarnings(t)
	t.Setenv("SCANORAMA_SCANNING_SNMP_COMMUNITY", "s3cret")
	t.Setenv("SCANORAMA_SCANNING_RETRY_MAX_RETRIES", "3")
	t.Setenv("SCANORAMA_API_REQUEST_TIMEOUT", "30s")
	t.Setenv("SCANORAMA_LOGGING_STRUCTURED", "")
	// These never were settings.
	t.Setenv("SCANORAMA_API_REQUEST_TIMEOUT_MS", "30")
	t.Setenv("SCANORAMA_SCANNING_RETRY_BOGUS", "1")
	t.Setenv("SCANORAMA_SCANNING_RETRY", "1")
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(databaseYAML), 0o600))

	for range 2 {
		_, err := Load(path)
		require.NoError(t, err)
	}

	entries := warnings()
	require.Len(t, entries, 3)
	for i, want := range [][2]string{
		{"SCANORAMA_API_REQUEST_TIMEOUT", "api.request_timeout"},
		{"SCANORAMA_SCANNING_RETRY_MAX_RETRIES", "scanning.retry"},
		{"SCANORAMA_SCANNING_SNMP_COMMUNITY", "scanning.snmp_community"},
	} {
		assert.Equal(t, want[0], entries[i]["variable"])
		assert.Equal(t, want[1], entries[i]["key"])
		assert.Equal(t, removedKeys[want[1]], entries[i]["instead"])
	}
	assert.NotContains(t, fmt.Sprint(entries), "s3cret")
}

// The variable of a setting that still exists is never reported as removed, and
// every group is a removed key.
func TestRemovedEnvNames(t *testing.T) {
	removed := make([]string, 0, len(removedKeys))
	for key := range removedKeys {
		removed = append(removed, removedEnvNames(key)...)
	}
	walkEnvFields(reflect.ValueOf(Default()).Elem(), "", func(key string, _ reflect.Value) {
		assert.NotContains(t, removed, envName(key))
	})
	for group := range removedGroups {
		assert.Contains(t, removedKeys, group)
	}
}
