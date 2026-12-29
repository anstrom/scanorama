package daemon

import (
	"crypto/tls"
	"reflect"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
)

// reloadEffect says what a SIGHUP reload does with a changed setting.
type reloadEffect int

const (
	// effectRestart: read once at startup; the running value stays until the
	// process restarts.
	effectRestart reloadEffect = iota
	// effectServer: the API server is built from it, so a change rebuilds
	// the server.
	effectServer
	// effectNone: no daemon code reads it.
	effectNone
	// effectApplied: in effect at once, with nothing to rebuild.
	effectApplied
	// effectRegistration: only used when a listed network is first registered.
	effectRegistration
	// effectUnseeded: listed networks are not registered.
	effectUnseeded
	// effectKept: the file no longer lists an entry that stays stored.
	effectKept
	// effectAPIOff: like effectServer or effectApplied, once there is a server.
	effectAPIOff
)

// reloadMessages says what a reload did with the changed keys, in log order.
// logReloadResult reports effectApplied together with effectServer.
var reloadMessages = []struct {
	effect reloadEffect
	text   string
}{
	{effectServer, "Configuration reloaded, applied"},
	{effectAPIOff, "Configuration reloaded, takes effect when the API is enabled"},
	{effectRestart, "WARNING: not applied until the daemon is restarted"},
	{effectNone, "WARNING: changed settings that have no effect on the daemon"},
	{effectUnseeded, "WARNING: no effect while discovery.auto_seed is off"},
	{effectRegistration, "WARNING: only used when a network is first registered, change it in the web UI instead"},
	{effectKept, "WARNING: entries removed from the file stay in the database, " +
		"delete them in the web UI or with the CLI"},
}

// reloadEffects maps a config key, or a prefix of keys, to its effect. The
// longest match wins. TestReloadEffects_CoverEverySetting fails when a
// setting has no entry.
var reloadEffects = map[string]reloadEffect{
	"daemon.pid_file":         effectRestart,
	"daemon.work_dir":         effectRestart,
	"daemon.user":             effectRestart,
	"daemon.group":            effectRestart,
	"daemon.daemonize":        effectNone,
	"daemon.shutdown_timeout": effectRestart,

	"database": effectRestart,

	"scanning.worker_pool_size":       effectServer,
	"scanning.max_concurrent_targets": effectServer,
	"scanning.scan_mode":              effectServer,
	"scanning.nmap_min_version":       effectServer,

	"api":             effectServer,
	"api.tls.ca_file": effectNone, // rejected while TLS is enabled

	globalExclusionsKey:           effectServer, // these three: see discoveryChanges
	networksKey:                   effectServer,
	autoSeedKey:                   effectServer,
	"discovery.defaults.method":   effectRegistration,
	"discovery.defaults.timeout":  effectNone,
	"discovery.defaults.schedule": effectNone,
	"discovery.defaults.ports":    effectNone,

	"logging.level":  effectRestart,
	"logging.format": effectRestart,
	"logging.output": effectRestart,
}

// lookupReloadEffect returns the effect of key's longest match in
// reloadEffects. An unlisted key counts as needing a restart.
func lookupReloadEffect(key string) (effect reloadEffect, listed bool) {
	for {
		if effect, ok := reloadEffects[key]; ok {
			return effect, true
		}
		i := strings.LastIndexByte(key, '.')
		if i < 0 {
			return effectRestart, false
		}
		key = key[:i]
	}
}

// configChanges groups the changed config keys by what a reload does with
// them. It holds keys only: values can be secrets.
type configChanges map[reloadEffect][]string

// add notes key under effect when changed is true, once.
func (c configChanges) add(effect reloadEffect, key string, changed bool) {
	if changed && !slices.Contains(c[effect], key) {
		c[effect] = append(c[effect], key)
	}
}

