package discovery

import (
	"log/slog"
	"sync"
)

// sweepHookFn is invoked asynchronously after a discovery sweep of a range
// has recorded its results, with the range swept.
type sweepHookFn func(cidr string)

var (
	sweepHookMu   sync.RWMutex
	sweepHookFunc sweepHookFn
)

// SetSweepHook registers a callback called after every discovery sweep of a
// range, whether or not it found new hosts: router ARP enrichment rereads
// the gateway each time. Call once at startup; pass nil to clear.
func SetSweepHook(fn sweepHookFn) {
	sweepHookMu.Lock()
	sweepHookFunc = fn
	sweepHookMu.Unlock()
}

// dispatchSweepHook runs the registered callback, if any, in its own
// goroutine so a slow hook never holds up discovery.
func dispatchSweepHook(cidr string) {
	if cidr == "" {
		return
	}
	sweepHookMu.RLock()
	fn := sweepHookFunc
	sweepHookMu.RUnlock()
	if fn == nil {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("panic in discovery sweep hook", "error", r)
			}
		}()
		fn(cidr)
	}()
}
