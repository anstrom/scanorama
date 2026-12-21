package discovery

import (
	"log/slog"
	"net"
	"sync"

	"github.com/anstrom/scanorama/internal/db"
)

// postDiscoveryHookFn is invoked asynchronously after a discovery sweep stores
// newly discovered hosts, receiving their IP addresses.
type postDiscoveryHookFn func(database *db.DB, newHostIPs []net.IP)

var (
	postDiscoveryHookMu   sync.RWMutex
	postDiscoveryHookFunc postDiscoveryHookFn
)

// SetPostDiscoveryHook registers a callback called after discovery persists
// newly seen hosts. Call once at startup; pass nil to clear.
func SetPostDiscoveryHook(fn postDiscoveryHookFn) {
	postDiscoveryHookMu.Lock()
	postDiscoveryHookFunc = fn
	postDiscoveryHookMu.Unlock()
}

// dispatchPostDiscoveryHook snapshots the registered callback and copies
// newHostIPs synchronously before launching the background goroutine, avoiding
// any race between checking registration and invoking the hook.
func dispatchPostDiscoveryHook(database *db.DB, newHostIPs []net.IP) {
	if len(newHostIPs) == 0 {
		return
	}
	postDiscoveryHookMu.RLock()
	fn := postDiscoveryHookFunc
	postDiscoveryHookMu.RUnlock()
	if fn == nil {
		return
	}

	copied := copyIPs(newHostIPs)
	go runPostDiscoveryHook(fn, database, copied)
}

func runPostDiscoveryHook(fn postDiscoveryHookFn, database *db.DB, ips []net.IP) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic in post-discovery hook", "error", r)
		}
	}()
	fn(database, ips)
}

func copyIPs(ips []net.IP) []net.IP {
	copied := make([]net.IP, len(ips))
	for i, ip := range ips {
		if ip != nil {
			dup := make(net.IP, len(ip))
			copy(dup, ip)
			copied[i] = dup
		}
	}
	return copied
}
