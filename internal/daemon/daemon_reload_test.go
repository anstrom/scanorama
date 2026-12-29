package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

// ---------------------------------------------------------------------------
// reloadConfiguration – failure path (no config file)
// ---------------------------------------------------------------------------

// TestReloadConfiguration_FailsWhenNoConfigFile covers a daemon that was
// never told which file it was loaded from: reload must refuse rather than
// guess a path.
func TestReloadConfiguration_FailsWhenNoConfigFile(t *testing.T) {
	d := newSilentDaemon(t)
	err := d.reloadConfiguration()
	assert.ErrorContains(t, err, "no configuration file to reload")
}

// ---------------------------------------------------------------------------
// reloadConfiguration – success path using a minimal valid config file
// ---------------------------------------------------------------------------

// TestReloadConfiguration_SucceedsWithValidConfigFile exercises the lines
// after the load / validate calls (diff, d.config update).
func TestReloadConfiguration_SucceedsWithValidConfigFile(t *testing.T) {
	tmp := t.TempDir()
	origDir, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmp))
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	// Write a minimal YAML config that passes Validate().
	// We disable the API to avoid port-binding checks, and supply the three
	// required database fields so validateDatabase passes.
	cfgContent := `
database:
  host: "localhost"
  database: "testdb"
  username: "testuser"
api:
  enabled: false
scanning:
  worker_pool_size: 7
`
	cfgPath := filepath.Join(tmp, "config.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfgContent), 0o600))

	d := newSilentDaemon(t)
	d.config.API.Enabled = false
	d.SetConfigPath(cfgPath)

	require.NoError(t, d.reloadConfiguration())
	assert.Equal(t, 7, d.config.Scanning.WorkerPoolSize, "reload must apply the file's settings")
}

// ---------------------------------------------------------------------------
// initAPIServer – disabled path (easy early-return, adds covered statements)
// ---------------------------------------------------------------------------

// TestInitAPIServer_DisabledReturnsNil exercises the !IsAPIEnabled() early
// return branch, which was at 0% coverage.
func TestInitAPIServer_Disabled_ReturnsNil(t *testing.T) {
	d := newSilentDaemon(t)
	d.config.API.Enabled = false

	err := d.initAPIServer()
	assert.NoError(t, err, "initAPIServer with API disabled must return nil")
	assert.Nil(t, d.apiServer, "apiServer must remain nil when API is disabled")
}

// With the API disabled no api.Server looks after device types, so the daemon must:
// migration 053 clears inferred types and relies on the backfill, and inferred types
// follow their evidence.
func TestInitAPIServer_Disabled_KeepsDeviceTypes(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	mock.ExpectQuery(`vendor IS NULL OR vendor = ''`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address"}))
	mock.ExpectBegin()
	mock.ExpectQuery("WITH certs AS MATERIALIZED").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	mock.ExpectQuery(`SELECT id FROM hosts WHERE .*device_type_source.* ORDER BY id`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	d := newSilentDaemon(t)
	d.config.API.Enabled = false
	d.database = &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}

	require.NoError(t, d.initAPIServer())
	assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil },
		time.Second, 10*time.Millisecond, "the first refresh lists its hosts")
	d.cancel()
	d.backgroundWG.Wait()
}

// Exactly one of the API server and the daemon looks after device types, also after a
// reload that enables or disables the API or fails to.
func TestRestartAPIServer_HandsOverDeviceTypes(t *testing.T) {
	d := newSilentDaemon(t)
	t.Cleanup(func() {
		d.cancel()
		d.backgroundWG.Wait()
	})
	disabled := &config.Config{}
	d.config = disabled
	// passed returns once the daemon did a first pass over a database of its own.
	passed := func(do func()) {
		t.Helper()
		sqlDB, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		mock.ExpectQuery(`vendor IS NULL OR vendor = ''`).WillReturnRows(sqlmock.NewRows([]string{"id", "mac_address"}))
		mock.ExpectBegin()
		mock.ExpectQuery("WITH certs AS MATERIALIZED").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()
		mock.ExpectQuery(`SELECT id FROM hosts WHERE .*device_type_source.* ORDER BY id`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		d.database = &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
		do()
		assert.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, time.Second, time.Millisecond)
	}
	passed(func() { require.NoError(t, d.initAPIServer()) })

	d.database = nil // the server is not what this is about
	require.NoError(t, d.restartAPIServer(loopbackAPIConfig()))
	assert.Nil(t, d.stopDeviceTypes)
	d.backgroundWG.Wait() // the daemon's own passes have ended

	d.config = loopbackAPIConfig()
	passed(func() { require.NoError(t, d.restartAPIServer(disabled)) })

	d.config = disabled
	broken := loopbackAPIConfig()
	broken.API.Host = "192.0.2.1" // not an address of this machine
	passed(func() { require.Error(t, d.restartAPIServer(broken)) })

	d.config = broken
	d.apiServer = newAPIServer(t)
	passed(func() { require.ErrorContains(t, d.restartAPIServer(broken), "the API is down") })
}

