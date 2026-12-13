// Package metrics now provides Prometheus-based metrics. The legacy in-memory
// registry is removed. This file retains minimal API types and no-op shims
// to keep existing call sites compiling while Prometheus is the source of truth.
package metrics

import "time"

// MetricType and Metric kept for compatibility with existing interfaces/tests.
type MetricType string

const (
	TypeCounter   MetricType = "counter"
	TypeGauge     MetricType = "gauge"
	TypeHistogram MetricType = "histogram"
)

type Labels map[string]string

type Metric struct {
	Name      string
	Type      MetricType
	Value     float64
	Labels    Labels
	Timestamp time.Time
}

// Registry is a no-op adapter kept for compatibility with existing call sites.
type Registry struct{}

func NewRegistry() *Registry                                            { return &Registry{} }
func (r *Registry) SetEnabled(enabled bool)                             {}
func (r *Registry) IsEnabled() bool                                     { return true }
func (r *Registry) Counter(name string, labels Labels)                  {}
func (r *Registry) Gauge(name string, value float64, labels Labels)     {}
func (r *Registry) Histogram(name string, value float64, labels Labels) {}
func (r *Registry) GetMetrics() map[string]*Metric                      { return map[string]*Metric{} }
func (r *Registry) Reset()                                              {}

// Legacy label keys kept for compatibility.
const (
	LabelScanType  = "scan_type"
	LabelNetwork   = "network"
	LabelMethod    = "method"
	LabelStatus    = "status"
	LabelOperation = "operation"
)
