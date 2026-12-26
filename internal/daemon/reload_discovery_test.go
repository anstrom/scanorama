package daemon

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

// exclusionDB is a database that only stores exclusions, and only while it is
// reachable. Everything else a running server asks fails. Unlike sqlmock it can
// be changed while the server uses it.
type exclusionDB struct {
	mu        sync.Mutex
	reachable bool
	pending   []string // of the open transaction
	stored    []string
}

var errUnreachable = errors.New("database unreachable")

func (e *exclusionDB) Connect(context.Context) (driver.Conn, error) { return exclusionConn{e}, nil }
func (e *exclusionDB) Driver() driver.Driver                        { return nil }

func (e *exclusionDB) open() *db.DB { return &db.DB{DB: sqlx.NewDb(sql.OpenDB(e), "postgres")} }

func (e *exclusionDB) setReachable(reachable bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.reachable = reachable
}

// takeStored returns the CIDRs stored since the last call.
func (e *exclusionDB) takeStored() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	stored := e.stored
	e.stored = nil
	return stored
}

type exclusionConn struct{ *exclusionDB }

func (exclusionConn) Prepare(string) (driver.Stmt, error) { return nil, errUnreachable }
func (exclusionConn) Close() error                        { return nil }

func (c exclusionConn) Begin() (driver.Tx, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = nil
	return c, nil
}

func (c exclusionConn) Commit() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stored = append(c.stored, c.pending...)
	return nil
}

func (exclusionConn) Rollback() error { return nil }

func (c exclusionConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.reachable || !strings.Contains(query, "INSERT INTO network_exclusions") {
		return nil, errUnreachable
	}
	c.pending = append(c.pending, fmt.Sprint(args[1].Value))
	return driver.RowsAffected(1), nil
}

const exclusionConfig = "discovery:\n  global_exclusions: [192.0.2.1]\n"

// newDiscoveryDaemon returns a daemon whose server runs on exclusionConfig and
// has stored it.
func newDiscoveryDaemon(t *testing.T) (d *Daemon, store *exclusionDB, logged *logBuffer, path string) {
	t.Helper()
	d, logged, path = newReloadDaemon(t, "api:\n  enabled: false\n"+exclusionConfig)
	store = &exclusionDB{reachable: true}
	d.database = store.open()

	// The section is not stored while the API is off; turning it on does.
	writeConfigBody(t, path, exclusionConfig)
	require.NoError(t, d.reloadConfiguration())
	require.Equal(t, []string{"192.0.2.1/32"}, store.takeStored())
	logged.Reset()
	return d, store, logged, path
}

// An unrelated change does not store the section again: it must work without
// the database, and must not bring back an exclusion deleted since.
func TestReload_UnrelatedChange_DoesNotStoreDiscoveryAgain(t *testing.T) {
	d, store, logged, path := newDiscoveryDaemon(t)
	first := d.getAPIServer()

	writeConfigBody(t, path, exclusionConfig+"scanning:\n  worker_pool_size: 3\n")
	require.NoError(t, d.reloadConfiguration())
	assert.NotSame(t, first, d.getAPIServer())
	assert.Empty(t, store.takeStored())

	store.setReachable(false)
	writeConfigBody(t, path, exclusionConfig+"scanning:\n  worker_pool_size: 4\n")
	require.NoError(t, d.reloadConfiguration())
	assert.False(t, d.apiServerDown())
	assert.Contains(t, logged.String(), "applied: scanning.worker_pool_size\n")
}

// When a changed section cannot be stored, the API is back on the previous
// configuration, and the next reload tries again.
func TestReload_DiscoveryNotStored_RestoresServer(t *testing.T) {
	d, store, _, path := newDiscoveryDaemon(t)
	prev := d.getConfig()

	store.setReachable(false)
	writeConfigBody(t, path, "discovery:\n  global_exclusions: [192.0.2.1, 192.0.2.2]\n")
	err := d.reloadConfiguration()
	require.ErrorContains(t, err, "discovery.global_exclusions")
	require.ErrorContains(t, err, "previous configuration kept")
	assert.NotContains(t, err.Error(), "the API is down")
	assert.False(t, d.apiServerDown())
	assert.Same(t, prev, d.getConfig())

	store.setReachable(true)
	require.NoError(t, d.reloadConfiguration())
	assert.Equal(t, []string{"192.0.2.1/32", "192.0.2.2/32"}, store.takeStored())
}

