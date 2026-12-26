package daemon

import (
	"crypto/tls"
	"reflect"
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
)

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

	"scanning.worker_pool_size":         effectServer,
	"scanning.max_concurrent_targets":   effectServer,
	"scanning.scan_mode":                effectServer,
	"scanning.nmap_min_version":         effectServer,
	"scanning.default_interval":         effectNone,
	"scanning.max_scan_timeout":         effectNone,
	"scanning.default_ports":            effectNone,
	"scanning.enable_service_detection": effectNone,
	"scanning.enable_os_detection":      effectNone,
	"scanning.retry":                    effectNone,
	"scanning.rate_limit":               effectNone,
	"scanning.snmp_community":           effectNone,

	"api":                  effectServer,
	"api.tls.ca_file":      effectNone, // rejected while TLS is enabled
	"api.request_timeout":  effectNone,
	"api.max_request_size": effectNone,

	"discovery": effectNone,

	"logging.level":           effectRestart,
	"logging.format":          effectRestart,
	"logging.output":          effectRestart,
	"logging.rotation":        effectNone,
	"logging.structured":      effectNone,
	"logging.request_logging": effectNone,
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
type configChanges struct {
	server  []string
	restart []string
	unused  []string
}

// diffConfig returns the settings that differ between running and next.
func diffConfig(running, next *config.Config) configChanges {
	var c configChanges
	walkSettings(reflect.ValueOf(*running), reflect.ValueOf(*next), "", func(key string, a, b reflect.Value) {
		if sameSetting(a, b) {
			return
		}
		switch effect, _ := lookupReloadEffect(key); effect {
		case effectServer:
			c.server = append(c.server, key)
		case effectNone:
			c.unused = append(c.unused, key)
		default:
			c.restart = append(c.restart, key)
		}
	})
	return c
}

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
func (d *Daemon) logReloadResult(c *configChanges) {
	if len(c.server) > 0 {
		d.logger.Printf("Configuration reloaded, applied: %s", strings.Join(c.server, ", "))
	}
	if len(c.restart) > 0 {
		d.logger.Printf("WARNING: not applied until the daemon is restarted: %s", strings.Join(c.restart, ", "))
	}
	if len(c.unused) > 0 {
		d.logger.Printf("WARNING: changed settings that have no effect on the daemon: %s", strings.Join(c.unused, ", "))
	}
	if len(c.server)+len(c.restart)+len(c.unused) == 0 {
		d.logger.Println("Configuration reloaded, no settings changed")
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
