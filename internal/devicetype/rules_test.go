package devicetype

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/productrules"
)

func TestRulesVersion(t *testing.T) {
	baseline := RulesVersion()
	c := productrules.Builtin()
	assert.Equal(t, baseline, rulesVersion(c, engineRevision))
	assert.NotEqual(t, baseline, rulesVersion(c, engineRevision+1))
	c.Vendor[0], c.Vendor[1] = c.Vendor[1], c.Vendor[0]
	assert.NotEqual(t, baseline, rulesVersion(c, engineRevision))
	c = productrules.Builtin()
	c.Port["8291/tcp"][Router]++
	assert.NotEqual(t, baseline, rulesVersion(c, engineRevision))
	assert.Equal(t, baseline, rulesVersion(rules, engineRevision))
}
