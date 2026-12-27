//go:build integration

package db

import (
	"context"
	"testing"
	"unicode"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// PostgreSQL and Go agree on every character a stored name can have.
func TestVisibleNamePattern_IsWhatNormalizeHostNameKeeps(t *testing.T) {
	database := connectTestDB(t)
	var got pq.Int64Array
	require.NoError(t, database.QueryRowContext(context.Background(), `
		SELECT array_agg(c ORDER BY c) FROM (
			SELECT generate_series(1, 55295) AS c UNION ALL SELECT generate_series(57344, 1114111)
		) chars WHERE NOT chr(c) ~ $1`, visibleNamePattern).Scan(&got))

	var want pq.Int64Array
	for r := rune(1); r <= unicode.MaxRune; r++ {
		if (r < 0xd800 || r > 0xdfff) && NormalizeHostName(string(r)) == "" {
			want = append(want, int64(r))
		}
	}
	assert.Equal(t, want, got)
}
