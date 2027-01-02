package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

type fakeKeys struct {
	valid map[string]*APIKeyInfo
	err   error // returned for every key, like a database outage
}

func (f *fakeKeys) LookupActiveAPIKeyRole(context.Context, string, time.Time) (string, error) {
	return "", sql.ErrNoRows
}

func (f *fakeKeys) ValidateAPIKey(ctx context.Context, apiKey string) (*APIKeyInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.err != nil {
		return nil, f.err
	}
	if info, ok := f.valid[apiKey]; ok {
		return info, nil
	}
	return nil, fmt.Errorf("invalid API key: %w", ErrInvalidCredentials)
}

type fakeSessions struct {
	byHash    map[string]*Session
	createErr error
	lookupErr error
	listErr   error
	deleteErr error
	seq       int
}

func newFakeSessions() *fakeSessions { return &fakeSessions{byHash: map[string]*Session{}} }

func (f *fakeSessions) CreateSession(_ context.Context, h string, c Credential, exp time.Time) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.seq++
	s := &Session{ID: fmt.Sprintf("s-%d", f.seq), ExpiresAt: exp}
	switch {
	case c.APIKey != nil:
		s.APIKeyID = sql.NullString{String: c.APIKey.ID, Valid: true}
		s.APIKeyName = sql.NullString{String: c.APIKey.Name, Valid: true}
		s.Role = sql.NullString{String: c.APIKey.Role, Valid: true}
	case c.OIDC != nil:
		s.OIDCIssuer = sql.NullString{String: c.OIDC.Issuer, Valid: true}
		s.OIDCSubject = sql.NullString{String: c.OIDC.Subject, Valid: true}
		s.DisplayName = sql.NullString{String: c.OIDC.DisplayName, Valid: true}
		s.Username = sql.NullString{String: c.OIDC.Username, Valid: c.OIDC.Username != ""}
		s.Role = sql.NullString{String: c.OIDC.Role, Valid: true}
	default:
		s.ConfigKeyHash = sql.NullString{String: c.ConfigKeyHash, Valid: true}
	}
	f.byHash[h] = s
	return nil
}

