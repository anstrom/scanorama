package db

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFilterExpr_SmartGap(t *testing.T) {
	for _, gap := range smartGapValues {
		for _, cmp := range []string{"is", "is_not"} {
			expr, err := ParseFilterExpr([]byte(`{"field":"smart_gap","cmp":"` + cmp + `","value":"` + gap + `"}`))
			require.NoError(t, err)
			sql, _, err := TranslateFilterExpr(expr, 1)
			require.NoError(t, err)
			assert.Equal(t, "FALSE", sql)
			expr.gapIDs = []uuid.UUID{uuid.New()}
			sql, args, err := TranslateFilterExpr(expr, 1)
			require.NoError(t, err)
			assert.Contains(t, sql, "h.id = ANY($1::uuid[])")
			assert.Equal(t, cmp == "is_not", strings.HasPrefix(sql, "NOT"))
			assert.Equal(t, []any{pq.Array(expr.gapIDs)}, args)
		}
	}
	for data, want := range map[string]string{
		`{"field":"smart_gap","cmp":"is","value":"well_known"}`: "unknown smart_gap value",
		`{"field":"smart_gap","cmp":"gt","value":"no_os_info"}`: "use is or is_not",
	} {
		_, err := ParseFilterExpr([]byte(data))
		assert.ErrorContains(t, err, want)
	}
}

func TestFilterExpr_HostID(t *testing.T) {
	first, second := uuid.New(), uuid.New()
	value := first.String() + "," + second.String()

	sql, args, err := TranslateFilterExpr(&FilterExpr{Field: "host_id", Cmp: "is", Value: value}, 3)
	require.NoError(t, err)
	assert.Equal(t, "h.id = ANY($3::uuid[])", sql)
	assert.Equal(t, []any{pq.Array([]uuid.UUID{first, second})}, args)

	sql, _, err = TranslateFilterExpr(&FilterExpr{Field: "host_id", Cmp: "is_not", Value: value}, 1)
	require.NoError(t, err)
	assert.Equal(t, "NOT (h.id = ANY($1::uuid[]))", sql)

	for _, tt := range []struct{ cmp, value, want string }{
		{"is", "web-01", "is not a host ID"},
		{"is", value + ",", "is not a host ID"},
		{"contains", value, "use is or is_not"},
		{"is", strings.Repeat(first.String()+",", maxFilterHostIDs) + first.String(), "at most 100"},
	} {
		err := validateFilterExpr(&FilterExpr{Field: "host_id", Cmp: tt.cmp, Value: tt.value}, 0)
		assert.ErrorContains(t, err, tt.want)
	}
}
