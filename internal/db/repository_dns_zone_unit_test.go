// Package db — unit tests for DNSZoneRepository using sqlmock.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/errors"
)

func setTestSecretKey(t *testing.T) {
	t.Helper()
	t.Setenv("SCANORAMA_SECRET_KEY", strings.Repeat("ab", 32))
}

var dnsZoneCols = []string{
	"id", "name", "zone_name", "provider", "network_id", "config", "secret_enc", "enabled",
	"sync_interval_minutes", "last_synced_at", "last_attempted_at", "last_serial",
	"last_record_count", "last_matched_hosts", "last_error", "config_version", "created_at", "updated_at",
}

// dnsZoneRow is a stored zone with optional ciphertext, at config version 3.
func dnsZoneRow(id uuid.UUID, enc any) []driver.Value {
	now := time.Now()
	return []driver.Value{
		id, "lab", "example.test", DNSZoneProviderAXFR, nil,
		[]byte(`{"server":"ns1.example.test:53","tsig_name":"xfr"}`), enc, true,
		60, nil, nil, nil, 0, 0, nil, int64(3), now, now,
	}
}

func TestDNSZoneConfig_ValueScanRoundTrip(t *testing.T) {
	in := DNSZoneConfig{Server: "ns1:5353", TSIGName: "k", TSIGAlgorithm: "hmac-sha512"}
	v, err := in.Value()
	require.NoError(t, err)

	var out DNSZoneConfig
	require.NoError(t, out.Scan(v))
	assert.Equal(t, in, out)

	require.NoError(t, out.Scan(`{"server":"x"}`))
	assert.Equal(t, DNSZoneConfig{Server: "x"}, out, "scan resets fields the JSON leaves out")

	require.NoError(t, out.Scan(nil))
	assert.Equal(t, DNSZoneConfig{}, out)

	assert.Error(t, out.Scan(42))
	assert.Error(t, out.Scan([]byte("{")))
}

func TestDNSZone_SecretNeverSerializes(t *testing.T) {
	z := DNSZoneWithSecret{DNSZone: DNSZone{Name: "lab", HasSecret: true}, Secret: "s3cr3t"}
	b, err := json.Marshal(z)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "s3cr3t")
	var raw map[string]any
	require.NoError(t, json.Unmarshal(b, &raw))
	assert.Equal(t, true, raw["has_secret"])
	assert.NotContains(t, raw, "secret")
	assert.NotContains(t, raw, "secret_enc")
}

func TestDNSZoneRepository_ListCredentialStatus(t *testing.T) {
	setTestSecretKey(t)
	enc, err := appcrypto.Encrypt("secret")
	require.NoError(t, err)
	t.Setenv("SCANORAMA_SECRET_KEY", strings.Repeat("cd", 32))
	good, err := appcrypto.Encrypt("other")
	require.NoError(t, err)

	database, mock := newMockDB(t)
	bad := dnsZoneRow(uuid.New(), enc)
	bad[14] = "failed to decrypt stored zone credential: cipher: message authentication failed"
	mock.ExpectQuery(`SELECT .*secret_enc.* FROM dns_zones`).WithArgs(nil).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(bad...).
			AddRow(dnsZoneRow(uuid.New(), good)...).AddRow(dnsZoneRow(uuid.New(), nil)...))
	zones, err := NewDNSZoneRepository(database).List(context.Background(), DNSZoneFilter{})
	require.NoError(t, err)
	require.Len(t, zones, 3)
	assert.True(t, zones[0].HasSecret)
	assert.Contains(t, zones[0].CredentialError, "re-enter")
	assert.Nil(t, zones[0].LastError)
	assert.True(t, zones[1].HasSecret)
	assert.Empty(t, zones[1].CredentialError)
	assert.False(t, zones[2].HasSecret)
	assert.Empty(t, zones[2].CredentialError)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSZoneRepository_ListEmptyIsNotNil(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(`FROM dns_zones`).WillReturnRows(sqlmock.NewRows(dnsZoneCols))

	zones, err := NewDNSZoneRepository(database).List(context.Background(), DNSZoneFilter{})
	require.NoError(t, err)
	assert.NotNil(t, zones)
	assert.Empty(t, zones)
}