func (f *fakeSessions) ListSessions(_ context.Context, now time.Time) ([]Session, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]Session, 0, len(f.byHash))
	for _, s := range f.byHash {
		if s.ExpiresAt.After(now) {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (f *fakeSessions) DeleteOIDCSessions(_ context.Context, issuer, subject string) (int64, error) {
	if f.deleteErr != nil {
		return 0, f.deleteErr
	}
	var n int64
	for h, s := range f.byHash {
		if s.OIDCIssuer.String == issuer && s.OIDCSubject.String == subject {
			delete(f.byHash, h)
			n++
		}
	}
	return n, nil
}

func (f *fakeSessions) DeleteSessionByID(_ context.Context, id string) (bool, error) {
	for h, s := range f.byHash {
		if s.ID == id {
			delete(f.byHash, h)
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeSessions) LookupSession(_ context.Context, h string, now time.Time) (*Session, error) {
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	s, ok := f.byHash[h]
	if !ok || !s.ExpiresAt.After(now) {
		return nil, fmt.Errorf("lookup ui session: %w", sql.ErrNoRows)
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
	keys := &fakeKeys{valid: map[string]*APIKeyInfo{"sk_db": {ID: "key-1", Name: "ui", Role: RoleOperator}}}
	return NewAuthenticatorWith(true, configKeys, keys, sessions)
}

func TestAuthenticator_ValidateKey(t *testing.T) {
	a := newTestAuthenticator([]string{"cfg-key"}, nil)

	ctx := context.Background()

	cred, err := a.ValidateKey(ctx, "sk_db")
	require.NoError(t, err)
	require.NotNil(t, cred.APIKey)
	assert.Equal(t, "key-1", cred.APIKey.ID)
	assert.Equal(t, RoleOperator, cred.Role)

	cred, err = a.ValidateKey(ctx, "cfg-key")
	require.NoError(t, err)
	wantID, err := configKeyID("cfg-key")
	require.NoError(t, err)
	assert.Equal(t, wantID, cred.ConfigKeyHash)
	assert.Equal(t, RoleAdmin, cred.Role)
	assert.Len(t, cred.ConfigKeyHash, 64)
	assert.NotContains(t, cred.ConfigKeyHash, HashToken("cfg-key"), "config keys must not be stored as a fast hash")

	_, err = a.ValidateKey(ctx, "nope")
	require.ErrorIs(t, err, ErrInvalidCredentials)
	_, err = a.ValidateKey(ctx, "")
	require.ErrorIs(t, err, ErrInvalidCredentials)
}

func TestAuthenticator_CanceledContext(t *testing.T) {
	a := newTestAuthenticator([]string{"cfg-key"}, newFakeSessions())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := a.ValidateKey(ctx, "sk_db")
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, ErrInvalidCredentials)

	_, _, err = a.Login(ctx, "sk_db", SessionTTL)
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, ErrInvalidCredentials)

	sessions := newFakeSessions()
	sessions.lookupErr = errors.New("pq: canceling statement due to user request")
	_, err = newTestAuthenticator(nil, sessions).Session(ctx, "token")
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, ErrStoreUnavailable, "the client left; the database is fine")

	// Config keys need no database, so they are still recognized.
	cred, err := a.ValidateKey(ctx, "cfg-key")
	require.NoError(t, err)
	assert.NotEmpty(t, cred.ConfigKeyHash)
}

func TestAuthenticator_DatabaseOutage(t *testing.T) {
	ctx := context.Background()
	down := errors.New("connection refused")
	sessions := newFakeSessions()
	keys := &fakeKeys{valid: map[string]*APIKeyInfo{"sk_db": {ID: "key-1", Name: "ui", Role: RoleOperator}}}
	a := NewAuthenticatorWith(true, []string{"cfg-key"}, keys, sessions)
	token, _, err := a.Login(ctx, "sk_db", SessionTTL)
	require.NoError(t, err)

	keys.err, sessions.lookupErr, sessions.createErr = down, down, down

	_, err = a.ValidateKey(ctx, "sk_db")
	require.ErrorIs(t, err, ErrStoreUnavailable)
	require.ErrorIs(t, err, down)
	assert.NotErrorIs(t, err, ErrInvalidCredentials)

	_, err = a.ValidateKey(ctx, "cfg-key")
	require.NoError(t, err, "config keys do not need the database")
	_, err = a.ValidateKey(ctx, "")
	require.ErrorIs(t, err, ErrInvalidCredentials)

	_, err = a.Session(ctx, token)
	require.ErrorIs(t, err, ErrStoreUnavailable)
	assert.NotErrorIs(t, err, ErrSessionNotFound)
	assert.False(t, a.ValidateSession(ctx, token), "an unchecked session must not count as valid")

	for _, key := range []string{"sk_db", "cfg-key"} {
		_, _, err = a.Login(ctx, key, SessionTTL)
		require.ErrorIs(t, err, ErrStoreUnavailable, key)
	}

	keys.err, sessions.lookupErr, sessions.createErr = nil, nil, nil
	_, err = a.Session(ctx, token)
	assert.NoError(t, err, "the same session works again after the outage")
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

	for _, unknown := range []string{"forged", ""} {
		_, err = a.Session(ctx, unknown)
		assert.ErrorIs(t, err, ErrSessionNotFound)
	}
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

var null = sql.NullString{}

func valid(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

var sessionRowColumns = []string{
	"id", "api_key_id", "name", "config_key_hash", "oidc_issuer", "oidc_subject",
	"display_name", "preferred_username", "role", "created_at", "expires_at",
}

func TestSessionRepository_CreateSession(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	exp := time.Now().Add(time.Hour)

	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ui_sessions")).
		WithArgs("hash-db", valid("key-1"), null, null, null, null, null, null, exp).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ui_sessions")).
		WithArgs("hash-cfg", null, valid("cfghash"), null, null, null, null, null, exp).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO ui_sessions")).
		WithArgs("hash-oidc", null, null, valid("https://idp"), valid("oid-1"), valid("Ada"),
			valid("ada@contoso.example"), valid("operator"), exp).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ctx := context.Background()
	require.NoError(t, repo.CreateSession(ctx, "hash-db", Credential{APIKey: &APIKeyInfo{ID: "key-1"}}, exp))
	require.NoError(t, repo.CreateSession(ctx, "hash-cfg", Credential{ConfigKeyHash: "cfghash"}, exp))
	require.NoError(t, repo.CreateSession(ctx, "hash-oidc", Credential{OIDC: &OIDCIdentity{
		Issuer: "https://idp", Subject: "oid-1", DisplayName: "Ada",
		Username: "ada@contoso.example", Role: RoleOperator,
	}}, exp))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepository_LookupSession(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	now := time.Now()
	exp := now.Add(time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta("FROM ui_sessions s")).
		WithArgs(now, "hash").
		WillReturnRows(sqlmock.NewRows(sessionRowColumns).
			AddRow("s-1", "key-1", "ui", nil, nil, nil, nil, nil, RoleOperator, now, exp))
	mock.ExpectQuery(regexp.QuoteMeta("FROM ui_sessions s")).
		WithArgs(now, "missing").
		WillReturnError(sql.ErrNoRows)

	s, err := repo.LookupSession(context.Background(), "hash", now)
	require.NoError(t, err)
	assert.Equal(t, "s-1", s.ID)
	assert.Equal(t, valid("key-1"), s.APIKeyID)
	assert.Equal(t, valid("ui"), s.APIKeyName)
	assert.False(t, s.ConfigKeyHash.Valid)
	assert.False(t, s.OIDCSubject.Valid)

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

func TestSessionRepository_ListSessions(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	now := time.Now()
	exp := now.Add(time.Hour)

	mock.ExpectQuery(regexp.QuoteMeta("ORDER BY s.created_at DESC")).
		WithArgs(now).
		WillReturnRows(sqlmock.NewRows(sessionRowColumns).
			AddRow("s-2", nil, nil, nil, "https://idp", "oid-1", "Ada", "ada@contoso.example", "admin", now, exp).
			AddRow("s-1", "key-1", "ui", nil, nil, nil, nil, nil, RoleOperator, now, exp))
	mock.ExpectQuery(regexp.QuoteMeta("ORDER BY s.created_at DESC")).
		WithArgs(now).
		WillReturnError(errors.New("db down"))

	got, err := repo.ListSessions(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, valid("oid-1"), got[0].OIDCSubject)
	assert.Equal(t, valid("admin"), got[0].Role)
	assert.Equal(t, valid("ada@contoso.example"), got[0].Username)
	assert.Equal(t, valid("key-1"), got[1].APIKeyID)

	_, err = repo.ListSessions(context.Background(), now)
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionRepository_DeleteSessionByID(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE id = $1")).
		WithArgs("s-1").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE id = $1")).
		WithArgs("s-2").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE id = $1")).
		WithArgs("s-3").WillReturnError(errors.New("db down"))

	ctx := context.Background()
	found, err := repo.DeleteSessionByID(ctx, "s-1")
	require.NoError(t, err)
	assert.True(t, found)
	found, err = repo.DeleteSessionByID(ctx, "s-2")
	require.NoError(t, err)
	assert.False(t, found)
	_, err = repo.DeleteSessionByID(ctx, "s-3")
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// ── OIDC sessions ────────────────────────────────────────────────────────────

const testIssuer = "https://login.example.com/tenant/v2.0"

func oidcIdentity(role string) OIDCIdentity {
	return OIDCIdentity{
		Issuer: testIssuer, Subject: "oid-1", DisplayName: "Ada Lovelace", Username: "ada@contoso.example", Role: role,
	}
}

func TestAuthenticator_LoginOIDC(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator(nil, sessions).WithOIDCIssuer(testIssuer)
	ctx := context.Background()

	token, exp, err := a.LoginOIDC(ctx, oidcIdentity(RoleOperator), RememberedSessionTTL)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(RememberedSessionTTL), exp, time.Minute)

	info, err := a.Session(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, SessionMethodOIDC, info.Method)
	assert.Equal(t, "Ada Lovelace", info.DisplayName)
	assert.Equal(t, RoleOperator, info.Role)
	assert.Equal(t, "oid-1", info.Subject)
	assert.Equal(t, "ada@contoso.example", info.Username)
}

func TestAuthenticator_LoginOIDCRejects(t *testing.T) {
	a := newTestAuthenticator(nil, newFakeSessions()).WithOIDCIssuer(testIssuer)
	ctx := context.Background()

	_, _, err := a.LoginOIDC(ctx, oidcIdentity("superuser"), SessionTTL)
	assert.ErrorIs(t, err, ErrUnknownRole)

	id := oidcIdentity(RoleAdmin)
	id.Subject = ""
	_, _, err = a.LoginOIDC(ctx, id, SessionTTL)
	assert.Error(t, err)

	noDB := NewAuthenticatorWith(true, nil, nil, nil)
	_, _, err = noDB.LoginOIDC(ctx, oidcIdentity(RoleAdmin), SessionTTL)
	assert.ErrorIs(t, err, ErrSessionsUnavailable)
}

func TestAuthenticator_OIDCSessionNeedsConfiguredIssuer(t *testing.T) {
	sessions := newFakeSessions()
	ctx := context.Background()
	token, _, err := newTestAuthenticator(nil, sessions).WithOIDCIssuer(testIssuer).
		LoginOIDC(ctx, oidcIdentity(RoleAdmin), SessionTTL)
	require.NoError(t, err)

	// OIDC turned off, or pointed at another tenant, after a restart.
	assert.False(t, newTestAuthenticator(nil, sessions).ValidateSession(ctx, token))
	assert.False(t, newTestAuthenticator(nil, sessions).WithOIDCIssuer("https://other").ValidateSession(ctx, token))
}

func TestAuthenticator_SessionInfoForKeys(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator([]string{"cfg-key"}, sessions)
	ctx := context.Background()

	dbToken, _, err := a.Login(ctx, "sk_db", SessionTTL)
	require.NoError(t, err)
	info, err := a.Session(ctx, dbToken)
	require.NoError(t, err)
	assert.Equal(t, SessionMethodAPIKey, info.Method)
	assert.Equal(t, "ui", info.DisplayName)
	assert.Equal(t, RoleOperator, info.Role)
	assert.Equal(t, "key-1", info.APIKeyID)

	cfgToken, _, err := a.Login(ctx, "cfg-key", SessionTTL)
	require.NoError(t, err)
	info, err = a.Session(ctx, cfgToken)
	require.NoError(t, err)
	assert.Equal(t, "Config API key", info.DisplayName)
	assert.Equal(t, RoleAdmin, info.Role)
}

func TestAuthenticator_ListAndRevokeSessions(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator([]string{"cfg-key"}, sessions).WithOIDCIssuer(testIssuer)
	ctx := context.Background()

	_, _, err := a.Login(ctx, "sk_db", SessionTTL)
	require.NoError(t, err)
	token, _, err := a.LoginOIDC(ctx, oidcIdentity(RoleReadonly), SessionTTL)
	require.NoError(t, err)
	// A session of a config key that is no longer configured is not listed.
	_, _, err = newTestAuthenticator([]string{"old-key"}, sessions).Login(ctx, "old-key", SessionTTL)
	require.NoError(t, err)

	list, err := a.ListSessions(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 2)

	info, err := a.Session(ctx, token)
	require.NoError(t, err)
	require.NoError(t, a.RevokeSession(ctx, info.ID))
	assert.False(t, a.ValidateSession(ctx, token))
	assert.ErrorIs(t, a.RevokeSession(ctx, info.ID), ErrSessionNotFound)

	sessions.listErr = errors.New("db down")
	_, err = a.ListSessions(ctx)
	assert.Error(t, err)

	empty, err := NewAuthenticatorWith(true, nil, nil, nil).ListSessions(ctx)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

func TestSessionRepository_DeleteOIDCSessions(t *testing.T) {
	repo, mock := newMockSessionRepo(t)
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE oidc_issuer = $1 AND oidc_subject = $2")).
		WithArgs("https://idp", "oid-1").WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM ui_sessions WHERE oidc_issuer = $1")).
		WithArgs("https://idp", "oid-2").WillReturnError(errors.New("db down"))

	n, err := repo.DeleteOIDCSessions(context.Background(), "https://idp", "oid-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	_, err = repo.DeleteOIDCSessions(context.Background(), "https://idp", "oid-2")
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAuthenticator_RevokeUserSessions(t *testing.T) {
	sessions := newFakeSessions()
	a := newTestAuthenticator(nil, sessions).WithOIDCIssuer(testIssuer)
	ctx := context.Background()

	first, _, err := a.LoginOIDC(ctx, oidcIdentity(RoleAdmin), SessionTTL)
	require.NoError(t, err)
	second, _, err := a.LoginOIDC(ctx, oidcIdentity(RoleAdmin), SessionTTL)
	require.NoError(t, err)
	other := oidcIdentity(RoleReadonly)
	other.Subject = "oid-2"
	kept, _, err := a.LoginOIDC(ctx, other, SessionTTL)
	require.NoError(t, err)

	n, err := a.RevokeUserSessions(ctx, "oid-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.False(t, a.ValidateSession(ctx, first))
	assert.False(t, a.ValidateSession(ctx, second))
	assert.True(t, a.ValidateSession(ctx, kept))

	n, err = a.RevokeUserSessions(ctx, "")
	require.NoError(t, err)
	assert.Zero(t, n)

	sessions.deleteErr = errors.New("db down")
	_, err = a.RevokeUserSessions(ctx, "oid-2")
	assert.Error(t, err)

	n, err = newTestAuthenticator(nil, sessions).RevokeUserSessions(ctx, "oid-2")
	require.NoError(t, err)
	assert.Zero(t, n, "nothing to revoke without OIDC configured")
}
