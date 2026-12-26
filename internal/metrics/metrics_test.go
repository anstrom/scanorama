package metrics

import (
	"testing"
)

// ── Registry construction ─────────────────────────────────────────────────────

func TestNewRegistry_ReturnsNonNil(t *testing.T) {
	r := NewRegistry()
	if r == nil {
		t.Fatal("NewRegistry() returned nil")
	}
}

func TestRegistry_IsEnabled_DefaultTrue(t *testing.T) {
	r := NewRegistry()
	if !r.IsEnabled() {
		t.Error("expected IsEnabled() to return true by default")
	}
}

func TestRegistry_SetEnabled_DoesNotPanic(t *testing.T) {
	// SetEnabled is an intentional no-op on the compatibility shim; verify it
	// accepts both values without panicking and that IsEnabled stays true.
	r := NewRegistry()
	r.SetEnabled(false)
	r.SetEnabled(true)
	if !r.IsEnabled() {
		t.Error("IsEnabled() should always return true on the no-op Registry")
	}
}

// ── No-op methods don't panic ─────────────────────────────────────────────────

func TestRegistry_Counter_DoesNotPanic(t *testing.T) {
	r := NewRegistry()
	r.Counter("test_counter", Labels{"env": "test"})
	r.Counter("test_counter", nil)
	r.Counter("", Labels{})
}

func TestRegistry_Gauge_DoesNotPanic(t *testing.T) {
	r := NewRegistry()
	r.Gauge("test_gauge", 42.0, Labels{"env": "test"})
	r.Gauge("test_gauge", 0, nil)
	r.Gauge("test_gauge", -1.5, Labels{})
}

func TestRegistry_Histogram_DoesNotPanic(t *testing.T) {
	r := NewRegistry()
	r.Histogram("test_histogram", 1.23, Labels{"env": "test"})
	r.Histogram("test_histogram", 0, nil)
	r.Histogram("", 99.9, Labels{})
}

func TestRegistry_Reset_DoesNotPanic(t *testing.T) {
	r := NewRegistry()
	r.Reset()
	r.Reset() // idempotent
}

// ── GetMetrics returns empty map, not nil ─────────────────────────────────────

func TestRegistry_GetMetrics_ReturnsEmptyMap(t *testing.T) {
	r := NewRegistry()
	m := r.GetMetrics()
	if m == nil {
		t.Fatal("GetMetrics() returned nil; expected empty map")
	}
	if len(m) != 0 {
		t.Errorf("expected empty map, got %d entries", len(m))
	}
}

func TestRegistry_GetMetrics_UnaffectedByOperations(t *testing.T) {
	r := NewRegistry()
	r.Counter("c", Labels{"k": "v"})
	r.Gauge("g", 1.0, nil)
	r.Histogram("h", 2.0, nil)

	m := r.GetMetrics()
	if len(m) != 0 {
		t.Errorf("no-op registry should always return empty map; got %d entries", len(m))
	}
}
