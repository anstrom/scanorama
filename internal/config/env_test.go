package config

import (
	"bytes"
	"fmt"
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
	settings, invalid := applyEnv(cfg)
	require.Empty(t, invalid)
	require.NoError(t, safeJSONUnmarshal([]byte(`{"api": {"cors_origins": ["https://file.example.com"]}}`), cfg))

	overridden := resolveEnv(settings)
	require.Len(t, overridden, 1)
	assert.Equal(t, "SCANORAMA_API_CORS_ORIGINS", overridden[0].name)
	assert.Equal(t, []string{"https://file.example.com"}, cfg.API.CORSOrigins)
}

// An unusable value stops the start instead of leaving, say, authentication
// off; every bad variable is named.
func TestLoad_SecurityInvalidVariablesOmitValues(t *testing.T) {
	for _, name := range []string{
		"SCANORAMA_API_AUTH_ENABLED",
		"SCANORAMA_API_PORT",
		"SCANORAMA_API_READ_TIMEOUT",
	} {
		t.Setenv(name, configMarker)
	}
	_, err := Load(writeEnvTestConfig(t, "config.yaml", envTestDatabase))
	require.Error(t, err)
	for _, want := range []string{
		"SCANORAMA_API_AUTH_ENABLED: invalid value, want true or false",
		"SCANORAMA_API_PORT: invalid integer",
		"SCANORAMA_API_READ_TIMEOUT: invalid duration, want a value such as 30s or 5m",
	} {
		assert.ErrorContains(t, err, want)
	}
	assert.NotContains(t, err.Error(), "ZXQ")
}

// A variable of the wrong type must not stop the start when the file sets the
// key, and it must when the variable would count.
func TestLoad_InvalidVariableAndFile(t *testing.T) {
	const yamlDB = "database: {host: localhost, database: d, username: u}\n"
	const jsonDB = `{"database": {"host": "localhost", "database": "d", "username": "u"}, `
	for _, tc := range []struct {
		name, variable, file, body string
		wantErr                    bool
	}{
		{"int in file", "SCANORAMA_API_PORT", "c.yaml", yamlDB + "api: {port: 8443}\n", false},
		{"int equal to 1", "SCANORAMA_API_PORT", "c.yaml", yamlDB + "api: {port: 1}\n", false},
		{"int in JSON file", "SCANORAMA_API_PORT", "c.json", jsonDB + `"api": {"port": 8443}}`, false},
		{"JSON key in another case", "SCANORAMA_API_PORT", "c.json", jsonDB + `"API": {"Port": 8443}}`, false},
		{"false in file", "SCANORAMA_API_ENABLE_CORS", "c.yaml", yamlDB + "api: {enable_cors: false}\n", false},
		{"duration in file", "SCANORAMA_API_READ_TIMEOUT", "c.yaml", yamlDB + "api: {read_timeout: 30s}\n", false},
		{"through a YAML merge", "SCANORAMA_API_PORT", "c.yaml",
			yamlDB + "x-api: &x {port: 8443}\napi: {<<: *x}\n", false},
		{"absent", "SCANORAMA_API_PORT", "c.yaml", yamlDB, true},
		{"absent in JSON", "SCANORAMA_API_PORT", "c.json", jsonDB + `"api": {}}`, true},
		{"null in file", "SCANORAMA_API_PORT", "c.yaml", yamlDB + "api: {port: }\n", true},
		{"same name in another section", "SCANORAMA_API_PORT", "c.yaml",
			"database: {host: localhost, port: 5433, database: d, username: u}\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureEnvLog(t)
			t.Setenv(tc.variable, "wrong")
			_, err := Load(writeEnvTestConfig(t, tc.file, tc.body))
			if tc.wantErr {
				require.ErrorContains(t, err, "invalid environment variable: "+tc.variable)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, strings.Count(logged.String(), "variable="+tc.variable+" "), logged.String())
		})
	}
}

func TestParseEnvValue_Float(t *testing.T) {
	value, err := parseEnvValue("1.5", reflect.TypeFor[float64]())
	require.NoError(t, err)
	assert.InDelta(t, 1.5, value.Float(), 0)

	_, err = parseEnvValue(configMarker, reflect.TypeFor[float64]())
	assert.EqualError(t, err, "invalid number")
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
	assert.ElementsMatch(t, []string{"SCANORAMA_API_OIDC_ENABLED", "SCANORAMA_API_OIDC_CLIENT_SECRET"},
		cfg.API.SignInEnvironmentVariables())
}

