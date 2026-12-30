package ubiquiti

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func TestTrigger(t *testing.T) {
	p := Plugin()
	for _, state := range []probe.State{probe.Open, probe.OpenOrFiltered} {
		e := probe.Evidence{State: state, ModelAnswered: true}
		assert.False(t, p.Trigger(e), "answered model on a silent port")
		e.ReplyAge = map[string]time.Duration{p.ID: 7 * 24 * time.Hour}
		assert.True(t, p.Trigger(e))
		e.ReplyAge[p.ID] -= time.Second
		assert.False(t, p.Trigger(e))
		e.ReplyAge[p.ID] = 90 * 24 * time.Hour
		assert.True(t, p.Trigger(e))
		e.ReplyAge[p.ID] += time.Second
		assert.False(t, p.Trigger(e))
		e.ModelAnswered = false
		assert.True(t, p.Trigger(e))
	}
	assert.False(t, p.Trigger(probe.Evidence{}))
}
