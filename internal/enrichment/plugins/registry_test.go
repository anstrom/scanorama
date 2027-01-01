package plugins

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

type unusedWriter struct{}

func (unusedWriter) WriteObservation(context.Context, probe.Observation) (bool, error) {
	panic("listing endpoints must not write")
}

func TestPrinterBeforeUnansweredUDP(t *testing.T) {
	// Normal identification scans include both listeners. An unanswered
	// UDP port must not spend the only attempt before a matching IPP probe.
	engine, err := New(unusedWriter{})
	require.NoError(t, err)
	require.Equal(t, []probe.Endpoint{
		{Protocol: "tcp", Port: 631},
		{Protocol: "udp", Port: 10001},
		{Protocol: "udp", Port: 9003},
	}, engine.Endpoints())
}