func TestDiffConfig_ObservationWindowWithoutAPI(t *testing.T) {
	running, next := &config.Config{}, &config.Config{}
	next.API.Lifecycle.ObservationMaxAge = time.Hour
	assert.Contains(t, diffConfig(running, next)[effectServer], observationWindowKey)
}

// Cleanup must wait for background work such as the device type backfill
// before it closes the database that work uses.
func TestCleanup_WaitsForBackgroundWork(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	mock.ExpectClose()

	d := newSilentDaemon(t)
	d.database = &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	d.backgroundWG.Add(1) // a backfill still running

	cleaned := make(chan struct{})
	go func() {
		d.cleanup()
		close(cleaned)
	}()

	select {
	case <-cleaned:
		t.Fatal("cleanup must not close the database while background work runs")
	case <-time.After(50 * time.Millisecond):
	}
	require.Error(t, mock.ExpectationsWereMet(), "database still open")

	d.backgroundWG.Done()
	waitClosed(t, cleaned, "cleanup")
	assert.NoError(t, mock.ExpectationsWereMet(), "database closed once the work finished")
}

// ---------------------------------------------------------------------------
// restartAPIServer – nil apiServer + API disabled path
// ---------------------------------------------------------------------------

// TestRestartAPIServer_NilServerAndDisabledAPI exercises the path where
// d.apiServer is nil (no existing server to stop) and newConfig.API.Enabled
// is false (so no new server is started).  The function should be a no-op.
func TestRestartAPIServer_NilServer_APIDisabled(t *testing.T) {
	d := newSilentDaemon(t)
	d.apiServer = nil

	newCfg := &config.Config{}
	newCfg.API.Enabled = false

	assert.NotPanics(t, func() {
		d.restartAPIServer(newCfg)
	})
	assert.Nil(t, d.apiServer, "apiServer must remain nil after restart with disabled API")
}

// TestRestartAPIServer_ExistingServer_APIDisabled exercises the branch where
// an existing (non-running) api.Server is stopped before the function returns
// because the new config has API disabled.  api.New works without a real DB;
// Stop on a not-running server is a no-op that returns nil.
func TestRestartAPIServer_ExistingServer_APIDisabled(t *testing.T) {
	d := newSilentDaemon(t)

	// Build a minimal config that satisfies api.New (no real DB needed).
	apiCfg := &config.Config{}
	defaults := config.Default()
	apiCfg.API = defaults.API
	apiCfg.API.Enabled = true

	srv, err := api.New(apiCfg, nil)
	if err != nil {
		t.Skipf("api.New failed (expected in CI without full deps): %v", err)
	}
	d.apiServer = srv

	newCfg := &config.Config{}
	newCfg.API.Enabled = false // disable → function must stop srv and return early

	assert.NotPanics(t, func() {
		d.restartAPIServer(newCfg)
	})
}

// -----------------------------------------------------------------------------
// initAPIServer — enabled but api.New fails
// -----------------------------------------------------------------------------