func TestDNSZoneRepository_GetNotFound(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectQuery(`FROM dns_zones WHERE id = \$1`).WillReturnError(sql.ErrNoRows)

	_, err := NewDNSZoneRepository(database).Get(context.Background(), uuid.New())
	assert.True(t, errors.IsNotFound(err))
}

func TestDNSZoneRepository_GetWithSecretDecrypts(t *testing.T) {
	setTestSecretKey(t)
	database, mock := newMockDB(t)
	enc, err := appcrypto.Encrypt("dGVzdA==")
	require.NoError(t, err)
	id := uuid.New()
	mock.ExpectQuery(`SELECT .*secret_enc.* FROM dns_zones WHERE id = \$1`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).
			AddRow(dnsZoneRow(id, enc)...))

	z, err := NewDNSZoneRepository(database).GetWithSecret(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, "dGVzdA==", z.Secret)
}

func TestDNSZoneRepository_CreateEncryptsSecret(t *testing.T) {
	setTestSecretKey(t)
	database, mock := newMockDB(t)
	id := uuid.New()
	enc, err := appcrypto.Encrypt("dGVzdA==")
	require.NoError(t, err)
	mock.ExpectQuery(`INSERT INTO dns_zones`).
		WithArgs("lab", "example.test", DNSZoneProviderAXFR, nil, sqlmock.AnyArg(),
			notPlaintext{"dGVzdA=="}, true, 60).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, enc)...))

	z, err := NewDNSZoneRepository(database).Create(context.Background(), DNSZoneInput{
		Name: "lab", ZoneName: "example.test", Provider: DNSZoneProviderAXFR,
		Enabled: true, SyncIntervalMinutes: 60, Secret: "dGVzdA==",
	})
	require.NoError(t, err)
	assert.True(t, z.HasSecret)
	assert.Empty(t, z.CredentialError)
	require.NoError(t, mock.ExpectationsWereMet())
}

// notPlaintext matches an encrypted secret argument that decrypts to plain.
type notPlaintext struct{ plain string }

func (m notPlaintext) Match(v driver.Value) bool {
	s, ok := v.(string)
	if !ok || s == m.plain {
		return false
	}
	got, err := appcrypto.Decrypt(s)
	return err == nil && got == m.plain
}

func TestDNSZoneRepository_DeleteNotFound(t *testing.T) {
	database, mock := newMockDB(t)
	mock.ExpectExec(`DELETE FROM dns_zones`).WillReturnResult(sqlmock.NewResult(0, 0))

	err := NewDNSZoneRepository(database).Delete(context.Background(), uuid.New())
	assert.True(t, errors.IsNotFound(err))
}

func TestDNSZoneRepository_GetWithSecretUndecryptable(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	mock.ExpectQuery(`SELECT .*secret_enc.* FROM dns_zones WHERE id = \$1`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).
			AddRow(dnsZoneRow(id, "not-ciphertext")...))

	z, err := NewDNSZoneRepository(database).GetWithSecret(context.Background(), id)
	require.ErrorIs(t, err, ErrDNSZoneSecretDecrypt)
	require.ErrorContains(t, err, "crypto: decode hex")
	assert.NotContains(t, z.CredentialError, "crypto:")
	require.NotNil(t, z, "the zone comes back so the failure can be recorded on it")
	assert.Equal(t, id, z.ID)
	assert.Equal(t, int64(3), z.ConfigVersion)
	assert.Empty(t, z.Secret)
}

