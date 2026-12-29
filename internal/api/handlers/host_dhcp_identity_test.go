package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

func TestPreviewHostUnavailable(t *testing.T) {
	for _, tc := range []struct {
		err     error
		message string
		confirm bool
	}{
		{db.ErrPreviewBusy, "The host is being updated. Try again.", true},
		{db.ErrPreviewTimeout, "The preview timed out. Try again.", true},
		{services.ErrIdentityCatalogUnavailable, services.ErrIdentityCatalogUnavailable.Error(), false},
	} {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		h := NewHostHandler(&stubHostDHCPServicer{}, logger, metrics.NewRegistry()).
			WithHostIdentities(mockHostIdentities{
				preview: func(uuid.UUID, db.HostDecision) (*db.HostDecisionPreview, error) { return nil, tc.err },
			})
		router := mux.NewRouter()
		router.HandleFunc("/hosts/{id}/identity-preview", h.PreviewHostDecision).Methods(http.MethodPost)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hosts/"+uuid.NewString()+"/identity-preview",
			bytes.NewBufferString(`{"action":"same_host","mac":"02:00:00:00:01:02"}`)))
		require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		require.Empty(t, logs.String())
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.Equal(t, tc.message, raw["message"])
		require.Equal(t, tc.confirm, raw["can_confirm"] == true)
	}
}

func TestPreviewHostDecision(t *testing.T) {
	id, other := uuid.New(), uuid.New()
	for _, tc := range []struct {
		body string
		code int
		err  error
	}{
		{`{"action":"merge","source_host_id":"` + other.String() + `"}`, http.StatusOK, nil},
		{`{"action":"merge"}`, http.StatusBadRequest, nil},
		{`{"action":"same_host","mac":"bad"}`, http.StatusBadRequest, nil},
		{`{"action":"new_host","mac":"02:00:00:00:01:02"}`, http.StatusConflict,
			errors.ErrConflictWithReason("host", "owned")},
		{`{"action":"same_host","mac":"02:00:00:00:01:02"}`, http.StatusNotFound,
			errors.ErrNotFoundWithID("host", id.String())},
		{`{"action":"same_host","mac":"02:00:00:00:01:02"}`, http.StatusInternalServerError, assert.AnError},
	} {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{}).WithHostIdentities(mockHostIdentities{
			preview: func(got uuid.UUID, req db.HostDecision) (*db.HostDecisionPreview, error) {
				require.NotEqual(t, http.StatusBadRequest, tc.code)
				require.Equal(t, id, got)
				if tc.err != nil {
					return nil, tc.err
				}
				require.Equal(t, other, *req.SourceHostID)
				return &db.HostDecisionPreview{Result: &db.PreviewHost{IPAddress: "192.0.2.12"}}, nil
			},
		})
		router := mux.NewRouter()
		router.HandleFunc("/hosts/{id}/identity-preview", h.PreviewHostDecision).Methods(http.MethodPost)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hosts/"+id.String()+"/identity-preview",
			bytes.NewBufferString(tc.body)))
		require.Equal(t, tc.code, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		if tc.code == http.StatusOK {
			require.Equal(t, "192.0.2.12", raw["result"].(map[string]any)["ip_address"])
		}
	}
}

type stubHostDHCPServicer struct {
	HostServicer
	ipHistoryFn       func(ctx context.Context, hostID uuid.UUID) ([]db.HostIPHistoryEntry, error)
	macConflictsFn    func(ctx context.Context, hostID uuid.UUID) ([]db.HostMACConflict, error)
	resolveConflictFn func(ctx context.Context, hostID uuid.UUID, mac, action string) (
		*db.ResolveMACConflictResult, error)
	duplicatesFn func(ctx context.Context, hostID uuid.UUID) ([]db.HostDuplicateMatch, error)
	mergeFn      func(ctx context.Context, targetID, sourceID uuid.UUID) (*db.MergeHostResult, error)
	dismissFn    func(ctx context.Context, hostID, otherID uuid.UUID) error
}

func (s *stubHostDHCPServicer) GetHostIPHistory(
	ctx context.Context, hostID uuid.UUID,
) ([]db.HostIPHistoryEntry, error) {
	return s.ipHistoryFn(ctx, hostID)
}

func (s *stubHostDHCPServicer) GetHostMACConflicts(
	ctx context.Context, hostID uuid.UUID,
) ([]db.HostMACConflict, error) {
	return s.macConflictsFn(ctx, hostID)
}