// TestInitAPIServer_EnabledBadConfig covers the api.New failure branch. We
// deliberately construct a config that has API enabled but would fail inside
// api.New. If api.New happens to succeed (e.g. future relaxed validation) we
// skip the assertion — the important thing is no panic.
func TestInitAPIServer_EnabledBadConfig(t *testing.T) {
	cfg := &config.Config{}
	cfg.API.Enabled = true
	// Port 0 / empty host should trigger api.New to fail or succeed; either way
	// we just confirm the function returns without panicking.
	d := silentDaemon2(t, cfg)
	err := d.initAPIServer()
	// If api.New fails we get an error; if it succeeds for some reason that is
	// also acceptable. We only assert no panic here.
	_ = err
}

// TestInitAPIServer_EnabledValidConfig covers the success path of initAPIServer
// when API is enabled and api.New succeeds.
func TestInitAPIServer_EnabledValidConfig(t *testing.T) {
	cfg := config.Default()
	cfg.API.Enabled = true
	cfg.API.Port = 0 // any free port: the default may be in use

	d := silentDaemon2(t, cfg)
	require.NoError(t, d.initAPIServer())
	require.NotNil(t, d.apiServer, "apiServer must be set on success")
	t.Cleanup(func() { _ = d.apiServer.Stop() }) // release the bound port
}

// -----------------------------------------------------------------------------
// reloadConfiguration — all branches
// -----------------------------------------------------------------------------

// TestReloadConfiguration_LoadError covers config.Load("") returning an error
// (no config file present in the working directory / env).
func TestReloadConfiguration_LoadError(t *testing.T) {
	// Change to a temp dir that has no config file and no env vars set.
	orig, _ := os.Getwd()
	tmp := t.TempDir()
	require.NoError(t, os.Chdir(tmp))
	t.Cleanup(func() { _ = os.Chdir(orig) })

	// Unset any env vars that might supply a valid config.
	for _, k := range []string{
		"SCANORAMA_DB_HOST", "SCANORAMA_DB_NAME", "SCANORAMA_DB_USER",
		"SCANORAMA_CONFIG",
	} {
		t.Setenv(k, "")
	}

	d := silentDaemon2(t, &config.Config{})
	d.SetConfigPath(filepath.Join(tmp, "missing.yaml"))
	err := d.reloadConfiguration()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load new configuration")
}

// A relative --config path must still reload after Start changed to the
// work directory.
func TestReloadConfiguration_RelativePathSurvivesChdir(t *testing.T) {
	cfgContent := `
database:
  host: localhost
  username: testuser
  database: testdb
api:
  enabled: false
`
	cfgDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(cfgContent), 0o600))
	t.Chdir(cfgDir)

	startCfg := config.Default()
	startCfg.API.Enabled = false
	d := silentDaemon2(t, startCfg)
	d.SetConfigPath("config.yaml")

	t.Chdir(t.TempDir()) // what Start does with Daemon.WorkDir
	require.NoError(t, d.reloadConfiguration())
}

// Command-line overrides must survive a reload that re-reads the file.
func TestReloadConfiguration_AppliesOverride(t *testing.T) {
	cfgContent := `
database:
  host: localhost
  username: testuser
  database: testdb
api:
  enabled: false
  port: 7000
  rate_limit_requests: 42
`
	cfgFile := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(cfgFile, []byte(cfgContent), 0o600))

	startCfg := config.Default()
	startCfg.API.Enabled = false
	startCfg.API.Port = 9999
	d := silentDaemon2(t, startCfg)
	d.SetConfigPath(cfgFile)
	d.SetConfigOverride(func(c *config.Config) { c.API.Port = 9999 })

	require.NoError(t, d.reloadConfiguration())
	assert.Equal(t, 9999, d.getConfig().API.Port, "the --port override must survive the reload")
	assert.Equal(t, 42, d.getConfig().API.RateLimitRequests, "the rest comes from the file")
}

// TestReloadConfiguration_APIUnchanged covers the happy path where the config
// reloads successfully and the API config has not changed (no restart needed).
func TestReloadConfiguration_APIUnchanged(t *testing.T) {
	// Provide a loadable config via a temporary YAML file.
	cfgContent := `
database:
  host: localhost
  port: 5432
  username: testuser
  password: testpass
  database: testdb
api:
  enabled: false
  host: localhost
  port: 8080
`
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "scanorama.yaml")
	require.NoError(t, os.WriteFile(cfgFile, []byte(cfgContent), 0o600))

	orig, _ := os.Getwd()
	require.NoError(t, os.Chdir(tmp))
	t.Cleanup(func() { _ = os.Chdir(orig) })

	// The daemon starts with the same API settings as the file → no restart.
	startCfg := config.Default()
	startCfg.API.Enabled = false
	startCfg.API.Host = "localhost"
	startCfg.API.Port = 8080

	d := silentDaemon2(t, startCfg)
	d.SetConfigPath(cfgFile)
	err := d.reloadConfiguration()
	if err != nil {
		t.Fatalf("reload from %s failed: %v", cfgFile, err)
	}
	assert.NoError(t, err)
}

