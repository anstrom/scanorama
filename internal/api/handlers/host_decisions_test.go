package handlers

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	scanerrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/services"
)

const decisionPath = "/hosts/{id}/identity/decisions"
const selectBody = `{"action":"select","kind":"software","scope":{"type":"endpoint","address":"192.0.2.1",
"port":443,"transport":"tcp","virtual_host":"a.example"},"product_id":"plex","version":"1","edition":"Pro",
"build":"2","reason":"a note","supersedes":[]}`

func serveDecision(t *testing.T, h *HostHandler, method, path, body string, status int) map[string]any {
	t.Helper()
	router := mux.NewRouter()
	router.HandleFunc(decisionPath, h.DecideHostIdentity).Methods(http.MethodPost)
	router.HandleFunc(decisionPath, h.ListHostDecisions).Methods(http.MethodGet)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	require.Equal(t, status, w.Code, w.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	return got
}

func TestDecideHostIdentity(t *testing.T) {
	h, hosts, _ := newHostHandlerWithMock(t)
	id := uuid.New()
	hosts.EXPECT().GetHost(gomock.Any(), id).Return(makeHost(id, "192.0.2.1"), nil)
	writes := 0
	h.WithHostIdentities(mockHostIdentities{decide: func(host uuid.UUID, d identity.OperatorDecision) error {
		writes++
		assert.Equal(t, id, host)
		assert.Equal(t, identity.OperatorDecision{
			Action: identity.ActionSelect, Kind: productcatalog.Software, Target: identity.Target{ProductID: "plex"},
			Scope: identity.EndpointScope(identity.Endpoint{
				Address: "192.0.2.1", Transport: "tcp", Port: 443, VirtualHost: "a.example",
			}),
			Release: identity.Release{Version: "1", Edition: "Pro", Build: "2"},
			Reason:  "a note", Supersedes: []string{},
		}, d)
		return nil
	}})
	got := serveDecision(t, h, http.MethodPost, strings.ReplaceAll(decisionPath, "{id}", id.String()), selectBody, 200)
	assert.Equal(t, 1, writes)
	assert.Equal(t, id.String(), got["id"])
	assert.Equal(t, "192.0.2.1", got["ip_address"])
	view := got["identity"].(map[string]any)
	assert.Empty(t, view["reason"])
	assert.Equal(t, []any{}, view["software"])
	assert.Equal(t, []any{}, view["os"].(map[string]any)["stated"])
	hardware := view["hardware"].(map[string]any)
	for _, key := range []string{"label", "product_id", "source", "evidence"} {
		assert.Contains(t, hardware, key)
		assert.Nil(t, hardware[key])
	}
	for _, key := range []string{"choices", "suggestions", "rejected", "decision_ids"} {
		assert.Equal(t, []any{}, hardware[key])
	}
}

func TestDecideHostOS(t *testing.T) {
	h, hosts, _ := newHostHandlerWithMock(t)
	id := uuid.New()
	path := strings.ReplaceAll(decisionPath, "{id}", id.String())
	hosts.EXPECT().GetHost(gomock.Any(), id).Return(makeHost(id, "192.0.2.1"), nil)
	h.WithHostIdentities(mockHostIdentities{decide: func(host uuid.UUID, d identity.OperatorDecision) error {
		assert.Equal(t, id, host)
		assert.True(t, d.IsOSPin())
		assert.Equal(t, identity.Release{Family: "Linux", Version: "12"}, d.Release)
		assert.Equal(t, "debian", d.Target.ProductID)
		assert.Equal(t, "installed", d.Reason)
		return nil
	}})
	const body = `{"action":"select","kind":"os","scope":{"type":"host"},"product_id":"debian",
		"supersedes":[],"family":"Linux","version":"12","reason":" installed "}`
	serveDecision(t, h, http.MethodPost, path, body, 200)
	serveDecision(t, h, http.MethodPost, path, strings.ReplaceAll(body, "Linux", ""), 400)
}

func TestListHostDecisions(t *testing.T) {
	h, _, _ := newHostHandlerWithMock(t)
	id := uuid.New()
	h.WithHostIdentities(mockHostIdentities{history: func(
		host uuid.UUID, offset, limit int,
	) ([]services.DecisionRecord, int, error) {
		assert.Equal(t, id, host)
		assert.Equal(t, 2, offset)
		assert.Equal(t, 2, limit)
		return []services.DecisionRecord{
			{StoredDecision: db.StoredDecision{OperatorDecision: identity.OperatorDecision{
				ID: "undo", Action: identity.ActionRevoke, Supersedes: []string{"d1"},
			}}},
			{StoredDecision: db.StoredDecision{State: identity.DecisionRevoked,
				OperatorDecision: identity.OperatorDecision{
					ID: "d1", Action: identity.ActionSelect, Kind: productcatalog.Hardware, Scope: identity.HostScope(),
					Target: identity.Target{Label: "Player"}, Reason: "a note",
				}}, Label: "Player"},
		}, 5, nil
	}})
	path := strings.ReplaceAll(decisionPath, "{id}", id.String()) + "?page=2&page_size=2"
	got := serveDecision(t, h, http.MethodGet, path, "", 200)
	assert.Equal(t, map[string]any{
		"page": 2.0, "page_size": 2.0, "total_items": 5.0, "total_pages": 3.0,
	}, got["pagination"])
	rows := got["data"].([]any)
	require.Len(t, rows, 2)
	undo := rows[0].(map[string]any)
	assert.Equal(t, "revoke", undo["action"])
	assert.Equal(t, []any{"d1"}, undo["supersedes"])
	keys := []string{"state", "kind", "scope", "product_id", "label", "family", "version", "edition", "build"}
	for _, key := range keys {
		assert.Contains(t, undo, key)
		assert.Nil(t, undo[key])
	}
	d := rows[1].(map[string]any)
	assert.Equal(t, "revoked", d["state"])
	assert.Equal(t, "a note", d["reason"])
	assert.Equal(t, "Player", d["label"])
	assert.Equal(t, []any{}, d["supersedes"])
	assert.Equal(t, map[string]any{"type": "host"}, d["scope"])
	assert.Contains(t, d, "decided_at")
}

func TestHostDecisionBadInput(t *testing.T) {
	h, _, _ := newHostHandlerWithMock(t)
	path := strings.ReplaceAll(decisionPath, "{id}", uuid.NewString())
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		serveDecision(t, h, method, strings.ReplaceAll(decisionPath, "{id}", "bad"), "", 400)
	}
	queries := []string{"page=-1", "page_size=-2", "page=x", "page_size=x", fmt.Sprintf("page=%d", math.MaxInt)}
	for _, q := range queries {
		serveDecision(t, h, http.MethodGet, path+"?"+q, "", 400)
	}
	for _, body := range []string{"", "{", "{} {}", `{"id":"extra"}`, `{"scope":{"extra":true}}`} {
		serveDecision(t, h, http.MethodPost, path, body, 400)
	}
	serveDecision(t, h, http.MethodPost, path, strings.Repeat(" ", int(DefaultMaxRequestBodySize)+1), 413)
}

