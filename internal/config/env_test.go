package config

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const envTestDatabase = "database: {host: localhost, database: testdb, username: testuser}\n"

func writeEnvTestConfig(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(body), DefaultFilePermissions))
	return path
}

func TestLoad_ReadsVariableOfEverySection(t *testing.T) {
	for name, value := range map[string]string{
		"SCANORAMA_API_PORT":                    "38499",
		"SCANORAMA_API_AUTH_ENABLED":            "true",
		"SCANORAMA_API_API_KEYS":                "first-key-0123456789, second-key-0123456789",
		"SCANORAMA_API_READ_TIMEOUT":            "42s",
		"SCANORAMA_API_TLS_KEY_FILE":            "/etc/tls/key.pem",
		"SCANORAMA_SCANNING_WORKER_POOL_SIZE":   "3",
		"SCANORAMA_SCANNING_SCAN_MODE":          "connect",
		"SCANORAMA_DISCOVERY_AUTO_SEED":         "false",
		"SCANORAMA_DISCOVERY_GLOBAL_EXCLUSIONS": "192.0.2.1,198.51.100.0/24",
		"SCANORAMA_LOGGING_FORMAT":              "json",
		"SCANORAMA_DB_CONN_MAX_LIFETIME":        "7m",
		"SCANORAMA_PID_FILE":                    "/run/test.pid",
		"SCANORAMA_API_KEY":                     "client-key-is-not-a-setting",
		"SCANORAMA_API_CORS_ORIGINS":            "", // empty counts as not set
	} {
		t.Setenv(name, value)
	}

	cfg, err := Load(writeEnvTestConfig(t, "config.yaml", envTestDatabase))
	require.NoError(t, err)

	assert.Equal(t, 38499, cfg.API.Port)
	assert.True(t, cfg.API.AuthEnabled)
	assert.Equal(t, []string{"first-key-0123456789", "second-key-0123456789"}, cfg.API.APIKeys)
	assert.Equal(t, 42*time.Second, cfg.API.ReadTimeout)
	assert.Equal(t, "/etc/tls/key.pem", cfg.API.TLS.KeyFile)
	assert.Equal(t, 3, cfg.Scanning.WorkerPoolSize)
	assert.Equal(t, validScanConnect, cfg.Scanning.ScanMode)
	assert.False(t, cfg.Discovery.AutoSeed)
	assert.Equal(t, []string{"192.0.2.1", "198.51.100.0/24"}, cfg.Discovery.GlobalExclusions)
	assert.Equal(t, validLogJSON, cfg.Logging.Format)
	assert.Equal(t, 7*time.Minute, cfg.Database.ConnMaxLifetime)
	assert.Equal(t, "/run/test.pid", cfg.Daemon.PIDFile)
	assert.Equal(t, []string{"*"}, cfg.API.CORSOrigins)
}

// The example config ships `password: ""` and `api_keys: []`; neither may
// cancel the variable.
func TestLoad_EmptyFileValueKeepsVariable(t *testing.T) {
	t.Setenv("SCANORAMA_DB_PASSWORD", "from-env")
	t.Setenv("SCANORAMA_API_API_KEYS", "key-from-env-0123456789")
	for name, body := range map[string]string{
		"config.yaml": "database: {host: localhost, database: d, username: u, password: \"\"}\napi: {api_keys: []}\n",
		"config.json": `{"database": {"host": "localhost", "database": "d", "username": "u", "password": ""},
			"api": {"api_keys": []}}`,
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(writeEnvTestConfig(t, name, body))
			require.NoError(t, err)
			assert.Equal(t, "from-env", cfg.Database.Password)
			assert.Equal(t, []string{"key-from-env-0123456789"}, cfg.API.APIKeys)
		})
	}
}

// An explicit empty list of trusted proxies trusts nobody, whatever the
// variable says. Without the key, or without a value for it, the variable counts.
func TestLoad_EmptyTrustedProxiesInFileTrustsNobody(t *testing.T) {
	const db = "database: {host: localhost, database: d, username: u}\n"
	const jsonDB = `{"database": {"host": "localhost", "database": "d", "username": "u"}, "api": `
	t.Setenv("SCANORAMA_API_TRUSTED_PROXIES", "192.0.2.1,198.51.100.0/24")
	fromEnv := []string{"192.0.2.1", "198.51.100.0/24"}
	for _, tc := range []struct {
		name, file, body string
		want             []string
	}{
		{"yaml empty", "config.yaml", db + "api: {trusted_proxies: []}\n", []string{}},
		{"yaml null", "config.yaml", db + "api: {trusted_proxies: }\n", fromEnv},
		{"yaml absent", "config.yaml", db, fromEnv},
		{"json empty", "config.json", jsonDB + `{"trusted_proxies": []}}`, []string{}},
		{"json null", "config.json", jsonDB + `{"trusted_proxies": null}}`, fromEnv},
		{"json absent", "config.json", jsonDB + `{}}`, fromEnv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeEnvTestConfig(t, tc.file, tc.body))
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.API.TrustedProxies)
		})
	}
}

