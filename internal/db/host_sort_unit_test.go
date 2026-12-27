package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHostOrderClause_ScoreAndLastPortScan(t *testing.T) {
	for _, tt := range []struct{ sortBy, order, want string }{
		{"knowledge_score", "asc", " ORDER BY h.knowledge_score ASC NULLS LAST, h.id"},
		{"knowledge_score", "desc", " ORDER BY h.knowledge_score DESC NULLS LAST, h.id"},
		// Never scanned is the oldest scan.
		{"last_port_scan", "asc", " ORDER BY h.last_port_scan_at ASC NULLS FIRST, h.id"},
		{"last_port_scan", "desc", " ORDER BY h.last_port_scan_at DESC NULLS LAST, h.id"},
	} {
		assert.Equal(t, tt.want, hostOrderClause(tt.sortBy, tt.order))
	}
}
