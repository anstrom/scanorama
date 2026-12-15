package db

import (
	"context"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapeLike(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"web", "web"},
		{"%", `\%`},
		{"_", `\_`},
		{`a\b`, `a\\b`},
		{`50%_off\`, `50\%\_off\\`},
		{"", ""},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, EscapeLike(tt.in), "EscapeLike(%q)", tt.in)
	}
}

func TestSearchPatternsEscapeWildcards(t *testing.T) {
	t.Run("host search", func(t *testing.T) {
		_, args := buildHostFilters(&HostFilters{Search: "%"})
		assert.Equal(t, []interface{}{`%\%%`}, args)
	})

	t.Run("host vendor", func(t *testing.T) {
		_, args := buildHostFilters(&HostFilters{Vendor: "a_b"})
		assert.Equal(t, []interface{}{`%a\_b%`}, args)
	})

	t.Run("filter expression contains", func(t *testing.T) {
		expr := &FilterExpr{Field: "hostname", Cmp: "contains", Value: "web_"}
		_, args, err := TranslateFilterExpr(expr, 1)
		require.NoError(t, err)
		assert.Equal(t, []interface{}{`%web\_%`}, args)
	})

	t.Run("port definition search", func(t *testing.T) {
		_, args := buildPortFilterClause(PortFilters{Search: "%"})
		assert.Equal(t, []interface{}{`%\%%`, `%\%%`, "%"}, args)
	})

	t.Run("network search", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectQuery(exactSQL(wantSearchNetworksSQL)).WithArgs(`%\_%`, 5).
			WillReturnRows(sqlmock.NewRows(networkCols))
		_, err := NewNetworkRepository(database).SearchNetworks(context.Background(), "_", 5)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