// A value in the file wins, including false and 0, and the ignored variable is
// reported once, without its value.
func TestLoad_FileWinsOverVariableWithWarning(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	t.Setenv("SCANORAMA_DB_PASSWORD", "env-secret")
	t.Setenv("SCANORAMA_API_ENABLE_CORS", "true")
	t.Setenv("SCANORAMA_API_HOST", "127.0.0.1") // the same as the file: no conflict

	path := writeEnvTestConfig(t, "config.yaml",
		"database: {host: localhost, database: d, username: u, password: file-secret}\n"+
			"api: {enable_cors: false, host: 127.0.0.1}\n")
	for range 2 {
		cfg, err := Load(path)
		require.NoError(t, err)
		assert.Equal(t, "file-secret", cfg.Database.Password)
		assert.False(t, cfg.API.EnableCORS)
	}

	out := logged.String()
	assert.Equal(t, 1, strings.Count(out, "variable=SCANORAMA_DB_PASSWORD"), out)
	assert.Equal(t, 1, strings.Count(out, "variable=SCANORAMA_API_ENABLE_CORS"), out)
	assert.NotContains(t, out, "SCANORAMA_API_HOST")
	assert.NotContains(t, out, "secret")
}

// The JSON decoder reuses a list's memory, which must not hide the conflict.
func TestResolveEnv_ListOverriddenByJSON(t *testing.T) {
	t.Setenv("SCANORAMA_API_CORS_ORIGINS", "https://env.example.com")
	cfg := Default()
	settings, err := applyEnv(cfg)
	require.NoError(t, err)
	require.NoError(t, safeJSONUnmarshal([]byte(`{"api": {"cors_origins": ["https://file.example.com"]}}`), cfg))

	overridden := resolveEnv(settings)
	require.Len(t, overridden, 1)
	assert.Equal(t, "SCANORAMA_API_CORS_ORIGINS", overridden[0].name)
	assert.Equal(t, []string{"https://file.example.com"}, cfg.API.CORSOrigins)
}

// An unusable value stops the start instead of leaving, say, authentication
// off; every bad variable is named.
func TestLoad_InvalidVariable(t *testing.T) {
	for name, value := range map[string]string{
		"SCANORAMA_API_AUTH_ENABLED": "ture",
		"SCANORAMA_API_PORT":         "http",
		"SCANORAMA_API_READ_TIMEOUT": "10",
	} {
		t.Setenv(name, value)
	}
	_, err := Load(writeEnvTestConfig(t, "config.yaml", envTestDatabase))
	require.Error(t, err)
	for _, want := range []string{
		`SCANORAMA_API_AUTH_ENABLED: invalid value "ture"`,
		`SCANORAMA_API_PORT: invalid integer "http"`,
		`SCANORAMA_API_READ_TIMEOUT: invalid duration "10"`,
	} {
		assert.ErrorContains(t, err, want)
	}
}

func TestParseEnvValue_Float(t *testing.T) {
	value, err := parseEnvValue("1.5", reflect.TypeFor[float64]())
	require.NoError(t, err)
	assert.InDelta(t, 1.5, value.Float(), 0)

	_, err = parseEnvValue("twice", reflect.TypeFor[float64]())
	assert.EqualError(t, err, `invalid number "twice"`)
}

// OIDCConfig has its own JSON decoder, which must not reset what the file
// does not mention.
func TestLoad_JSONKeepsOIDCVariables(t *testing.T) {
	t.Setenv("SCANORAMA_API_OIDC_CLIENT_SECRET", "oidc-from-env")
	t.Setenv("SCANORAMA_API_OIDC_ENABLED", "true")
	cfg, err := Load(writeEnvTestConfig(t, "config.json", `{
		"database": {"host": "localhost", "database": "d", "username": "u"},
		"api": {"auth_enabled": true, "oidc": {"issuer": "https://login.example.com/tenant", "client_id": "scanorama",
			"redirect_url": "https://scanorama.example.com/api/v1/auth/oidc/callback"}}}`))
	require.NoError(t, err)
	assert.True(t, cfg.API.OIDC.Enabled)
	assert.Equal(t, "oidc-from-env", cfg.API.OIDC.ClientSecret)
}

// Every variable must belong to one setting, be of a type parseEnvValue
// supports, and not be one the CLI or another package reads for itself.
func TestEnvNames(t *testing.T) {
	used := map[string]string{
		"SCANORAMA_API_KEY": "CLI", "SCANORAMA_CLI_API_KEY": "CLI", "SCANORAMA_API_KEY_FILE": "CLI",
		"SCANORAMA_SECRET_KEY": "crypto", "SCANORAMA_IEEE_DATA_DIR": "oui",
	}
	samples := map[reflect.Kind]string{reflect.Bool: "true", reflect.String: "x", reflect.Slice: "x"}
	keys := map[string]bool{}
	walkEnvFields(reflect.ValueOf(Default()).Elem(), "", func(key string, field reflect.Value) {
		keys[key] = true
		name := envName(key)
		assert.Empty(t, used[name], "%s is used by %s and %s", name, key, used[name])
		used[name] = key

		sample, ok := samples[field.Kind()]
		if !ok {
			sample = "1"
		}
		if field.Type() == durationType {
			sample = "1s"
		}
		_, err := parseEnvValue(sample, field.Type())
		assert.NoError(t, err, key)
	})
	for key := range envNames {
		assert.True(t, keys[key], "%s is not a setting", key)
	}
	assert.False(t, keys["discovery.networks"], "a list of networks does not fit in a variable")
}