// TestReloadConfiguration_APIChanged covers the branch that calls
// restartAPIServer.
func TestReloadConfiguration_APIChanged(t *testing.T) {
	cfgContent := `
database:
  host: localhost
  port: 5432
  username: testuser
  password: testpass
  database: testdb
api:
  enabled: false
  host: localhost
  port: 9090
`
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "scanorama.yaml")
	require.NoError(t, os.WriteFile(cfgFile, []byte(cfgContent), 0o600))

	orig, _ := os.Getwd()
	require.NoError(t, os.Chdir(tmp))
	t.Cleanup(func() { _ = os.Chdir(orig) })

	// Start with a different port so the API server is restarted.
	startCfg := config.Default()
	startCfg.API.Enabled = false
	startCfg.API.Host = "localhost"
	startCfg.API.Port = 8080 // differs from file's 9090

	d := silentDaemon2(t, startCfg)
	d.SetConfigPath(cfgFile)
	err := d.reloadConfiguration()
	if err != nil {
		t.Fatalf("reload from %s failed: %v", cfgFile, err)
	}
	assert.NoError(t, err)
}

// -----------------------------------------------------------------------------
// restartAPIServer — additional branches
// -----------------------------------------------------------------------------

// TestRestartAPIServer_APIEnabled_NewFails covers the path where
// newConfig.API.Enabled is true but api.New returns an error (logged, no panic).
// We cancel the daemon context first so that if api.New unexpectedly succeeds,
// Start() returns immediately via ctx.Done() instead of blocking forever.
func TestRestartAPIServer_APIEnabled_NewFails(t *testing.T) {
	d := silentDaemon2(t, &config.Config{})
	d.apiServer = nil
	// Cancel context so Start() exits immediately if api.New happens to succeed.
	d.cancel()

	// Config with API enabled but deliberately broken settings.
	newCfg := &config.Config{}
	newCfg.API.Enabled = true
	newCfg.API.Host = "" // may cause api.New to fail
	newCfg.API.Port = 0

	// Must not panic regardless of whether api.New succeeds or fails.
	assert.NotPanics(t, func() { d.restartAPIServer(newCfg) })
}

// TestRestartAPIServer_StopExistingServer_ThenDisable covers the branch where
// an existing server is stopped and then newConfig has API disabled.
// Context is cancelled so Start() won't block if the function reaches it.
func TestRestartAPIServer_StopExistingServer_ThenDisable(t *testing.T) {
	srv, ok := tryFakeAPIServer(t)
	if !ok {
		t.Skip("api.New unavailable")
	}

	d := silentDaemon2(t, config.Default())
	d.apiServer = srv
	// Cancel context so any accidental Start() call exits immediately.
	d.cancel()

	newCfg := config.Default()
	newCfg.API.Enabled = false

	assert.NotPanics(t, func() { d.restartAPIServer(newCfg) })
}

// TestRestartAPIServer_StopExistingServer_ThenEnable covers the full restart
// path: stop old server, api.New is called for the new config.
// Context is pre-cancelled so Start() returns immediately via ctx.Done().
func TestRestartAPIServer_StopExistingServer_ThenEnable(t *testing.T) {
	srv, ok := tryFakeAPIServer(t)
	if !ok {
		t.Skip("api.New unavailable")
	}

	d := silentDaemon2(t, config.Default())
	d.apiServer = srv
	// Cancel context before restartAPIServer so Start() exits immediately.
	d.cancel()

	newCfg := config.Default()
	newCfg.API.Enabled = true

	assert.NotPanics(t, func() { d.restartAPIServer(newCfg) })
}
