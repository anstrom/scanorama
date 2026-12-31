package enrichment

import (
	"context"
	"database/sql/driver"
	"slices"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
)

// permutations returns every order of names.
func permutations(names []string) [][]string {
	if len(names) <= 1 {
		return [][]string{slices.Clone(names)}
	}
	var all [][]string
	for i, first := range names {
		rest := slices.Delete(slices.Clone(names), i, i+1)
		for _, tail := range permutations(rest) {
			all = append(all, append([]string{first}, tail...))
		}
	}
	return all
}

func TestEnrichHost_PTRChoiceIgnoresAnswerOrder(t *testing.T) {
	tests := []struct {
		name    string
		answer  []string
		current string // hostname with source ptr, "" for none
		want    string
	}{
		{"first by name", []string{"c.example.com", "a.example.com", "b.example.com"}, "", "a.example.com"},
		{"case does not order", []string{"b.example.com", "A.example.com"}, "", "A.example.com"},
		{"names differing in case", []string{"a.example.com", "A.example.com"}, "", "A.example.com"},
		{"current name kept", []string{"c.example.com", "a.example.com", "b.example.com"},
			"c.example.com", "c.example.com"},
		{"current name gone", []string{"c.example.com", "b.example.com"}, "gone.example.com", "b.example.com"},
		{"two names give the hostname", []string{"nas.local", "a.example.com", "nas"}, "nas", "nas"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, answer := range permutations(tt.answer) {
				assert.Equal(t, tt.want, storedPTR(t, answer, tt.current), "answer %v", answer)
			}
		})
	}
}

// storedPTR enriches a host whose address answers with answer and returns the
// value of the PTR record written.
func storedPTR(t *testing.T, answer []string, current string) string {
	t.Helper()
	resolverDB, resolverMock := newMockDB(t)
	dnsDB, dnsMock := newMockDB(t)
	hostDB, hostMock := newMockDB(t)

	host := makeHost("192.0.2.1")
	if current != "" {
		source := db.HostnameSourcePTR
		host.Hostname, host.HostnameSource = &current, &source
	}

	noOpCacheExpect(resolverMock, true) // PTR
	noOpCacheExpect(resolverMock)       // A/AAAA
	kept := make([]string, 0, len(answer))
	for _, name := range answer {
		kept = append(kept, strings.TrimSuffix(name, "."))
	}
	expectRetainedPTR(hostMock, kept...)
	hostMock.ExpectExec("UPDATE hosts SET hostname = ").WillReturnResult(sqlmock.NewResult(0, 1))

	var stored string
	dnsMock.ExpectBegin()
	expectAddressHeld(dnsMock)
	dnsMock.ExpectExec("DELETE FROM host_dns_records").WillReturnResult(sqlmock.NewResult(0, 0))
	dnsMock.ExpectExec("INSERT INTO host_dns_records").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), "PTR", captureString{&stored}, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	dnsMock.ExpectCommit()

	given := slices.Clone(answer)
	resolver := internaldns.New(resolverDB,
		internaldns.WithLookupAddrFn(func(context.Context, string) ([]string, error) { return given, nil }),
		internaldns.WithLookupHostFn(func(context.Context, string) ([]string, error) {
			return nil, internaldns.ErrNoRecords
		}),
	)
	enricher := NewDNSEnricher(resolver, db.NewDNSRepository(dnsDB), db.NewHostRepository(hostDB)).
		WithNetResolver(&fakeNetResolver{})

	require.NoError(t, enricher.EnrichHost(context.Background(), host))
	require.NoError(t, dnsMock.ExpectationsWereMet())
	require.NoError(t, hostMock.ExpectationsWereMet())
	return stored
}

// captureString matches any string argument and keeps it.
type captureString struct{ to *string }

func (c captureString) Match(v driver.Value) bool {
	s, ok := v.(string)
	*c.to = s
	return ok
}
