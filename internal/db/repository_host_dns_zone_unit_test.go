package db

import (
	"context"
	"fmt"
	"testing"
	"time"
	"unicode"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostSearchCondition_MatchesDNSZoneNames(t *testing.T) {
	where, args := buildHostFilters(&HostFilters{Status: "up", Search: "grafana"})

	require.Len(t, args, 2)
	assert.Equal(t, "%grafana%", args[1])
	assert.Contains(t, where, "host(h.ip_address) ILIKE $2 OR (h.hostname ILIKE $2")
	// A zone name matches through the address the host holds now, never
	// through the host the last sync stored.
	assert.Regexp(t, `EXISTS \(SELECT 1 FROM dns_zone_records r .*\s+WHERE r\.fqdn ILIKE \$2 AND `+
		`h\.ip_address = r\.resolved_ip\s+AND NOT h\.ip_vacated\s+AND \(z\.network_id IS NULL`, where)
	assert.NotContains(t, where, "r.host_id")
}

// Of the host's own DNS records only PTR ones name it.
func TestHostSearchCondition_MatchesPTRNames(t *testing.T) {
	where, _ := buildHostFilters(&HostFilters{Search: "nas"})

	assert.Regexp(t, `EXISTS \(SELECT 1 FROM host_dns_records p\s+`+
		`WHERE p\.host_id = h\.id AND p\.record_type = 'PTR' AND BTRIM\(p\.value, '[^']+'\) ILIKE \$1\)`, where)
}

func TestUnicodeSpace_IsWhatTrimSpaceRemoves(t *testing.T) {
	assert.ElementsMatch(t, unicodeSpaces(), []rune(unicodeSpace))
}

func unicodeSpaces() []rune {
	var spaces []rune
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if unicode.IsSpace(r) {
			spaces = append(spaces, r)
		}
	}
	return spaces
}

func TestHostSearchCondition_AloneStartsWhere(t *testing.T) {
	where, args := buildHostFilters(&HostFilters{Search: "nas"})

	require.Len(t, args, 1)
	assert.Regexp(t, `^WHERE \(host\(h\.ip_address\) ILIKE \$1`, where)
	assert.Contains(t, where, "r.fqdn ILIKE $1")
}

// The count query shares the WHERE clause, so a zone-name search counts the
// same hosts it lists.
func TestListHosts_SearchByDNSZoneNameInCountAndList(t *testing.T) {
	db, mock := newMockDB(t)
	expectKnowledgeBegin(mock)
	expectKnowledgeMembers(mock)
	mock.ExpectQuery(`FROM identity_observations o .*o.source IN`).
		WillReturnRows(sqlmock.NewRows([]string{"host_id"}))
	mock.ExpectQuery(`SELECT h.id FROM hosts h .*FROM identity_decisions`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM hosts h .*r\.fqdn ILIKE \$1`).
		WithArgs("%grafana.lab%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`r\.fqdn ILIKE \$1`).
		WithArgs("%grafana.lab%", sqlmock.AnyArg(), sqlmock.AnyArg(), 10, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	mock.ExpectRollback()

	hosts, total, err := NewHostRepository(db).ListHosts(
		context.Background(), &HostFilters{Search: "grafana.lab"}, 0, 10)

	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, hosts)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAttachDNSZoneNames(t *testing.T) {
	h1 := &Host{ID: uuid.New()}
	h2 := &Host{ID: uuid.New()}
	seen := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("loads every host's names in one query", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery(`FROM dns_zone_records r\s+JOIN dns_zones z .*h\.id = ANY.*` +
			`record_type IN \('A', 'AAAA', 'CNAME'\)`).
			WithArgs(sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "fqdn", "record_type", "zone_name", "last_seen"}).
				AddRow(h1.ID, "grafana.lab.local", "CNAME", "lab.local", seen).
				AddRow(h1.ID, "k8s-node-1.lab.local", "A", "lab.local", seen).
				AddRow(uuid.New(), "stray.lab.local", "A", "lab.local", seen))

		err := attachDNSZoneNames(context.Background(), db, indexHosts([]*Host{h1, h2}))

		require.NoError(t, err)
		assert.Equal(t, []HostDNSZoneName{
			{FQDN: "grafana.lab.local", RecordType: "CNAME", ZoneName: "lab.local", LastSeen: seen},
			{FQDN: "k8s-node-1.lab.local", RecordType: "A", ZoneName: "lab.local", LastSeen: seen},
		}, h1.DNSZoneNames)
		assert.Empty(t, h2.DNSZoneNames)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query error is returned", func(t *testing.T) {
		db, mock := newMockDB(t)
		mock.ExpectQuery("FROM dns_zone_records").WillReturnError(fmt.Errorf("boom"))

		err := attachDNSZoneNames(context.Background(), db, indexHosts([]*Host{h1}))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "host dns zone names lookup")
	})
}