func TestHostDecisionErrors(t *testing.T) {
	h, _, _ := newHostHandlerWithMock(t)
	path := strings.ReplaceAll(decisionPath, "{id}", uuid.NewString())
	for _, tc := range []struct {
		err    error
		status int
	}{
		{scanerrors.NewScanError(scanerrors.CodeValidation, "bad decision"), 400},
		{scanerrors.ErrNotFoundWithID("host", "unknown"), 404},
		{fmt.Errorf("hidden: %w", services.ErrIdentityCatalogUnavailable), 503},
		{services.ErrHostRepositoryUnavailable, 503},
		{fmt.Errorf("hidden"), 500},
		{&db.DecisionConflictError{Current: []string{"d1"}}, 409},
		{&db.DecisionConflictError{}, 409},
	} {
		h.WithHostIdentities(mockHostIdentities{
			decide:  func(uuid.UUID, identity.OperatorDecision) error { return tc.err },
			history: func(uuid.UUID, int, int) ([]services.DecisionRecord, int, error) { return nil, 0, tc.err },
		})
		got := serveDecision(t, h, http.MethodPost, path, selectBody, tc.status)
		assert.NotContains(t, got["message"], "hidden")
		if conflict, ok := tc.err.(*db.DecisionConflictError); ok {
			expected := make([]any, 0)
			for _, id := range conflict.Current {
				expected = append(expected, id)
			}
			assert.Equal(t, expected, got["current_decision_ids"])
			continue
		}
		assert.NotContains(t, got, "current_decision_ids")
		got = serveDecision(t, h, http.MethodGet, path, "", tc.status)
		assert.NotContains(t, got["message"], "hidden")
	}
	h.WithHostIdentities(nil)
	serveDecision(t, h, http.MethodGet, path, "", 503)
	serveDecision(t, h, http.MethodPost, path, selectBody, 503)
}
