package auth

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ── fakes ────────────────────────────────────────────────────────────────────

type fakeKeys struct{ valid map[string]*APIKeyInfo }

func (f *fakeKeys) ValidateAPIKey(apiKey string) (*APIKeyInfo, error) {
	if info, ok := f.valid[apiKey]; ok {
		return info, nil
	}
	return nil, errors.New("invalid API key")
}

type fakeSessions struct {
	byHash    map[string]*Session
	createErr error
}

func newFakeSessions() *fakeSessions { return &fakeSessions{byHash: map[string]*Session{}} }

func (f *fakeSessions) CreateSession(_ context.Context, h string, c Credential, exp time.Time) error {
	if f.createErr != nil {
		return f.createErr
	}
	s := &Session{ExpiresAt: exp}
	if c.APIKey != nil {
		s.APIKeyID = sql.NullString{String: c.APIKey.ID, Valid: true}
	} else {
		s.ConfigKeyHash = sql.NullString{String: c.ConfigKeyHash, Valid: true}
	}
	f.byHash[h] = s
	return nil
}

func (f *fakeSessions) LookupSession(_ context.Context, h string, now time.Time) (*Session, error) {
	s, ok := f.byHash[h]
	if !ok || !s.ExpiresAt.After(now) {
		return nil, sql.ErrNoRows
	}
	return s, nil
}

func (f *fakeSessions) DeleteSession(_ context.Context, h string) error {
	delete(f.byHash, h)
	return nil
}

func (f *fakeSessions) DeleteExpiredSessions(context.Context, time.Time) (int64, error) {
	return 0, nil
}

// ── Authenticator ────────────────────────────────────────────────────────────

func newTestAuthenticator(configKeys []string, sessions SessionStore) *Authenticator {
	keys := &fakeKeys{valid: map[string]*APIKeyInfo{"sk_db": {ID: "key-1", Name: "ui"}}}
	return NewAuthenticatorWith(true, configKeys, keys, sessions)
}

func TestAuthenticator_ValidateKey(t *testing.T) {
	a := newTestAuthenticator([]string{"cfg-key"}, nil)

	cred, ok := a.ValidateKey("sk_db")
	require.True(t, ok)
	require.NotNil(t, cred.APIKey)
	assert.Equal(t, "key-1", cred.APIKey.ID)

	cred, ok = a.ValidateKey("cfg-key")
	require.True(t, ok)
	wantID, err := configKeyID("cfg-key")
	require.NoError(t, err)
	assert.Equal(t, wantID, cred.ConfigKeyHash)
	assert.Len(t, cred.ConfigKeyHash, 64)
	assert.NotContains(t, cred.ConfigKeyHash, HashToken("cfg-key"), "config keys must not be stored as a fast hash")

	_, ok = a.ValidateKey("nope")
	assert.False(t, ok)
	_, ok = a.ValidateKey("")
	assert.False(t, ok)
}

func TestAuthenticator_LoginAndValidateSession(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator([]string{"cfg-key"}, sessions)
	ctx := context.Background()

	token, exp, err := a.Login(ctx, "sk_db", SessionTTL)
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.WithinDuration(t, time.Now().Add(SessionTTL), exp, time.Minute)
	assert.True(t, a.ValidateSession(ctx, token))

	// Only the hash is stored, never the token itself.
	_, storedRaw := sessions.byHash[token]
	assert.False(t, storedRaw)
	assert.Contains(t, sessions.byHash, HashToken(token))

	assert.False(t, a.ValidateSession(ctx, "forged"))
	assert.False(t, a.ValidateSession(ctx, ""))
}

func TestAuthenticator_LoginRejectsInvalidKey(t *testing.T) {
	a := newTestAuthenticator(nil, newFakeSessions())
	_, _, err := a.Login(context.Background(), "wrong", SessionTTL)
	assert.ErrorIs(t, err, ErrInvalidCredentials)
}