func (s *stubHostDHCPServicer) ResolveHostMACConflict(
	ctx context.Context, hostID uuid.UUID, mac, action string,
) (*db.ResolveMACConflictResult, error) {
	return s.resolveConflictFn(ctx, hostID, mac, action)
}

func (s *stubHostDHCPServicer) GetHostDuplicates(
	ctx context.Context, hostID uuid.UUID,
) ([]db.HostDuplicateMatch, error) {
	return s.duplicatesFn(ctx, hostID)
}

func (s *stubHostDHCPServicer) MergeHosts(
	ctx context.Context, targetID, sourceID uuid.UUID,
) (*db.MergeHostResult, error) {
	return s.mergeFn(ctx, targetID, sourceID)
}

func (s *stubHostDHCPServicer) DismissHostDuplicate(
	ctx context.Context, hostID, otherID uuid.UUID,
) error {
	return s.dismissFn(ctx, hostID, otherID)
}

func newTestHostDHCPHandler(svc HostServicer) *HostHandler {
	return NewHostHandler(svc, slog.Default(), metrics.NewRegistry()).
		WithHostNames(services.NewHostNamer(stubHostIdentities{}, nil))
}

func TestHostHandler_GetHostIPHistory(t *testing.T) {
	hostID := uuid.New()
	now := time.Now().UTC()

	t.Run("200 success with entries", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			ipHistoryFn: func(_ context.Context, id uuid.UUID) ([]db.HostIPHistoryEntry, error) {
				assert.Equal(t, hostID, id)
				return []db.HostIPHistoryEntry{{
					ID: uuid.New(), HostID: id, IPAddress: "192.168.1.50",
					FirstSeen: now, LastSeen: now, IsCurrent: true,
				}}, nil
			},
		})
		r := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/hosts/"+hostID.String()+"/ip-history", http.NoBody),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.GetHostIPHistory(w, r)

		require.Equal(t, http.StatusOK, w.Code)
		var raw []map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.Len(t, raw, 1)
		assert.Equal(t, "192.168.1.50", raw[0]["ip_address"])
		assert.Equal(t, true, raw[0]["is_current"])
	})

	t.Run("200 nil slice encodes as empty array", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			ipHistoryFn: func(_ context.Context, _ uuid.UUID) ([]db.HostIPHistoryEntry, error) { return nil, nil },
		})
		r := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/hosts/"+hostID.String()+"/ip-history", http.NoBody),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.GetHostIPHistory(w, r)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "[]\n", w.Body.String())
	})

	t.Run("400 bad uuid", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{})
		r := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/hosts/bad/ip-history", http.NoBody),
			map[string]string{"id": "bad"})
		w := httptest.NewRecorder()
		h.GetHostIPHistory(w, r)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("404 host not found", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			ipHistoryFn: func(_ context.Context, id uuid.UUID) ([]db.HostIPHistoryEntry, error) {
				return nil, errors.ErrNotFoundWithID("host", id.String())
			},
		})
		r := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/hosts/"+hostID.String()+"/ip-history", http.NoBody),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.GetHostIPHistory(w, r)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestHostHandler_MACConflicts(t *testing.T) {
	hostID := uuid.New()
	newHostID := uuid.New()
	now := time.Now().UTC()
	vendor := "Apple"

	t.Run("GET 200 success", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			macConflictsFn: func(_ context.Context, _ uuid.UUID) ([]db.HostMACConflict, error) {
				return []db.HostMACConflict{{
					HostID: hostID, ReportedMAC: "11:22:33:44:55:66", Vendor: &vendor,
					FirstSeen: now, LastSeen: now,
				}}, nil
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/hosts/"+hostID.String()+"/mac-conflicts", http.NoBody)
		r := mux.SetURLVars(req, map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.GetHostMACConflicts(w, r)

		require.Equal(t, http.StatusOK, w.Code)
		var raw []map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.Len(t, raw, 1)
		assert.Equal(t, "11:22:33:44:55:66", raw[0]["reported_mac"])
	})

	t.Run("POST resolve 200 new_host", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			resolveConflictFn: func(_ context.Context, id uuid.UUID, mac, action string) (
				*db.ResolveMACConflictResult, error,
			) {
				assert.Equal(t, hostID, id)
				assert.Equal(t, "11:22:33:44:55:66", mac)
				assert.Equal(t, db.MACConflictActionNewHost, action)
				return &db.ResolveMACConflictResult{
					Action: action, HostID: id, NewHostID: &newHostID,
				}, nil
			},
		})
		body := bytes.NewBufferString(`{"action":"new_host"}`)
		url := "/hosts/" + hostID.String() + "/mac-conflicts/11:22:33:44:55:66/resolve"
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, url, body),
			map[string]string{"id": hostID.String(), "mac": "11:22:33:44:55:66"},
		)
		w := httptest.NewRecorder()
		h.ResolveHostMACConflict(w, r)

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, "new_host", raw["action"])
		assert.Equal(t, newHostID.String(), raw["new_host_id"])
	})

	t.Run("POST resolve 400 bad json", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/mac-conflicts/11:22:33:44:55:66/resolve",
				bytes.NewBufferString(`{bad`)),
			map[string]string{"id": hostID.String(), "mac": "11:22:33:44:55:66"},
		)
		w := httptest.NewRecorder()
		h.ResolveHostMACConflict(w, r)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("POST resolve 404 conflict missing preserves message", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			resolveConflictFn: func(_ context.Context, _ uuid.UUID, _, _ string) (*db.ResolveMACConflictResult, error) {
				return nil, errors.NewScanError(errors.CodeNotFound, "MAC conflict not found")
			},
		})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/mac-conflicts/11:22:33:44:55:66/resolve",
				bytes.NewBufferString(`{"action":"same_host"}`)),
			map[string]string{"id": hostID.String(), "mac": "11:22:33:44:55:66"},
		)
		w := httptest.NewRecorder()
		h.ResolveHostMACConflict(w, r)
		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.Contains(t, w.Body.String(), "MAC conflict not found")
	})

	t.Run("POST resolve 400 validation error on invalid action or MAC", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			resolveConflictFn: func(_ context.Context, _ uuid.UUID, _, _ string) (*db.ResolveMACConflictResult, error) {
				return nil, errors.NewScanError(errors.CodeValidation, "action must be same_host or new_host")
			},
		})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/mac-conflicts/bad/resolve",
				bytes.NewBufferString(`{"action":"bogus"}`)),
			map[string]string{"id": hostID.String(), "mac": "bad"},
		)
		w := httptest.NewRecorder()
		h.ResolveHostMACConflict(w, r)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("POST resolve 409 conflict when host IP already vacated", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			resolveConflictFn: func(_ context.Context, _ uuid.UUID, _, _ string) (*db.ResolveMACConflictResult, error) {
				return nil, errors.ErrConflictWithReason("host", "host IP was already vacated")
			},
		})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/mac-conflicts/11:22:33:44:55:66/resolve",
				bytes.NewBufferString(`{"action":"new_host"}`)),
			map[string]string{"id": hostID.String(), "mac": "11:22:33:44:55:66"},
		)
		w := httptest.NewRecorder()
		h.ResolveHostMACConflict(w, r)
		assert.Equal(t, http.StatusConflict, w.Code)
	})
}

