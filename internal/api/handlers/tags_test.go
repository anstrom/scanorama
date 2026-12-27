package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// newTagsRouter wires all tag endpoints onto a dedicated mux.Router.
// /hosts/bulk/tags is registered before /hosts/{id}/tags so gorilla/mux
// matches the literal "bulk" segment first when the method is POST.
func newTagsRouter(h *HostHandler) *mux.Router {
	r := mux.NewRouter()
	r.HandleFunc("/tags", h.ListTags).Methods("GET")
	r.HandleFunc("/hosts/bulk/tags", h.BulkUpdateTags).Methods("POST")
	r.HandleFunc("/hosts/{id}/tags", h.ReplaceHostTags).Methods("PUT")
	r.HandleFunc("/hosts/{id}/tags", h.AddHostTags).Methods("POST")
	r.HandleFunc("/hosts/{id}/tags", h.DeleteHostTags).Methods("DELETE")
	return r
}

// ── normaliseTags ─────────────────────────────────────────────────────────────

func TestNormaliseTags(t *testing.T) {
	cases := []struct {
		name  string
		input []string
		want  []string
	}{
		{
			name:  "nil input returns empty slice",
			input: nil,
			want:  []string{},
		},
		{
			name:  "clean tags unchanged",
			input: []string{"prod", "web"},
			want:  []string{"prod", "web"},
		},
		{
			name:  "whitespace trimmed",
			input: []string{"  prod  ", " web"},
			want:  []string{"prod", "web"},
		},
		{
			name:  "empty strings removed",
			input: []string{"prod", "", "  ", "web"},
			want:  []string{"prod", "web"},
		},
		{
			name:  "all-empty input gives empty slice",
			input: []string{"", "  "},
			want:  []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normaliseTags(tc.input)
			assert.Equal(t, tc.want, got)
		})
	}
}

// ── validateTagList ───────────────────────────────────────────────────────────

func TestValidateTagList(t *testing.T) {
	cases := []struct {
		name    string
		tags    []string
		wantErr string // substring that must appear in error; empty means no error expected
	}{
		{
			name: "valid tags",
			tags: []string{"prod", "web", "staging"},
		},
		{
			name: "empty list is valid",
			tags: []string{},
		},
		{
			name:    "duplicate tags rejected",
			tags:    []string{"prod", "web", "prod"},
			wantErr: "duplicate",
		},
		{
			name: "mix of valid tags",
			tags: []string{"prod", "staging", "web", "backend", "k8s"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateTagList(tc.tags)
			if tc.wantErr == "" {
				assert.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			}
		})
	}
}

// ── ListTags ──────────────────────────────────────────────────────────────────

func TestListTags_ReturnsTagList(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		ListTags(gomock.Any()).
		Return([]string{"prod", "web"}, nil)

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/tags", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	tags, ok := resp["tags"].([]interface{})
	require.True(t, ok, "expected 'tags' key with JSON array value")
	require.Len(t, tags, 2)
	assert.Equal(t, "prod", tags[0])
	assert.Equal(t, "web", tags[1])
}

func TestListTags_EmptyWhenNoTags(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		ListTags(gomock.Any()).
		Return([]string{}, nil)

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/tags", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	// Must decode as an array (not null) even when there are no tags.
	tags, ok := resp["tags"].([]interface{})
	require.True(t, ok, "empty tag list must serialize as [] not null")
	assert.Empty(t, tags)
}

func TestListTags_ServiceError(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		ListTags(gomock.Any()).
		Return(nil, fmt.Errorf("database unavailable"))

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/tags", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// A client that goes away is not a server error on the tag endpoints either.
func TestTagEndpoints_ClientCanceled(t *testing.T) {
	canceled := fmt.Errorf("query tags: %w", context.Canceled)
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		expect func(*mocks.MockHostServicer)
	}{
		{name: "list", method: http.MethodGet, path: "/tags", expect: func(svc *mocks.MockHostServicer) {
			svc.EXPECT().ListTags(gomock.Any()).Return(nil, canceled)
		}},
		{name: "bulk", method: http.MethodPost, path: "/hosts/bulk/tags",
			body: `{"host_ids":["` + uuid.NewString() + `"],"tags":["prod"],"action":"add"}`,
			expect: func(svc *mocks.MockHostServicer) {
				svc.EXPECT().BulkUpdateTags(gomock.Any(), gomock.Any(), gomock.Any(), "add").
					Return(int64(0), canceled)
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, svc, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			tt.expect(svc)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)).WithContext(ctx)
			w := httptest.NewRecorder()

			newTagsRouter(h).ServeHTTP(w, req)

			assert.Equal(t, statusClientClosedRequest, w.Code)
		})
	}
}

