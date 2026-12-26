package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// compareRecorder stands in for compareAPIKey. It records the cost of every
// comparison that would run and matches a key only with its hash in matches.
type compareRecorder struct {
	matches  map[string]string // API key → stored hash
	costs    []int
	onRecord func()
}

func (c *compareRecorder) compare(apiKey, storedHash string) error {
	cost, err := bcrypt.Cost([]byte(storedHash))
	if err != nil {
		return err
	}
	if storedHash == uncomparableHash {
		return errUncomparable
	}
	c.costs = append(c.costs, cost)
	if c.onRecord != nil {
		c.onRecord()
	}
	if c.matches[apiKey] == storedHash {
		return nil
	}
	return bcrypt.ErrMismatchedHashAndPassword
}

// testHash returns a well-formed bcrypt hash that differs per fill character.
func testHash(cost int, fill string) string {
	return fmt.Sprintf("$2a$%02d$%s", cost, strings.Repeat(fill, bcryptBodyLength))
}

// uncomparableHash has a valid length, version and cost, but its salt cannot be
// decoded, so bcrypt returns an error without comparing.
var uncomparableHash = testHash(BcryptCost, "!")

var errUncomparable = errors.New("illegal base64 data")

// otherKeyWithPrefixOf returns a different key with the same display prefix.
func otherKeyWithPrefixOf(apiKey string) string {
	const shared = len(APIKeyPrefix) + 1 + 8
	return apiKey[:shared] + strings.Repeat("7", len(apiKey)-shared)
}

const (
	lookupKeyA = "sk_aaaaaaaa222222222222222222222222"
	lookupKeyB = "sk_bbbbbbbb222222222222222222222222"
	lookupKeyC = "sk_cccccccc222222222222222222222222"
	lookupKeyD = "sk_dddddddd222222222222222222222222"
)

func newLookupRepo(t *testing.T, rec *compareRecorder) (*APIKeyRepository, sqlmock.Sqlmock) {
	t.Helper()
	repo, mock, cleanup := newMockRepo(t)
	t.Cleanup(cleanup)
	repo.compare = rec.compare
	return repo, mock
}

// waitForExpectations waits for the background update of the last use.
func waitForExpectations(t *testing.T, mock sqlmock.Sqlmock) {
	t.Helper()
	require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, time.Second, time.Millisecond)
}

func TestPaddingHash_CostsTheSameAsAStoredHash(t *testing.T) {
	cost, err := bcrypt.Cost([]byte(paddingHash))
	require.NoError(t, err)
	assert.Equal(t, BcryptCost, cost)

	// A mismatch, unlike any other error, means the comparison ran in full.
	require.ErrorIs(t, compareAPIKey(lookupKeyA, paddingHash), bcrypt.ErrMismatchedHashAndPassword)

	err = compareAPIKey(lookupKeyA, uncomparableHash)
	require.Error(t, err)
	require.NotErrorIs(t, err, bcrypt.ErrMismatchedHashAndPassword)

	stored, err := HashAPIKey(lookupKeyA)
	require.NoError(t, err)
	assert.Len(t, paddingHash, len(stored))
}

func TestValidateAPIKey_ReleasesConnectionBeforeComparing(t *testing.T) {
	rec := &compareRecorder{matches: map[string]string{lookupKeyB: testHash(BcryptCost, "b")}}
	repo, mock := newLookupRepo(t, rec)
	inUse := -1
	rec.onRecord = func() { inUse = repo.db.Stats().InUse }

	mock.ExpectQuery("FROM api_keys").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash).
		AddRow(validationRow("a", "A", "sk_aaaaaaaa...", testHash(BcryptCost, "a"), nil)...).
		AddRow(validationRow("b", "B", "sk_bbbbbbbb...", testHash(BcryptCost, "b"), nil)...))
	mock.ExpectExec("UPDATE api_keys").WillReturnResult(sqlmock.NewResult(0, 1))

	info, err := repo.ValidateAPIKey(context.Background(), lookupKeyB)

	require.NoError(t, err)
	assert.Equal(t, "b", info.ID)
	assert.Len(t, rec.costs, 1, "only the key with the same prefix is compared")
	assert.Zero(t, inUse)
	waitForExpectations(t, mock)
}

func TestValidateAPIKey_SameComparisonsForEveryUnknownKey(t *testing.T) {
	rows := func() *sqlmock.Rows {
		unscannable := validationRow("bad", "Bad", "sk_dddddddd...", testHash(BcryptCost, "d"), nil)
		unscannable[9] = "not-a-number"
		return sqlmock.NewRows(apiKeyColumnsWithHash).
			AddRow(validationRow("a1", "A1", "sk_aaaaaaaa...", testHash(BcryptCost, "a"), nil)...).
			AddRow(validationRow("a2", "A2", "sk_aaaaaaaa...", testHash(BcryptCost, "A"), nil)...).
			AddRow(validationRow("b", "B", "sk_bbbbbbbb...", testHash(BcryptCost, "b"), nil)...).
			// Two hashes that cannot be compared: one with a bad body, one cut short.
			AddRow(validationRow("c1", "C1", "sk_cccccccc...", uncomparableHash, nil)...).
			AddRow(validationRow("c2", "C2", "sk_cccccccc...", "$2a$12$short", nil)...).
			AddRow(unscannable...).
			// Not in the form CreateAPIKey writes: another prefix, another cost.
			AddRow(validationRow("l1", "L1", "sk_initial...", testHash(BcryptCost, "l"), nil)...).
			AddRow(validationRow("l2", "L2", "sk_bbbbbbbb...", testHash(10, "l"), nil)...)
	}
	// The largest group has two keys, and two rows are compared with every key.
	want := []int{10, BcryptCost, BcryptCost, BcryptCost}

	for name, key := range map[string]string{
		"prefix of two keys":              lookupKeyA,
		"prefix of one key":               lookupKeyB,
		"prefix of keys with a bad hash":  lookupKeyC,
		"prefix of a row that is skipped": lookupKeyD,
		"prefix of no key":                "sk_eeeeeeee222222222222222222222222",
		"key that was not generated":      "sk_Not_Generated_Key",
	} {
		t.Run(name, func(t *testing.T) {
			rec := &compareRecorder{}
			repo, mock := newLookupRepo(t, rec)
			mock.ExpectQuery("FROM api_keys").WillReturnRows(rows())

			info, err := repo.ValidateAPIKey(context.Background(), key)

			require.Error(t, err)
			assert.Nil(t, info)
			slices.Sort(rec.costs)
			assert.Equal(t, want, rec.costs)
		})
	}
}