func TestHostHandler_GetHostDuplicates_DisplayName(t *testing.T) {
	hostID, namedID, unnamedID := uuid.New(), uuid.New(), uuid.New()
	storedHostname := "old.example.test"
	serve := func(names stubHostIdentities) *httptest.ResponseRecorder {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			duplicatesFn: func(_ context.Context, id uuid.UUID) ([]db.HostDuplicateMatch, error) {
				assert.Equal(t, hostID, id)
				return []db.HostDuplicateMatch{
					{
						HostID: namedID, IPAddress: "192.0.2.10", Hostname: &storedHostname,
						Signals: []db.HostDuplicateSignal{{Kind: "name", Values: []string{"shared.example.test"}}},
					},
					{HostID: unnamedID, IPAddress: "192.0.2.11", Signals: []db.HostDuplicateSignal{}},
				}, nil
			},
		}).WithHostNames(services.NewHostNamer(names, nil))
		r := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/hosts/"+hostID.String()+"/duplicates", http.NoBody),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.GetHostDuplicates(w, r)
		return w
	}

	t.Run("resolved name and IP fallback", func(t *testing.T) {
		w := serve(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(namedID), {ID: unnamedID}}})
		require.Equal(t, http.StatusOK, w.Code)
		var raw []map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.Len(t, raw, 2)
		assertPTRNamed(t, raw[0])
		assert.Equal(t, []any{
			map[string]any{"kind": "name", "values": []any{"shared.example.test"}},
		}, raw[0]["signals"])
		assert.Equal(t, "192.0.2.11", raw[1]["display_name"])
		assert.Equal(t, "ip", raw[1]["display_name_source"])
	})

	t.Run("name lookup fails", func(t *testing.T) {
		w := serve(stubHostIdentities{err: assert.AnError})
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}

func TestHostHandler_DuplicatesAndMerge(t *testing.T) {
	hostID := uuid.New()
	otherID := uuid.New()
	now := time.Now().UTC()

	t.Run("GET duplicates 200", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			duplicatesFn: func(_ context.Context, _ uuid.UUID) ([]db.HostDuplicateMatch, error) {
				return []db.HostDuplicateMatch{{
					HostID: otherID, IPAddress: "192.168.1.99", Status: db.HostStatusUp,
					FirstSeen: now, LastSeen: now,
					Signals: []db.HostDuplicateSignal{{Kind: "ssh_key", Values: []string{"SHA256:abc"}}},
				}}, nil
			},
		})
		r := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/hosts/"+hostID.String()+"/duplicates", http.NoBody),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.GetHostDuplicates(w, r)

		require.Equal(t, http.StatusOK, w.Code)
		var raw []map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		require.Len(t, raw, 1)
		assert.Equal(t, otherID.String(), raw[0]["host_id"])
	})

	t.Run("POST merge 200", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			mergeFn: func(_ context.Context, target, source uuid.UUID) (*db.MergeHostResult, error) {
				assert.Equal(t, hostID, target)
				assert.Equal(t, otherID, source)
				return &db.MergeHostResult{TargetHostID: target, SourceHostID: source}, nil
			},
		})
		body := bytes.NewBufferString(`{"source_host_id":"` + otherID.String() + `"}`)
		r := mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/merge", body),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.MergeHosts(w, r)

		require.Equal(t, http.StatusOK, w.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		assert.Equal(t, hostID.String(), raw["target_host_id"])
		assert.Equal(t, otherID.String(), raw["source_host_id"])
	})

	t.Run("POST merge 400 invalid source_host_id", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{})
		r := mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/merge",
			bytes.NewBufferString(`{"source_host_id":"nope"}`)),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.MergeHosts(w, r)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("POST merge 404 source host not found", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			mergeFn: func(_ context.Context, _, source uuid.UUID) (*db.MergeHostResult, error) {
				return nil, errors.ErrNotFoundWithID("host", source.String())
			},
		})
		body := bytes.NewBufferString(`{"source_host_id":"` + otherID.String() + `"}`)
		r := mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/merge", body),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.MergeHosts(w, r)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("POST merge 500 hides the database error", func(t *testing.T) {
		failure := errors.NewDatabaseError(errors.CodeDatabaseQuery, "Database operation failed: lock hosts for merge")
		failure.Cause = stderrors.New("sql: Scan error on column index 4")
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			mergeFn: func(context.Context, uuid.UUID, uuid.UUID) (*db.MergeHostResult, error) { return nil, failure },
		})
		body := bytes.NewBufferString(`{"source_host_id":"` + otherID.String() + `"}`)
		r := mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/merge", body),
			map[string]string{"id": hostID.String()})
		w := httptest.NewRecorder()
		h.MergeHosts(w, r)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "lock hosts for merge")
		assert.NotContains(t, w.Body.String(), "Scan error")
	})

	t.Run("POST dismiss 204", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			dismissFn: func(_ context.Context, id, other uuid.UUID) error {
				assert.Equal(t, hostID, id)
				assert.Equal(t, otherID, other)
				return nil
			},
		})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/duplicates/"+otherID.String()+"/dismiss",
				http.NoBody),
			map[string]string{"id": hostID.String(), "otherId": otherID.String()},
		)
		w := httptest.NewRecorder()
		h.DismissHostDuplicate(w, r)
		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("POST dismiss 404 host not found", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{
			dismissFn: func(_ context.Context, _, other uuid.UUID) error {
				return errors.ErrNotFoundWithID("host", other.String())
			},
		})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/duplicates/"+otherID.String()+"/dismiss",
				http.NoBody),
			map[string]string{"id": hostID.String(), "otherId": otherID.String()},
		)
		w := httptest.NewRecorder()
		h.DismissHostDuplicate(w, r)
		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("POST dismiss 400 invalid otherId", func(t *testing.T) {
		h := newTestHostDHCPHandler(&stubHostDHCPServicer{})
		r := mux.SetURLVars(
			httptest.NewRequest(http.MethodPost, "/hosts/"+hostID.String()+"/duplicates/bad/dismiss", http.NoBody),
			map[string]string{"id": hostID.String(), "otherId": "bad"},
		)
		w := httptest.NewRecorder()
		h.DismissHostDuplicate(w, r)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}