// A reload rejected because the new port is taken stores nothing.
func TestReload_PortInUse_StoresNoDiscovery(t *testing.T) {
	d, store, _, path := newDiscoveryDaemon(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })

	d.SetConfigOverride(func(c *config.Config) {
		c.API.Host, c.API.Port = "127.0.0.1", taken.Addr().(*net.TCPAddr).Port
	})
	writeConfigBody(t, path, "discovery:\n  global_exclusions: [192.0.2.2]\n")
	require.ErrorContains(t, d.reloadConfiguration(), "previous configuration kept")

	assert.Empty(t, store.takeStored())
	assert.False(t, d.apiServerDown())
}

// The daemon does not start when the exclusions cannot be stored.
func TestInitAPIServer_DiscoveryNotStored(t *testing.T) {
	d := newTestDaemon(t)
	d.config = loopbackAPIConfig()
	d.config.Discovery.GlobalExclusions = []string{"192.0.2.1"}
	store := &exclusionDB{}
	d.database = store.open()
	t.Cleanup(d.cleanup)

	require.ErrorContains(t, d.initAPIServer(), "discovery.global_exclusions")
	assert.Nil(t, d.getAPIServer())

	store.setReachable(true)
	require.NoError(t, d.initAPIServer())
	assert.Equal(t, []string{"192.0.2.1/32"}, store.takeStored())
}

// Settings of a listed network that have no effect, or none once the network is
// registered, neither rebuild the server nor count as applied.
func TestReload_MinorNetworkSettings_AreNotApplied(t *testing.T) {
	const network = "discovery:\n  networks:\n    - {name: lan, cidr: 192.0.2.0/24%s}\n"
	d, logged, path := newReloadDaemon(t, fmt.Sprintf(network, ""))
	first := d.getAPIServer()
	reload := func(settings string) string {
		logged.Reset()
		writeConfigBody(t, path, fmt.Sprintf(network, settings))
		require.NoError(t, d.reloadConfiguration())
		return logged.String()
	}

	got := reload(`, schedule: "0 2 * * *", ports: "22,80"`)
	assert.Contains(t, got, "have no effect on the daemon: discovery.networks[].schedule, discovery.networks[].ports\n")
	assert.NotContains(t, got, "applied")

	got = reload(`, schedule: "0 2 * * *", ports: "22,80", method: tcp, enabled: false, description: "off"`)
	assert.Contains(t, got, "only used when a network is first registered, change it in the web UI instead: "+
		"discovery.networks[].method, discovery.networks[].description, discovery.networks[].enabled\n")
	assert.NotContains(t, got, "applied")
	assert.Same(t, first, d.getAPIServer(), "running scans continue")

	// `exclusions: []` and a missing key mean the same, as do `enabled: true` and none.
	reload("")
	assert.Contains(t, reload(", enabled: true, exclusions: []"), "no settings changed")
	assert.Same(t, first, d.getAPIServer())

	// A new exclusion has to be stored. The settings next to it are still reported.
	got = reload(`, enabled: false, schedule: "0 3 * * *", exclusions: [192.0.2.1]`)
	assert.Contains(t, got, "applied: discovery.networks\n")
	assert.Contains(t, got, "no effect on the daemon: discovery.networks[].schedule\n")
	assert.Contains(t, got, "in the web UI instead: discovery.networks[].enabled\n")
	assert.NotSame(t, first, d.getAPIServer())
}

// A change that adds nothing neither stops running scans nor brings back an
// entry deleted in the web UI.
func TestReload_DiscoveryChangeAddsNothing_KeepsServer(t *testing.T) {
	for name, tt := range map[string]struct{ settings, want string }{
		"default method": {
			"  defaults: {method: tcp}\n",
			"only used when a network is first registered, change it in the web UI instead: " +
				"discovery.defaults.method\n",
		},
		"networks without auto_seed": {
			"  auto_seed: false\n  networks: [{name: lan, cidr: 192.0.2.0/24, exclusions: [192.0.2.9]}]\n",
			"no effect while discovery.auto_seed is off: discovery.networks\n",
		},
		"same exclusion written differently": {"  auto_seed: true\n", "no settings changed\n"},
	} {
		t.Run(name, func(t *testing.T) {
			d, store, logged, path := newDiscoveryDaemon(t)
			first := d.getAPIServer()

			body := "discovery:\n  global_exclusions: [192.0.2.1/32]\n" + tt.settings
			writeConfigBody(t, path, body)
			require.NoError(t, d.reloadConfiguration())

			assert.Same(t, first, d.getAPIServer())
			assert.Empty(t, store.takeStored())
			assert.Contains(t, logged.String(), tt.want)
		})
	}
}

