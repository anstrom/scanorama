package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHostPageOrder_ScoreAndLastPortScan(t *testing.T) {
	for _, tt := range []struct{ sortBy, order, column, suffix string }{
		{"knowledge_score", "asc", "h.knowledge_score", " ASC NULLS LAST, h.id"},
		{"knowledge_score", "desc", "h.knowledge_score", " DESC NULLS LAST, h.id"},
		// Never scanned is the oldest scan.
		{"last_port_scan", "asc", "h.last_port_scan_at", " ASC NULLS FIRST, h.id"},
		{"last_port_scan", "desc", "h.last_port_scan_at", " DESC NULLS LAST, h.id"},
	} {
		_, column, _ := hostPageSort(tt.sortBy, "")
		assert.Equal(t, tt.column, column)
		assert.Equal(t, " ORDER BY sort_value"+tt.suffix, hostPageOrder(tt.sortBy, tt.order))
	}
}