func TestLoad_SignInEnvironmentSources(t *testing.T) {
	t.Setenv("SCANORAMA_API_AUTH_ENABLED", "false")
	t.Setenv("SCANORAMA_API_OIDC_ENABLED", "false")
	t.Setenv("SCANORAMA_API_OIDC_CLIENT_ID", "example-client")
	t.Setenv("SCANORAMA_API_OIDC_SCOPES", "openid,email")
	t.Setenv("SCANORAMA_API_OIDC_CLIENT_SECRET", "fixture-ignored-secret")
	cfg, err := Load(writeEnvTestConfig(t, "config.yaml", `
database: {host: localhost, database: d, username: u}
api:
  auth_enabled: false
  oidc:
    client_id: example-client
    scopes: []
    client_secret_file: example-secret-file
`))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"SCANORAMA_API_OIDC_ENABLED", "SCANORAMA_API_OIDC_SCOPES"},
		cfg.API.SignInEnvironmentVariables())
	assert.False(t, cfg.API.OIDC.Enabled)
	assert.Equal(t, []string{"openid", "email"}, cfg.API.OIDC.Scopes)
}

// client_secret and client_secret_file exclude each other. A variable for one
// must not stop the start when the file sets the other, and it must never
// decide which of two secrets in the file is used.
func TestLoad_OIDCSecretInFileWinsOverVariables(t *testing.T) {
	dir := t.TempDir()
	inFile, inEnv := filepath.Join(dir, "in-file"), filepath.Join(dir, "in-env")
	for _, path := range []string{inFile, inEnv} {
		require.NoError(t, os.WriteFile(path, []byte("content"), DefaultFilePermissions))
	}
	const secretVar, fileVar = "SCANORAMA_API_OIDC_CLIENT_SECRET", "SCANORAMA_API_OIDC_CLIENT_SECRET_FILE"
	const both = "set client_secret or client_secret_file, not both"
	type want struct{ secret, file, err string }
	for _, tc := range []struct {
		name               string
		fileSecret, file   string // in the config file
		envSecret, envFile string
		want               want
		warnings           []string
	}{
		{"path in file, secret in variable", "", inFile, "env-secret", "", want{file: inFile}, []string{secretVar}},
		{"secret in file, path in variable", "file-secret", "", "", inEnv, want{secret: "file-secret"},
			[]string{fileVar}},
		{"path in file, both in variables", "", inFile, "env-secret", inEnv, want{file: inFile},
			[]string{secretVar, fileVar}},
		{"path in file and equal in variable, with secret", "", inFile, "env-secret", inFile, want{file: inFile},
			[]string{secretVar}},
		{"secret in file and equal in variable, with path", "file-secret", "", "file-secret", inEnv,
			want{secret: "file-secret"}, []string{fileVar}},
		{"both in file", "file-secret", inFile, "", "", want{err: both}, nil},
		{"both in file, one equal in variable", "file-secret", inFile, "file-secret", "", want{err: both}, nil},
		{"both in file, the other equal in variable", "file-secret", inFile, "", inFile, want{err: both}, nil},
		{"secret in variable only", "", "", "env-secret", "", want{secret: "env-secret"}, nil},
		{"path in variable only", "", "", "", inEnv, want{file: inEnv}, nil},
		{"both in variables", "", "", "env-secret", inEnv, want{err: both}, nil},
	} {
		// JSON is valid YAML, so both decoders read the same text.
		for _, ext := range []string{"yaml", "json"} {
			t.Run(tc.name+" "+ext, func(t *testing.T) {
				logged := captureEnvLog(t)
				t.Setenv(secretVar, tc.envSecret)
				t.Setenv(fileVar, tc.envFile)
				cfg, err := Load(writeEnvTestConfig(t, "config."+ext, fmt.Sprintf(`{
					"database": {"host": "localhost", "database": "d", "username": "u"},
					"api": {"auth_enabled": true, "oidc": {"enabled": true, "client_id": "scanorama",
						"issuer": "https://login.example.com/tenant",
						"redirect_url": "https://scanorama.example.com/api/v1/auth/oidc/callback",
						"client_secret": %q, "client_secret_file": %q}}}`, tc.fileSecret, tc.file)))
				if tc.want.err != "" {
					require.ErrorContains(t, err, tc.want.err)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tc.want.secret, cfg.API.OIDC.ClientSecret)
				assert.Equal(t, tc.want.file, cfg.API.OIDC.ClientSecretFile)
				out := logged.String()
				assert.Equal(t, len(tc.warnings), strings.Count(out, "Environment variable has no effect"), out)
				for _, name := range tc.warnings {
					assert.Contains(t, out, "variable="+name+" ")
				}
				assert.NotContains(t, out, "env-secret")
				assert.NotContains(t, out, "file-secret")
			})
		}
	}
}

// captureEnvLog collects what is logged during the test.
func captureEnvLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logged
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