// Changes made while the API is off are stored by the reload that enables it,
// in which the section itself does not change.
func TestReload_DiscoveryChangedWhileAPIOff_IsStoredWhenEnabled(t *testing.T) {
	d, store, logged, path := newDiscoveryDaemon(t)
	const off, changed = "api:\n  enabled: false\n", "discovery:\n  global_exclusions: [192.0.2.1, 192.0.2.2]\n"
	reload := func(body string) string {
		logged.Reset()
		writeConfigBody(t, path, body)
		require.NoError(t, d.reloadConfiguration())
		return logged.String()
	}

	assert.Contains(t, reload(off+exclusionConfig), "applied: api.enabled\n")
	got := reload(off + changed)
	assert.Contains(t, got, "takes effect when the API is enabled: discovery.global_exclusions\n")
	assert.NotContains(t, got, "applied")
	assert.Nil(t, d.getAPIServer())
	assert.Empty(t, store.takeStored())

	assert.Contains(t, reload(changed), "applied: api.enabled\n")
	assert.Equal(t, []string{"192.0.2.1/32", "192.0.2.2/32"}, store.takeStored())
}

// An entry removed from the file stays stored, and the log says so. A user may
// delete it then, so listing it again stores it again.
func TestReload_ExclusionRemovedAndListedAgain(t *testing.T) {
	d, store, logged, path := newDiscoveryDaemon(t)
	first := d.getAPIServer()

	writeConfigBody(t, path, "")
	require.NoError(t, d.reloadConfiguration())
	assert.Same(t, first, d.getAPIServer())
	assert.Contains(t, logged.String(), "stay in the database, delete them in the web UI or with the CLI: "+
		"discovery.global_exclusions\n")
	assert.NotContains(t, logged.String(), "applied")

	writeConfigBody(t, path, exclusionConfig)
	require.NoError(t, d.reloadConfiguration())
	assert.Equal(t, []string{"192.0.2.1/32"}, store.takeStored())
}

// Every setting of the section, in each state of auto_seed and api.enabled.
// Only a change that adds a network or an exclusion rebuilds the server.
func TestDiffConfig_Discovery(t *testing.T) {
	const kept, unseeded, registration = effectKept, effectUnseeded, effectRegistration
	lan := func(edit func(*config.NetworkConfig)) func(*config.DiscoveryConfig) {
		return func(c *config.DiscoveryConfig) { edit(&c.Networks[0]) }
	}
	disabled := false
	tests := []struct {
		name   string
		change func(*config.DiscoveryConfig)
		key    string
		seeded reloadEffect // with auto_seed on
		off    reloadEffect // with auto_seed off
	}{
		{"exclusion added", func(c *config.DiscoveryConfig) {
			c.GlobalExclusions = []string{"198.51.100.1", "198.51.100.2"}
		}, "discovery.global_exclusions", effectServer, effectServer},
		{"exclusion removed", func(c *config.DiscoveryConfig) { c.GlobalExclusions = nil },
			"discovery.global_exclusions", kept, kept},
		{"default method", func(c *config.DiscoveryConfig) { c.Defaults.Method = "arp" },
			"discovery.defaults.method", registration, registration},
		{"default timeout", func(c *config.DiscoveryConfig) { c.Defaults.Timeout = "9s" },
			"discovery.defaults.timeout", effectNone, effectNone},
		{"default schedule", func(c *config.DiscoveryConfig) { c.Defaults.Schedule = "0 1 * * *" },
			"discovery.defaults.schedule", effectNone, effectNone},
		{"default ports", func(c *config.DiscoveryConfig) { c.Defaults.Ports = "22" },
			"discovery.defaults.ports", effectNone, effectNone},
		{"network added", func(c *config.DiscoveryConfig) {
			c.Networks = append(c.Networks, config.NetworkConfig{Name: "dmz", CIDR: "203.0.113.0/24"})
		}, "discovery.networks", effectServer, unseeded},
		{"network removed", func(c *config.DiscoveryConfig) { c.Networks = nil }, "discovery.networks", kept, unseeded},
		{"network exclusion added", lan(func(n *config.NetworkConfig) {
			n.Exclusions = []string{"192.0.2.1", "192.0.2.2"}
		}), "discovery.networks", effectServer, unseeded},
		{"network exclusion removed", lan(func(n *config.NetworkConfig) { n.Exclusions = nil }),
			"discovery.networks", kept, unseeded},
		{"network CIDR", lan(func(n *config.NetworkConfig) { n.CIDR = "192.0.2.0/23" }),
			"discovery.networks[].cidr", registration, unseeded},
		{"network method", lan(func(n *config.NetworkConfig) { n.Method = "arp" }),
			"discovery.networks[].method", registration, unseeded},
		{"network description", lan(func(n *config.NetworkConfig) { n.Description = "x" }),
			"discovery.networks[].description", registration, unseeded},
		{"network enabled", lan(func(n *config.NetworkConfig) { n.Enabled = &disabled }),
			"discovery.networks[].enabled", registration, unseeded},
		{"network schedule", lan(func(n *config.NetworkConfig) { n.Schedule = "0 1 * * *" }),
			"discovery.networks[].schedule", effectNone, unseeded},
		{"network ports", lan(func(n *config.NetworkConfig) { n.Ports = "22" }),
			"discovery.networks[].ports", effectNone, unseeded},
		{"auto_seed", func(c *config.DiscoveryConfig) { c.AutoSeed = !c.AutoSeed },
			"discovery.auto_seed", effectApplied, effectServer},
	}
	newConfig := func(seed, apiEnabled bool) *config.Config {
		cfg := config.Default()
		cfg.API.Enabled = apiEnabled
		cfg.Discovery.AutoSeed = seed
		cfg.Discovery.GlobalExclusions = []string{"198.51.100.1"}
		cfg.Discovery.Networks = []config.NetworkConfig{
			{Name: "lan", CIDR: "192.0.2.0/24", Exclusions: []string{"192.0.2.1"}},
		}
		return cfg
	}
	for _, tt := range tests {
		for _, seed := range []bool{true, false} {
			for _, apiEnabled := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/auto_seed=%t/api=%t", tt.name, seed, apiEnabled), func(t *testing.T) {
					running, next := newConfig(seed, apiEnabled), newConfig(seed, apiEnabled)
					tt.change(&next.Discovery)

					effect, key := tt.seeded, tt.key
					if !seed {
						effect = tt.off
					}
					if effect == unseeded {
						key = "discovery.networks"
					}
					if !apiEnabled && (effect == effectServer || effect == effectApplied) {
						effect = effectAPIOff
					}
					assert.Equal(t, configChanges{effect: {key}}, diffConfig(running, next))
				})
			}
		}
	}
}

