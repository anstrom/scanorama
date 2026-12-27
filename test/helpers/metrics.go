package helpers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/metrics"
)

// MetricCount sums the counter values or histogram sample counts matching
// the given labels in the registry served at /metrics.
func MetricCount(t *testing.T, name string, match map[string]string) float64 {
	t.Helper()
	families, err := metrics.GetGlobalMetrics().GetRegistry().Gather()
	require.NoError(t, err)
	total := 0.0
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if !matchesLabels(labels, match) {
				continue
			}
			if histogram := metric.GetHistogram(); histogram != nil {
				total += float64(histogram.GetSampleCount())
			} else {
				total += metric.GetCounter().GetValue()
			}
		}
	}
	return total
}

func matchesLabels(labels, match map[string]string) bool {
	for key, value := range match {
		if got, ok := labels[key]; !ok || got != value {
			return false
		}
	}
	return true
}