func TestAuthenticator_LoginWithoutDatabase(t *testing.T) {
	a := NewAuthenticatorWith(true, []string{"cfg-key"}, nil, nil)
	_, _, err := a.Login(context.Background(), "cfg-key", SessionTTL)
	assert.ErrorIs(t, err, ErrSessionsUnavailable)
	assert.False(t, a.ValidateSession(context.Background(), "anything"))
}

func TestAuthenticator_LoginStoreError(t *testing.T) {
	sessions := newFakeSessions()
	sessions.createErr = errors.New("db down")
	a := newTestAuthenticator(nil, sessions)
	_, _, err := a.Login(context.Background(), "sk_db", SessionTTL)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInvalidCredentials)
}

func TestAuthenticator_ConfigKeyRemovedEndsSession(t *testing.T) {
	sessions := newFakeSessions()
	ctx := context.Background()
	before := newTestAuthenticator([]string{"cfg-key"}, sessions)
	token, _, err := before.Login(ctx, "cfg-key", SessionTTL)
	require.NoError(t, err)

	// Same store, config reloaded without the key (server restart).
	after := newTestAuthenticator([]string{"other"}, sessions)
	assert.False(t, after.ValidateSession(ctx, token))
}

func TestAuthenticator_ExpiredSession(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator(nil, sessions)
	ctx := context.Background()
	token, _, err := a.Login(ctx, "sk_db", time.Minute)
	require.NoError(t, err)

	a.now = func() time.Time { return time.Now().UTC().Add(2 * time.Minute) }
	assert.False(t, a.ValidateSession(ctx, token))
}

func TestAuthenticator_Logout(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator(nil, sessions)
	ctx := context.Background()
	token, _, err := a.Login(ctx, "sk_db", SessionTTL)
	require.NoError(t, err)

	require.NoError(t, a.Logout(ctx, token))
	assert.False(t, a.ValidateSession(ctx, token))
	assert.NoError(t, a.Logout(ctx, ""))
}

// ── SessionRepository (sqlmock) ──────────────────────────────────────────────

func newMockSessionRepo(t *testing.T) (*SessionRepository, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return NewSessionRepository(&db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}), mock
}

func TestSessionRepository_CreateSession(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	exp := time.Now().Add(time.Hour)

	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ui_sessions")).
		WithArgs("hash-db", sql.NullString{String: "key-1", Valid: true}, sql.NullString{}, exp).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ui_sessions")).
		WithArgs("hash-cfg", sql.NullString{}, sql.NullString{String: "cfghash", Valid: true}, exp).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ctx := context.Background()
	require.NoError(t, repo.CreateSession(ctx, "hash-db", Credential{APIKey: &APIKeyInfo{ID: "key-1"}}, exp))
	require.NoError(t, repo.CreateSession(ctx, "hash-cfg", Credential{ConfigKeyHash: "cfghash"}, exp))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepository_LookupSession(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	now := time.Now()
	exp := now.Add(time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta("FROM ui_sessions s")).
		WithArgs("hash", now).
		WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "config_key_hash", "expires_at"}).
			AddRow("key-1", nil, exp))
	mock.ExpectQuery(regexp.QuoteMeta("FROM ui_sessions s")).
		WithArgs("missing", now).
		WillReturnError(sql.ErrNoRows)

	s, err := repo.LookupSession(context.Background(), "hash", now)
	require.NoError(t, err)
	assert.Equal(t, sql.NullString{String: "key-1", Valid: true}, s.APIKeyID)
	assert.False(t, s.ConfigKeyHash.Valid)

	_, err = repo.LookupSession(context.Background(), "missing", now)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepository_DeleteSessions(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	now := time.Now()

	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE token_hash = $1")).
		WithArgs("hash").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE expires_at <= $1")).
		WithArgs(now).WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE expires_at <= $1")).
		WithArgs(now).WillReturnError(errors.New("db down"))

	ctx := context.Background()
	require.NoError(t, repo.DeleteSession(ctx, "hash"))
	n, err := repo.DeleteExpiredSessions(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, int64(3), n)
	_, err = repo.DeleteExpiredSessions(ctx, now)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}