// Another way to write the same CIDR changes nothing. A new exclusion next to a
// changed CIDR still has to be stored.
func TestDiffConfig_NetworkCIDR(t *testing.T) {
	running, next := config.Default(), config.Default()
	running.Discovery.Networks = []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.1/24"}}
	next.Discovery.Networks = []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24"}}
	assert.Empty(t, diffConfig(running, next))

	next.Discovery.Networks = []config.NetworkConfig{
		{Name: "lan", CIDR: "198.51.100.0/24", Exclusions: []string{"198.51.100.2"}},
	}
	assert.Equal(t, configChanges{
		effectServer:       {"discovery.networks"},
		effectRegistration: {"discovery.networks[].cidr"},
	}, diffConfig(running, next))
}

// Networks listed while auto_seed was off are registered once it is on.
func TestDiffConfig_AutoSeedTurnedOnWithNewNetworks(t *testing.T) {
	running, next := config.Default(), config.Default()
	running.Discovery.AutoSeed = false
	next.Discovery.Networks = []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24"}}
	assert.Equal(t, configChanges{effectServer: {"discovery.auto_seed", "discovery.networks"}},
		diffConfig(running, next))

	next.Discovery.Networks = nil
	assert.Equal(t, configChanges{effectApplied: {"discovery.auto_seed"}}, diffConfig(running, next))
}

// A setting added to a listed network must be handled by addNetworkChanges, or
// a reload would not report it.
func TestAddNetworkChanges_CoversEverySetting(t *testing.T) {
	fields := reflect.TypeFor[config.NetworkConfig]()
	for i := range fields.NumField() {
		from := []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24"}}
		to := slices.Clone(from)
		switch field := reflect.ValueOf(&to[0]).Elem().Field(i); field.Kind() {
		case reflect.String:
			field.SetString("198.51.100.0/24") // valid for every string, also the CIDR
		case reflect.Slice:
			field.Set(reflect.ValueOf([]string{"192.0.2.1"}))
		case reflect.Pointer:
			field.Set(reflect.New(field.Type().Elem()))
		default:
			t.Fatalf("no test value for %s", fields.Field(i).Name)
		}
		c := configChanges{}
		c.addNetworkChanges(from, to)
		assert.NotEmpty(t, c, fields.Field(i).Name)
	}
}