func TestValidateAPIKey_NoStoredKeysNeedsNoComparison(t *testing.T) {
	rec := &compareRecorder{}
	repo, mock := newLookupRepo(t, rec)
	mock.ExpectQuery("FROM api_keys").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash))

	_, err := repo.ValidateAPIKey(context.Background(), lookupKeyA)

	require.ErrorContains(t, err, "invalid API key")
	assert.Empty(t, rec.costs)
}

func TestValidateAPIKey_FindsKeyInAnyRowForm(t *testing.T) {
	const mixedCaseKey = "sk_MyOwnKey_123456"
	tests := []struct {
		name   string
		key    string
		prefix string
		cost   int
	}{
		{"second key with the prefix", lookupKeyA, "sk_aaaaaaaa...", BcryptCost},
		{"prefix written by migration 001", lookupKeyA, "sk_initial...", BcryptCost},
		{"prefix without the key format", lookupKeyA, "old-admin-key", BcryptCost},
		{"prefix with LIKE wildcards", lookupKeyA, "sk_%_%_%_%_...", BcryptCost},
		{"generated prefix with another cost", lookupKeyA, "sk_zzzzzzzz...", 10},
		{"key that was not generated", mixedCaseKey, CreateDisplayPrefix(mixedCaseKey), BcryptCost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hash := testHash(tt.cost, "k")
			rec := &compareRecorder{matches: map[string]string{tt.key: hash}}
			repo, mock := newLookupRepo(t, rec)
			mock.ExpectQuery("FROM api_keys").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash).
				AddRow(validationRow("other", "Other", "sk_aaaaaaaa...", testHash(BcryptCost, "o"), nil)...).
				AddRow(validationRow("wanted", "Wanted", tt.prefix, hash, nil)...))
			mock.ExpectExec("UPDATE api_keys").WillReturnResult(sqlmock.NewResult(0, 1))

			info, err := repo.ValidateAPIKey(context.Background(), tt.key)

			require.NoError(t, err)
			assert.Equal(t, "wanted", info.ID)
			waitForExpectations(t, mock)
		})
	}
}

func TestValidateAPIKey_StopsWhenContextEnds(t *testing.T) {
	t.Run("before the query", func(t *testing.T) {
		rec := &compareRecorder{}
		repo, _ := newLookupRepo(t, rec)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := repo.ValidateAPIKey(ctx, lookupKeyA)

		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, rec.costs)
	})

	t.Run("between comparisons", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		rec := &compareRecorder{onRecord: cancel}
		repo, mock := newLookupRepo(t, rec)
		mock.ExpectQuery("FROM api_keys").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash).
			AddRow(validationRow("a1", "A1", "sk_aaaaaaaa...", testHash(BcryptCost, "a"), nil)...).
			AddRow(validationRow("a2", "A2", "sk_aaaaaaaa...", testHash(BcryptCost, "A"), nil)...))

		_, err := repo.ValidateAPIKey(ctx, lookupKeyA)

		require.ErrorIs(t, err, context.Canceled)
		assert.NotContains(t, err.Error(), "invalid API key")
		assert.Len(t, rec.costs, 1)
	})
}

func TestValidateAPIKey_RecordsUseAfterContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hash := testHash(BcryptCost, "a")
	// The client leaves while its key is being compared, and the key matches.
	rec := &compareRecorder{matches: map[string]string{lookupKeyA: hash}, onRecord: cancel}
	repo, mock := newLookupRepo(t, rec)
	mock.ExpectQuery("FROM api_keys").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash).
		AddRow(validationRow("a", "A", "sk_aaaaaaaa...", hash, nil)...))
	mock.ExpectExec("UPDATE api_keys").WithArgs(sqlmock.AnyArg(), "a").WillReturnResult(sqlmock.NewResult(0, 1))

	info, err := repo.ValidateAPIKey(ctx, lookupKeyA)

	require.NoError(t, err)
	assert.Equal(t, "a", info.ID)
	waitForExpectations(t, mock)
}

func TestValidateAPIKey_RowErrorIsNotAMismatch(t *testing.T) {
	repo, mock := newLookupRepo(t, &compareRecorder{})
	mock.ExpectQuery("FROM api_keys").WillReturnRows(sqlmock.NewRows(apiKeyColumnsWithHash).
		AddRow(validationRow("a", "A", "sk_aaaaaaaa...", testHash(BcryptCost, "a"), nil)...).
		RowError(0, sql.ErrConnDone))

	_, err := repo.ValidateAPIKey(context.Background(), lookupKeyA)

	require.ErrorIs(t, err, sql.ErrConnDone)
}