func TestDNSZoneRepository_RecordSyncError(t *testing.T) {
	id := uuid.New()
	const stmt = `UPDATE dns_zones SET last_error = \$3, last_attempted_at = NOW\(\)\s+` +
		`WHERE id = \$1 AND config_version = \$2`

	t.Run("stores the error for the version the sync read", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectExec(stmt).WithArgs(id, int64(3), "boom").WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, NewDNSZoneRepository(database).RecordSyncError(context.Background(), id, 3, "boom"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing zone is not found", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectExec(stmt).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT EXISTS`).WithArgs(id).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		err := NewDNSZoneRepository(database).RecordSyncError(context.Background(), id, 3, "boom")
		assert.True(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("updated zone is a conflict", func(t *testing.T) {
		database, mock := newMockDB(t)
		mock.ExpectExec(stmt).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT EXISTS`).WithArgs(id).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		err := NewDNSZoneRepository(database).RecordSyncError(context.Background(), id, 3, "boom")
		assert.ErrorIs(t, err, ErrDNSZoneConfigChanged)
		assert.True(t, errors.IsConflict(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func expectLockZoneRecordOwners(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT ARRAY\( SELECT h.id FROM hosts .*FOR KEY SHARE`).
		WillReturnRows(sqlmock.NewRows([]string{"owners"}).AddRow("{}"))
}

func TestDNSZoneRepository_ReplaceZoneRecordsRollsBackOnMissingZone(t *testing.T) {
	database, mock := newMockDB(t)
	expectLockZoneRecordOwners(mock)
	mock.ExpectQuery(`SELECT config_version FROM dns_zones WHERE id = \$1 FOR UPDATE`).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	_, err := NewDNSZoneRepository(database).ReplaceZoneRecords(context.Background(), uuid.New(), 1, nil, nil)
	assert.True(t, errors.IsNotFound(err))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSZoneRepository_ReplaceZoneRecordsStaleVersion(t *testing.T) {
	database, mock := newMockDB(t)
	id := uuid.New()
	expectLockZoneRecordOwners(mock)
	mock.ExpectQuery(`SELECT config_version FROM dns_zones WHERE id = \$1 FOR UPDATE`).
		WithArgs(id).
		WillReturnRows(sqlmock.NewRows([]string{"config_version"}).AddRow(int64(4)))
	// Nothing is deleted, inserted or updated.
	mock.ExpectRollback()

	_, err := NewDNSZoneRepository(database).ReplaceZoneRecords(context.Background(), id, 3, nil,
		[]DNSZoneRecordInput{{FQDN: "a.example.test", RecordType: "A", Value: "10.0.0.1"}})
	assert.ErrorIs(t, err, ErrDNSZoneConfigChanged)
	assert.True(t, errors.IsConflict(err))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSZoneRepository_UpdateLocksAndBumpsVersion(t *testing.T) {
	setTestSecretKey(t)
	id := uuid.New()
	enc, err := appcrypto.Encrypt("c2VjcmV0")
	require.NoError(t, err)
	lockQuery := `SELECT .*secret_enc.* FROM dns_zones WHERE id = \$1 FOR UPDATE`
	lockedRow := func() *sqlmock.Rows {
		return sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, enc)...)
	}
	in := DNSZoneInput{Name: "lab", ZoneName: "example.test", Provider: DNSZoneProviderAXFR, Enabled: true}

	t.Run("prepares from the locked row and stores", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectLockZoneRecordOwners(mock)
		mock.ExpectQuery(lockQuery).WithArgs(id).WillReturnRows(lockedRow())
		mock.ExpectQuery(`UPDATE dns_zones SET .*config_version\s+= config_version \+ 1`).
			WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, nil)...))
		mock.ExpectCommit()

		var seenVersion int64
		var seenSecret string
		_, err := NewDNSZoneRepository(database).Update(context.Background(), id,
			func(current *DNSZone, storedSecret func() (string, error)) (DNSZoneInput, error) {
				seenVersion = current.ConfigVersion
				var err error
				seenSecret, err = storedSecret()
				return in, err
			})
		require.NoError(t, err)
		assert.Equal(t, int64(3), seenVersion)
		assert.Equal(t, "c2VjcmV0", seenSecret)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a prepare error rolls back and is returned as is", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectLockZoneRecordOwners(mock)
		mock.ExpectQuery(lockQuery).WithArgs(id).WillReturnRows(lockedRow())
		mock.ExpectRollback()

		want := errors.NewScanError(errors.CodeValidation, "bad")
		_, err := NewDNSZoneRepository(database).Update(context.Background(), id,
			func(*DNSZone, func() (string, error)) (DNSZoneInput, error) { return DNSZoneInput{}, want })
		assert.Same(t, want, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("missing zone is not found", func(t *testing.T) {
		database, mock := newMockDB(t)
		expectLockZoneRecordOwners(mock)
		mock.ExpectQuery(lockQuery).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err := NewDNSZoneRepository(database).Update(context.Background(), id,
			func(*DNSZone, func() (string, error)) (DNSZoneInput, error) {
				t.Fatal("prepare runs only for a zone that exists")
				return DNSZoneInput{}, nil
			})
		assert.True(t, errors.IsNotFound(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestDNSZoneRepository_UpdateRefreshesRecords(t *testing.T) {
	id := uuid.New()
	network := uuid.New()
	base := DNSZoneInput{Name: "lab", ZoneName: "example.test", Provider: DNSZoneProviderAXFR, Enabled: true}
	const (
		update      = `UPDATE dns_zones SET .*config_version\s+= config_version \+ 1`
		clearRecs   = `DELETE FROM dns_zone_records WHERE zone_id = \$1`
		resetState  = `UPDATE dns_zones SET\s+last_synced_at\s+= NULL,.*last_error\s+= NULL`
		unmatchRecs = `UPDATE dns_zone_records SET host_id = NULL WHERE zone_id = \$1`
		matchRecs   = `UPDATE dns_zone_records r SET host_id = h\.id .*NOT h\.ip_vacated.*z\.network_id IS NULL`
		countHosts  = `UPDATE dns_zones SET last_matched_hosts = \(SELECT COUNT\(DISTINCT h.id\)`
	)
	// zoneRow is the zone's row holding in's settings.
	zoneRow := func(in DNSZoneInput) []driver.Value {
		row := dnsZoneRow(id, nil)
		row[2], row[3] = in.ZoneName, in.Provider
		if in.NetworkID != nil {
			row[4] = in.NetworkID.String()
		}
		return row
	}
	run := func(t *testing.T, in DNSZoneInput, expect func(mock sqlmock.Sqlmock, after *sqlmock.Rows)) error {
		t.Helper()
		database, mock := newMockDB(t)
		expectLockZoneRecordOwners(mock)
		mock.ExpectQuery(`SELECT .*secret_enc.* FROM dns_zones WHERE id = \$1 FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows(dnsZoneCols).
				AddRow(zoneRow(base)...))
		mock.ExpectQuery(update).WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(zoneRow(in)...))
		expect(mock, sqlmock.NewRows(dnsZoneCols).AddRow(zoneRow(in)...))

		_, err := NewDNSZoneRepository(database).Update(context.Background(), id,
			func(*DNSZone, func() (string, error)) (DNSZoneInput, error) { return in, nil })
		require.NoError(t, mock.ExpectationsWereMet())
		return err
	}
	cleared := func(mock sqlmock.Sqlmock, after *sqlmock.Rows) {
		mock.ExpectExec(clearRecs).WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 7))
		mock.ExpectQuery(resetState).WithArgs(id).WillReturnRows(after)
		mock.ExpectCommit()
	}

	t.Run("another zone name clears the records", func(t *testing.T) {
		in := base
		in.ZoneName = "other.test"
		require.NoError(t, run(t, in, cleared))
	})

	t.Run("another provider clears the records, whatever the network", func(t *testing.T) {
		in := base
		in.Provider, in.NetworkID = DNSZoneProviderAzureDNS, &network
		require.NoError(t, run(t, in, cleared))
	})

	t.Run("another network matches the records anew", func(t *testing.T) {
		in := base
		in.NetworkID = &network
		require.NoError(t, run(t, in, func(mock sqlmock.Sqlmock, after *sqlmock.Rows) {
			mock.ExpectExec(unmatchRecs).WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 2))
			mock.ExpectExec(matchRecs).WithArgs(id, "{}").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(countHosts).WithArgs(id).WillReturnRows(after)
			mock.ExpectCommit()
		}))
	})

	t.Run("a failed refresh rolls the update back", func(t *testing.T) {
		renamed, moved := base, base
		renamed.ZoneName = "other.test"
		moved.NetworkID = &network
		ok := sqlmock.NewResult(0, 1)
		for name, tc := range map[string]struct {
			in     DNSZoneInput
			expect func(mock sqlmock.Sqlmock)
		}{
			"clear": {renamed, func(mock sqlmock.Sqlmock) {
				mock.ExpectExec(clearRecs).WillReturnError(sql.ErrConnDone)
			}},
			"reset": {renamed, func(mock sqlmock.Sqlmock) {
				mock.ExpectExec(clearRecs).WillReturnResult(ok)
				mock.ExpectQuery(resetState).WillReturnError(sql.ErrConnDone)
			}},
			"unmatch": {moved, func(mock sqlmock.Sqlmock) {
				mock.ExpectExec(unmatchRecs).WillReturnError(sql.ErrConnDone)
			}},
			"match": {moved, func(mock sqlmock.Sqlmock) {
				mock.ExpectExec(unmatchRecs).WillReturnResult(ok)
				mock.ExpectExec(matchRecs).WillReturnError(sql.ErrConnDone)
			}},
			"count": {moved, func(mock sqlmock.Sqlmock) {
				mock.ExpectExec(unmatchRecs).WillReturnResult(ok)
				mock.ExpectExec(matchRecs).WillReturnResult(ok)
				mock.ExpectQuery(countHosts).WillReturnError(sql.ErrConnDone)
			}},
		} {
			t.Run(name, func(t *testing.T) {
				require.Error(t, run(t, tc.in, func(mock sqlmock.Sqlmock, _ *sqlmock.Rows) {
					tc.expect(mock)
					mock.ExpectRollback()
				}))
			})
		}
	})
}

func TestSameNetwork(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	aCopy := a
	assert.True(t, sameNetwork(nil, nil))
	assert.True(t, sameNetwork(&a, &aCopy))
	assert.False(t, sameNetwork(&a, &b))
	assert.False(t, sameNetwork(&a, nil))
	assert.False(t, sameNetwork(nil, &b))
}

func TestDedupeRecords(t *testing.T) {
	a := DNSZoneRecordInput{FQDN: "a", RecordType: "A", Value: "10.0.0.1", ResolvedIP: "10.0.0.1"}
	c1 := DNSZoneRecordInput{FQDN: "c", RecordType: "CNAME", Value: "a", ResolvedIP: "10.0.0.1"}
	c2 := DNSZoneRecordInput{FQDN: "c", RecordType: "CNAME", Value: "a", ResolvedIP: "10.0.0.2"}
	got := dedupeRecords([]DNSZoneRecordInput{a, c1, a, c2, c1})
	assert.Equal(t, []DNSZoneRecordInput{a, c1, c2}, got)
}

func TestZoneRecordWhere(t *testing.T) {
	id := uuid.New()
	matched := true
	clause, args := zoneRecordWhere(id, DNSZoneRecordFilter{Matched: &matched, RecordType: "cname", Search: "50%"})
	assert.Equal(t, " WHERE r.zone_id = $1 AND h.id IS NOT NULL AND r.record_type = $2 AND "+
		"(r.fqdn ILIKE $3 OR r.value ILIKE $3 OR host(r.resolved_ip) ILIKE $3)", clause)
	assert.Equal(t, []any{id, "CNAME", `%50\%%`}, args)

	unmatched := false
	clause, args = zoneRecordWhere(id, DNSZoneRecordFilter{Matched: &unmatched})
	assert.Regexp(t, regexp.MustCompile(`h\.id IS NULL$`), clause)
	assert.Len(t, args, 1)
}

func TestDNSZoneRepository_MissingKey(t *testing.T) {
	t.Setenv("SCANORAMA_SECRET_KEY", "")
	require.NoError(t, os.Unsetenv("SCANORAMA_SECRET_KEY"))
	database, mock := newMockDB(t)
	repo := NewDNSZoneRepository(database)
	ctx := context.Background()
	in := DNSZoneInput{Name: "changed", Secret: "new secret"}
	_, err := repo.Create(ctx, in)
	require.ErrorIs(t, err, appcrypto.ErrMissingKey)

	id := uuid.New()
	expectLockZoneRecordOwners(mock)
	mock.ExpectQuery(`FROM dns_zones WHERE id = \$1 FOR UPDATE`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, "old")...))
	mock.ExpectRollback()
	_, err = repo.Update(ctx, id, func(*DNSZone, func() (string, error)) (DNSZoneInput, error) { return in, nil })
	require.ErrorIs(t, err, appcrypto.ErrMissingKey)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSZoneRepository_ReplaceUnreadableSecret(t *testing.T) {
	setTestSecretKey(t)
	database, mock := newMockDB(t)
	id := uuid.New()
	enc, err := appcrypto.Encrypt("replacement")
	require.NoError(t, err)
	expectLockZoneRecordOwners(mock)
	mock.ExpectQuery(`FROM dns_zones WHERE id = \$1 FOR UPDATE`).WithArgs(id).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, "broken")...))
	mock.ExpectQuery(`UPDATE dns_zones SET`).
		WithArgs(id, "lab", "example.test", DNSZoneProviderAXFR, nil, sqlmock.AnyArg(),
			false, notPlaintext{"replacement"}, true, 60).
		WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, enc)...))
	mock.ExpectCommit()
	z, err := NewDNSZoneRepository(database).Update(context.Background(), id,
		func(current *DNSZone, read func() (string, error)) (DNSZoneInput, error) {
			assert.NotEmpty(t, current.CredentialError)
			_, readErr := read()
			assert.ErrorIs(t, readErr, ErrDNSZoneSecretDecrypt)
			return DNSZoneInput{Name: current.Name, ZoneName: current.ZoneName, Provider: current.Provider,
				Config: current.Config, Secret: "replacement", Enabled: true, SyncIntervalMinutes: 60}, nil
		})
	require.NoError(t, err)
	assert.True(t, z.HasSecret)
	assert.Empty(t, z.CredentialError)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDNSZoneRepository_ReadWithoutKey(t *testing.T) {
	setTestSecretKey(t)
	enc, err := appcrypto.Encrypt("private")
	require.NoError(t, err)
	require.NoError(t, os.Unsetenv("SCANORAMA_SECRET_KEY"))
	database, mock := newMockDB(t)
	repo := NewDNSZoneRepository(database)
	id := uuid.New()
	for range 2 {
		mock.ExpectQuery("FROM dns_zones").WithArgs(id).
			WillReturnRows(sqlmock.NewRows(dnsZoneCols).AddRow(dnsZoneRow(id, enc)...))
	}
	z, err := repo.Get(context.Background(), id)
	require.NoError(t, err)
	assert.Contains(t, z.CredentialError, "SCANORAMA_SECRET_KEY is not configured")
	assert.NotContains(t, z.CredentialError, "re-enter")
	withSecret, err := repo.GetWithSecret(context.Background(), id)
	require.ErrorIs(t, err, appcrypto.ErrMissingKey)
	assert.Empty(t, withSecret.Secret)
	require.NoError(t, mock.ExpectationsWereMet())
}
