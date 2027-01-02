// Package scanning - post-scan hook for Smart Scan re-evaluation.
package scanning

import (
	"sync"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/google/uuid"
)

var (
	alertEvaluatorMu   sync.RWMutex
	alertEvaluatorFunc func()
)

// SetAlertEvaluator registers a callback to evaluate alerts after scan results
// are stored. Call once at application startup. Pass nil to clear.
func SetAlertEvaluator(fn func()) {
	alertEvaluatorMu.Lock()
	alertEvaluatorFunc = fn
	alertEvaluatorMu.Unlock()
}

func callAlertEvaluator() {
	alertEvaluatorMu.RLock()
	fn := alertEvaluatorFunc
	alertEvaluatorMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// postScanHookFn is the type for post-scan hook callbacks. scan is the scan
// job that stored the results; nil when there is none to follow up.
type postScanHookFn func(database *db.DB, hostIDs []uuid.UUID, scan *uuid.UUID)

var (
	postScanHookMu   sync.RWMutex
	postScanHookFunc postScanHookFn
)

// SetPostScanHook registers a callback to be called after scan results are
// stored and post-scan enrichment has finished. Call once at application
// startup. Pass nil to clear.
func SetPostScanHook(fn postScanHookFn) {
	postScanHookMu.Lock()
	postScanHookFunc = fn
	postScanHookMu.Unlock()
}

// callPostScanHook invokes the registered hook if one is set.
// Safe for concurrent use from multiple goroutines.
func callPostScanHook(database *db.DB, hostIDs []uuid.UUID, scan *uuid.UUID) {
	postScanHookMu.RLock()
	fn := postScanHookFunc
	postScanHookMu.RUnlock()
	if fn != nil {
		fn(database, hostIDs, scan)
	}
}

// NotifySmartRunFinished calls the inventory hook once the run's stages have ended.
func NotifySmartRunFinished(database *db.DB, host uuid.UUID) {
	callPostScanHook(database, []uuid.UUID{host}, nil)
}