// ── ReplaceHostTags ───────────────────────────────────────────────────────────

func TestReplaceHostTags_Valid(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	host := makeHost(id, "10.0.0.1")

	svc.EXPECT().UpdateHostTags(gomock.Any(), id, gomock.Any()).Return(nil)
	svc.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)

	r := newTagsRouter(h)
	body := bytes.NewBufferString(`{"tags":["prod"]}`)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/hosts/%s/tags", id), body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, id.String(), resp["id"])
}

func TestReplaceHostTags_InvalidUUID(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPut, "/hosts/not-a-uuid/tags",
		bytes.NewBufferString(`{"tags":["prod"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestReplaceHostTags_InvalidBody(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/hosts/%s/tags", id),
		bytes.NewBufferString(`{invalid json}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// The repository checks the tag limits, as they depend on the stored tags. The
// handlers pass long lists on, so that an over-limit host can be sent a list
// that only removes tags, and answer a refusal with 400.
func TestHostWrites_TagLimitRefused(t *testing.T) {
	id := uuid.New()
	tags := make([]string, db.MaxHostTagCount+1)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag%03d", i)
	}
	list, err := json.Marshal(tags)
	require.NoError(t, err)
	single := fmt.Sprintf("/hosts/%s", id)
	refusal := errors.NewScanError(errors.CodeValidation, "too many tags: the host would have 101, maximum is 100")
	bulk := func(action string) string {
		return fmt.Sprintf(`{"host_ids":[%q],"tags":%s,"action":%q}`, id, list, action)
	}
	body := fmt.Sprintf(`{"tags":%s}`, list)

	tests := []struct {
		name, method, path, body string
		expect                   func(*mocks.MockHostServicer)
	}{
		{"create", http.MethodPost, "/hosts", fmt.Sprintf(`{"ip_address":"192.0.2.1","tags":%s}`, list),
			func(svc *mocks.MockHostServicer) {
				svc.EXPECT().CreateHost(gomock.Any(), gomock.Any()).Return(nil, refusal)
			}},
		{"update", http.MethodPut, single, body, func(svc *mocks.MockHostServicer) {
			svc.EXPECT().UpdateHost(gomock.Any(), id, db.UpdateHostInput{Tags: &tags}).Return(nil, refusal)
		}},
		{"replace", http.MethodPut, single + "/tags", body, func(svc *mocks.MockHostServicer) {
			svc.EXPECT().UpdateHostTags(gomock.Any(), id, tags).Return(refusal)
		}},
		{"add", http.MethodPost, single + "/tags", body, func(svc *mocks.MockHostServicer) {
			svc.EXPECT().AddHostTags(gomock.Any(), id, tags).Return(refusal)
		}},
		{"bulk add", http.MethodPost, "/hosts/bulk/tags", bulk("add"), func(svc *mocks.MockHostServicer) {
			svc.EXPECT().BulkUpdateTags(gomock.Any(), []uuid.UUID{id}, tags, "add").
				Return(int64(0), fmt.Errorf("host %s: %w", id, refusal))
		}},
		{"bulk set", http.MethodPost, "/hosts/bulk/tags", bulk("set"), func(svc *mocks.MockHostServicer) {
			svc.EXPECT().BulkUpdateTags(gomock.Any(), []uuid.UUID{id}, tags, "set").Return(int64(0), refusal)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, svc, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			tt.expect(svc)
			router := newTagsRouter(h)
			router.HandleFunc("/hosts", h.CreateHost).Methods(http.MethodPost)
			router.HandleFunc("/hosts/{id}", h.UpdateHost).Methods(http.MethodPut)
			w := httptest.NewRecorder()

			router.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)))

			assert.Equal(t, http.StatusBadRequest, w.Code)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Contains(t, raw["message"], "too many tags")
		})
	}
}