// diffConfig returns the settings that differ between running and next.
func diffConfig(running, next *config.Config) configChanges {
	c := discoveryChanges(&running.Discovery, &next.Discovery)
	walkSettings(reflect.ValueOf(*running), reflect.ValueOf(*next), "", func(key string, a, b reflect.Value) {
		switch key {
		case globalExclusionsKey, networksKey, autoSeedKey:
			return // in c already
		}
		effect, _ := lookupReloadEffect(key)
		c.add(effect, key, !sameSetting(a, b))
	})
	if next.API.Enabled {
		return c
	}

	// Without the API there is no server to rebuild: only turning it off has
	// an effect now, and the observation window, which the daemon itself uses then
	// (see startDeviceTypes).
	waiting := slices.Concat(c[effectServer], c[effectApplied])
	delete(c, effectServer)
	delete(c, effectApplied)
	for _, key := range waiting {
		if key == apiEnabledKey || key == observationWindowKey {
			c.add(effectServer, key, true)
		} else {
			c.add(effectAPIOff, key, true)
		}
	}
	return c
}

const (
	apiEnabledKey        = "api.enabled"
	observationWindowKey = "api.lifecycle.observation_max_age"
)

// walkSettings calls visit for every setting in the config structs a and b,
// with its dotted YAML key.
func walkSettings(a, b reflect.Value, prefix string, visit func(key string, a, b reflect.Value)) {
	t := a.Type()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		key := prefix + name
		if a.Field(i).Kind() == reflect.Struct {
			walkSettings(a.Field(i), b.Field(i), key+".", visit)
			continue
		}
		visit(key, a.Field(i), b.Field(i))
	}
}

// sameSetting compares two values of one setting. A nil and an empty list
// are the same.
func sameSetting(a, b reflect.Value) bool {
	if k := a.Kind(); (k == reflect.Slice || k == reflect.Map) && a.Len() == 0 && b.Len() == 0 {
		return true
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

// applicableConfig returns next with every setting that needs a restart kept
// as it is in running. The API server is built from this config, so it never
// uses, for example, another database than the open connection pool, and the
// next reload still reports the pending settings.
func applicableConfig(running, next *config.Config) *config.Config {
	cfg := *next
	from, to := reflect.ValueOf(running).Elem(), reflect.ValueOf(&cfg).Elem()
	walkSettings(from, to, "", func(key string, a, b reflect.Value) {
		if effect, _ := lookupReloadEffect(key); effect == effectRestart {
			b.Set(a)
		}
	})
	return &cfg
}

// logReloadResult reports what a successful reload did with each changed
// setting.
func (d *Daemon) logReloadResult(c configChanges) {
	if len(c) == 0 {
		d.logger.Println("Configuration reloaded, no settings changed")
		return
	}
	for _, m := range reloadMessages {
		keys := c[m.effect]
		if m.effect == effectServer {
			keys = slices.Concat(keys, c[effectApplied])
		}
		if len(keys) > 0 {
			d.logger.Printf("%s: %s", m.text, strings.Join(keys, ", "))
		}
	}
}

// apiServerDown reports whether no API server is running or about to be
// launched: a failed reload could not bring the previous one back, or it
// stopped on its own.
func (d *Daemon) apiServerDown() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.apiServer == nil {
		return true
	}
	if d.apiRun == nil {
		return false // created, and launched once run begins
	}
	select {
	case <-d.apiRun.done:
		return true
	default:
		return false
	}
}

// checkServerConfig finds a problem that would keep the API server from being
// built from cfg, before the running server is stopped. Validation does not
// read the TLS certificate, and only checks that the OIDC client secret file
// exists. It returns the certificate for the new server, nil without TLS.
func (d *Daemon) checkServerConfig(cfg *config.Config) (*tls.Certificate, error) {
	if !cfg.API.Enabled {
		return nil, nil
	}
	var cert *tls.Certificate
	if cfg.API.TLS.Enabled {
		var err error
		if cert, err = cfg.API.TLS.LoadCertificate(); err != nil {
			return nil, err
		}
		if !d.apiServerDown() {
			if err := api.CheckReplacement(d.getAPIServer().Certificate(), cert); err != nil {
				return nil, err
			}
		}
	}
	if cfg.API.AuthEnabled && cfg.API.OIDC.Enabled {
		if _, err := cfg.API.OIDC.ResolveClientSecret(); err != nil {
			return nil, err
		}
	}
	return cert, nil
}

// reloadCertificate makes the running API server use the current contents of
// its certificate files, which can change without any setting changing.
func (d *Daemon) reloadCertificate() error {
	srv := d.getAPIServer()
	if srv == nil {
		return nil
	}
	changed, err := srv.ReloadCertificate()
	if err != nil {
		return err
	}
	if changed {
		d.logger.Println("TLS certificate reloaded")
	}
	return nil
}