func TestReplaceHostTags_DuplicateTags(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/hosts/%s/tags", id),
		bytes.NewBufferString(`{"tags":["prod","web","prod"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Contains(t, resp["message"], "duplicate")
}

func TestReplaceHostTags_HostNotFound(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	svc.EXPECT().
		UpdateHostTags(gomock.Any(), id, gomock.Any()).
		Return(errors.ErrNotFoundWithID("host", id.String()))

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/hosts/%s/tags", id),
		bytes.NewBufferString(`{"tags":["prod"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ── AddHostTags ───────────────────────────────────────────────────────────────

func TestAddHostTags_Valid(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	host := makeHost(id, "10.0.0.2")

	svc.EXPECT().AddHostTags(gomock.Any(), id, gomock.Any()).Return(nil)
	svc.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/hosts/%s/tags", id),
		bytes.NewBufferString(`{"tags":["new-tag"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAddHostTags_InvalidUUID(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPost, "/hosts/not-a-uuid/tags",
		bytes.NewBufferString(`{"tags":["new-tag"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAddHostTags_EmptyTagsFiltered(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	host := makeHost(id, "10.0.0.3")

	// After normalisation, only "valid-tag" survives; the whitespace-only entry
	// is stripped before the service call.
	svc.EXPECT().
		AddHostTags(gomock.Any(), id, []string{"valid-tag"}).
		Return(nil)
	svc.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/hosts/%s/tags", id),
		bytes.NewBufferString(`{"tags":["  ","valid-tag"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// ── DeleteHostTags ────────────────────────────────────────────────────────────

func TestDeleteHostTags_Valid(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	host := makeHost(id, "10.0.0.4")

	svc.EXPECT().RemoveHostTags(gomock.Any(), id, gomock.Any()).Return(nil)
	svc.EXPECT().GetHost(gomock.Any(), id).Return(host, nil)

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/hosts/%s/tags", id),
		bytes.NewBufferString(`{"tags":["prod"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDeleteHostTags_InvalidUUID(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodDelete, "/hosts/not-a-uuid/tags",
		bytes.NewBufferString(`{"tags":["prod"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── BulkUpdateTags ────────────────────────────────────────────────────────────

func TestBulkUpdateTags_AddAction(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id1 := uuid.New()
	id2 := uuid.New()

	svc.EXPECT().
		BulkUpdateTags(gomock.Any(), gomock.Any(), []string{"prod"}, "add").
		Return(int64(2), nil)

	r := newTagsRouter(h)
	body := fmt.Sprintf(`{"host_ids":[%q,%q],"tags":["prod"],"action":"add"}`, id1, id2)
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, float64(2), resp["updated"])
	assert.Equal(t, "add", resp["action"])
}

// #1311: the count is the number of hosts the store matched, not the number
// of IDs sent, so unknown and repeated IDs do not count.
func TestBulkUpdateTags_ReportsMatchedHostsNotRequestedIDs(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	known := uuid.New()
	missing1, missing2 := uuid.New(), uuid.New()

	svc.EXPECT().
		BulkUpdateTags(gomock.Any(), []uuid.UUID{known, known, missing1, missing2}, []string{"prod"}, "add").
		Return(int64(1), nil)

	body := fmt.Sprintf(`{"host_ids":[%q,%q,%q,%q],"tags":["prod"],"action":"add"}`, known, known, missing1, missing2)
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags", strings.NewReader(body))
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, float64(1), raw["updated"])
	assert.Equal(t, "add", raw["action"])
}

func TestBulkUpdateTags_NoHostMatched(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		BulkUpdateTags(gomock.Any(), gomock.Any(), gomock.Any(), "set").
		Return(int64(0), nil)

	body := fmt.Sprintf(`{"host_ids":[%q,%q,%q],"tags":["x"],"action":"set"}`, uuid.New(), uuid.New(), uuid.New())
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags", strings.NewReader(body))
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, float64(0), raw["updated"])
}

func TestBulkUpdateTags_InvalidAction(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	r := newTagsRouter(h)
	body := fmt.Sprintf(`{"host_ids":[%q],"tags":["prod"],"action":"nuke"}`, id)
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBulkUpdateTags_EmptyHostIDs(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags",
		bytes.NewBufferString(`{"host_ids":[],"tags":["prod"],"action":"set"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBulkUpdateTags_InvalidHostIDFormat(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	r := newTagsRouter(h)
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags",
		bytes.NewBufferString(`{"host_ids":["not-a-uuid"],"tags":["prod"],"action":"add"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBulkUpdateTags_SetAction(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id1 := uuid.New()
	id2 := uuid.New()
	id3 := uuid.New()

	svc.EXPECT().
		BulkUpdateTags(gomock.Any(), gomock.Any(), gomock.Any(), "set").
		Return(int64(3), nil)

	r := newTagsRouter(h)
	body := fmt.Sprintf(`{"host_ids":[%q,%q,%q],"tags":["infra"],"action":"set"}`, id1, id2, id3)
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, float64(3), resp["updated"])
	assert.Equal(t, "set", resp["action"])
}

func TestListTags_NilResultBecomesEmptyArray(t *testing.T) {
	h, mock, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	// Service returns nil (no tags in DB yet) — handler must serialize as [].
	mock.EXPECT().ListTags(gomock.Any()).Return(nil, nil)

	r := httptest.NewRequest(http.MethodGet, "/tags", nil)
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, r)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	tags, ok := resp["tags"].([]interface{})
	require.True(t, ok, "tags must be a JSON array, got: %T", resp["tags"])
	assert.Empty(t, tags)
}

func TestDeleteHostTags_InvalidBody(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	r := httptest.NewRequest(http.MethodDelete, "/hosts/"+id.String()+"/tags",
		strings.NewReader("{not valid json}"))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, r)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestDeleteHostTags_ServiceError(t *testing.T) {
	h, mock, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	mock.EXPECT().RemoveHostTags(gomock.Any(), id, gomock.Any()).
		Return(fmt.Errorf("db timeout"))

	body := strings.NewReader(`{"tags":["prod"]}`)
	r := httptest.NewRequest(http.MethodDelete, "/hosts/"+id.String()+"/tags", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, r)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestBulkUpdateTags_ServiceError(t *testing.T) {
	h, mock, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	mock.EXPECT().BulkUpdateTags(gomock.Any(), gomock.Any(), gomock.Any(), "set").
		Return(int64(0), fmt.Errorf("bulk update failed"))

	body := fmt.Sprintf(`{"host_ids":[%q],"tags":["prod"],"action":"set"}`, id)
	r := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, r)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestApplyTagsOp_GetHostFailsAfterSuccessfulUpdate(t *testing.T) {
	h, mock, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	// Tag update succeeds but GetHost fails (e.g. race condition / DB issue).
	mock.EXPECT().UpdateHostTags(gomock.Any(), id, gomock.Any()).Return(nil)
	mock.EXPECT().GetHost(gomock.Any(), id).Return(nil, fmt.Errorf("db error"))

	body := strings.NewReader(`{"tags":["prod"]}`)
	r := httptest.NewRequest(http.MethodPut, "/hosts/"+id.String()+"/tags", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newTagsRouter(h).ServeHTTP(w, r)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestAutomaticTagCannotBeAssignedManually(t *testing.T) {
	tags := []string{" Slow-SCAN "}
	h := &HostHandler{}
	for _, err := range []error{
		validateTagList(tags),
		h.validateHostRequest(&HostRequest{IP: "192.0.2.1", Tags: tags}),
		validateHostUpdateRequest(&HostUpdateRequest{Tags: &tags}),
	} {
		require.ErrorContains(t, err, "assigned automatically")
	}
}

// The same tag in two cases is one tag: "add" takes it once, and replacing the
// list refuses it as it refuses an exact repeat (#1954).
func TestTagEndpoints_FoldCase(t *testing.T) {
	id := uuid.New()
	single := fmt.Sprintf("/hosts/%s/tags", id)
	const bulk = "/hosts/bulk/tags"
	bulkBody := func(tags, action string) string {
		return fmt.Sprintf(`{"host_ids":[%q],"tags":%s,"action":%q}`, id, tags, action)
	}
	folded := []string{"web", "db"}
	tests := []struct {
		name, method, path, body string
		expect                   func(*mocks.MockHostServicer)
		wantErr                  string
	}{
		{name: "add", method: http.MethodPost, path: single, body: `{"tags":["Web"," WEB ","db","web"]}`,
			expect: func(svc *mocks.MockHostServicer) {
				svc.EXPECT().AddHostTags(gomock.Any(), id, folded).Return(nil)
				svc.EXPECT().GetHost(gomock.Any(), id).Return(makeHost(id, "192.0.2.1"), nil)
			}},
		{name: "remove", method: http.MethodDelete, path: single, body: `{"tags":["Web","web"]}`,
			expect: func(svc *mocks.MockHostServicer) {
				svc.EXPECT().RemoveHostTags(gomock.Any(), id, []string{"Web", "web"}).Return(nil)
				svc.EXPECT().GetHost(gomock.Any(), id).Return(makeHost(id, "192.0.2.1"), nil)
			}},
		{name: "replace", method: http.MethodPut, path: single, body: `{"tags":["Web","DB"]}`,
			expect: func(svc *mocks.MockHostServicer) {
				svc.EXPECT().UpdateHostTags(gomock.Any(), id, folded).Return(nil)
				svc.EXPECT().GetHost(gomock.Any(), id).Return(makeHost(id, "192.0.2.1"), nil)
			}},
		{name: "replace with a repeat", method: http.MethodPut, path: single, body: `{"tags":["Web","web"]}`,
			wantErr: `duplicate tag \"web\"`},
		{name: "bulk add", method: http.MethodPost, path: bulk, body: bulkBody(`["Web","WEB","db"]`, "add"),
			expect: func(svc *mocks.MockHostServicer) {
				svc.EXPECT().BulkUpdateTags(gomock.Any(), []uuid.UUID{id}, folded, "add").Return(int64(1), nil)
			}},
		{name: "bulk remove", method: http.MethodPost, path: bulk, body: bulkBody(`["Web","WEB"]`, "remove"),
			expect: func(svc *mocks.MockHostServicer) {
				svc.EXPECT().BulkUpdateTags(gomock.Any(), []uuid.UUID{id}, []string{"web"}, "remove").
					Return(int64(1), nil)
			}},
		{name: "bulk set with a repeat", method: http.MethodPost, path: bulk, body: bulkBody(`["Web","WEB"]`, "set"),
			wantErr: `duplicate tag \"web\"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, svc, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			if tt.expect != nil {
				tt.expect(svc)
			}
			w := httptest.NewRecorder()
			newTagsRouter(h).ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)))

			if tt.wantErr == "" {
				assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
				return
			}
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), tt.wantErr)
		})
	}
}

func TestBulkUpdateTags_HostIDLimit(t *testing.T) {
	tests := []struct {
		name       string
		count      int
		wantStatus int
	}{
		{name: "at the limit", count: maxBulkHostIDs, wantStatus: http.StatusOK},
		{name: "over the limit", count: maxBulkHostIDs + 1, wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, svc, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			if tt.wantStatus == http.StatusOK {
				svc.EXPECT().
					BulkUpdateTags(gomock.Any(), gomock.Len(tt.count), []string{"prod"}, "add").
					Return(int64(tt.count), nil)
			}
			ids := make([]uuid.UUID, tt.count)
			for i := range ids {
				ids[i] = uuid.New()
			}
			body, err := json.Marshal(map[string]any{"host_ids": ids, "tags": []string{"prod"}, "action": "add"})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags", bytes.NewReader(body))
			w := httptest.NewRecorder()

			newTagsRouter(h).ServeHTTP(w, req)

			assert.Equal(t, tt.wantStatus, w.Code, w.Body.String())
		})
	}
}

// Adding no tags made array_agg return NULL for a host without tags (#1438).
func TestAddTags_EmptyListRejected(t *testing.T) {
	id := uuid.New()
	tests := []struct {
		name string
		path string
		body string
	}{
		{
			name: "bulk add",
			path: "/hosts/bulk/tags",
			body: fmt.Sprintf(`{"host_ids":[%q],"tags":[],"action":"add"}`, id),
		},
		{
			name: "bulk add of blank tags",
			path: "/hosts/bulk/tags",
			body: fmt.Sprintf(`{"host_ids":[%q],"tags":["  "],"action":"add"}`, id),
		},
		{name: "single host add", path: fmt.Sprintf("/hosts/%s/tags", id), body: `{"tags":[]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			req := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))
			w := httptest.NewRecorder()

			newTagsRouter(h).ServeHTTP(w, req)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "tags must not be empty")
		})
	}
}

func TestBulkUpdateTags_SetEmptyListClearsTags(t *testing.T) {
	h, svc, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	svc.EXPECT().
		BulkUpdateTags(gomock.Any(), gomock.Any(), []string{}, "set").
		Return(int64(1), nil)
	body := fmt.Sprintf(`{"host_ids":[%q],"tags":[],"action":"set"}`, uuid.New())
	req := httptest.NewRequest(http.MethodPost, "/hosts/bulk/tags", strings.NewReader(body))
	w := httptest.NewRecorder()

	newTagsRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
