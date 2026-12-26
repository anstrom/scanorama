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
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

// ── helpers ───────────────────────────────────────────────────────────────────

func newGroupHandlerWithMock(t *testing.T) (*GroupHandler, *mocks.MockGroupServicer, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)
	svc := mocks.NewMockGroupServicer(ctrl)
	h := NewGroupHandler(svc, createTestLogger(), metrics.NewRegistry()).
		WithHostNames(services.NewHostNamer(stubHostIdentities{}, nil))
	return h, svc, ctrl
}

func newGroupRouter(h *GroupHandler) *mux.Router {
	r := mux.NewRouter()
	r.HandleFunc("/groups", h.ListGroups).Methods("GET")
	r.HandleFunc("/groups", h.CreateGroup).Methods("POST")
	r.HandleFunc("/groups/{id}", h.GetGroup).Methods("GET")
	r.HandleFunc("/groups/{id}", h.UpdateGroup).Methods("PUT")
	r.HandleFunc("/groups/{id}", h.DeleteGroup).Methods("DELETE")
	r.HandleFunc("/groups/{id}/hosts", h.ListGroupMembers).Methods("GET")
	r.HandleFunc("/groups/{id}/hosts", h.AddGroupMembers).Methods("POST")
	r.HandleFunc("/groups/{id}/hosts", h.RemoveGroupMembers).Methods("DELETE")
	return r
}

func makeGroup(id uuid.UUID, name string) *db.HostGroup {
	return &db.HostGroup{
		ID:          id,
		Name:        name,
		Description: "test group",
		Color:       "#3b82f6",
		MemberCount: 0,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
}

// ── ListGroups ────────────────────────────────────────────────────────────────

func TestListGroups_ReturnsGroups(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id1 := uuid.New()
	id2 := uuid.New()
	g1 := makeGroup(id1, "infra")
	g2 := makeGroup(id2, "web")

	svc.EXPECT().
		ListGroups(gomock.Any()).
		Return([]*db.HostGroup{g1, g2}, nil)

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/groups", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	groups, ok := resp["groups"].([]interface{})
	require.True(t, ok, "expected 'groups' key with a JSON array value")
	require.Len(t, groups, 2)
	assert.Equal(t, float64(2), resp["total"])

	names := []string{
		groups[0].(map[string]interface{})["name"].(string),
		groups[1].(map[string]interface{})["name"].(string),
	}
	assert.Contains(t, names, "infra")
	assert.Contains(t, names, "web")
}

func TestListGroups_EmptyList(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		ListGroups(gomock.Any()).
		Return([]*db.HostGroup{}, nil)

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/groups", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	// Must decode as an array (not null) even when the list is empty.
	groups, ok := resp["groups"].([]interface{})
	require.True(t, ok, "empty group list must serialize as [] not null")
	assert.Empty(t, groups)
}

func TestListGroups_ServiceError(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		ListGroups(gomock.Any()).
		Return(nil, fmt.Errorf("database unavailable"))

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/groups", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// ── CreateGroup ───────────────────────────────────────────────────────────────

func TestCreateGroup_Valid(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	group := makeGroup(id, "infra")
	group.Description = "infra team"

	svc.EXPECT().
		CreateGroup(gomock.Any(), gomock.Any()).
		Return(group, nil)

	r := newGroupRouter(h)
	body := `{"name":"infra","description":"infra team","color":"#3b82f6"}`
	req := httptest.NewRequest(http.MethodPost, "/groups", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusCreated, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, id.String(), resp["id"])
	assert.Equal(t, "infra", resp["name"])
}

func TestCreateGroup_EmptyName(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	r := newGroupRouter(h)
	body := `{"name":"","description":"some desc"}`
	req := httptest.NewRequest(http.MethodPost, "/groups", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateGroup_InvalidBody(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodPost, "/groups",
		bytes.NewBufferString(`{not valid json}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateGroup_DuplicateName(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		CreateGroup(gomock.Any(), gomock.Any()).
		Return(nil, conflictErr("group", "name exists"))

	r := newGroupRouter(h)
	body := `{"name":"infra","description":"infra team"}`
	req := httptest.NewRequest(http.MethodPost, "/groups", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

// ── GetGroup ──────────────────────────────────────────────────────────────────

func TestGetGroup_ReturnsGroup(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	group := makeGroup(id, "backend")

	svc.EXPECT().
		GetGroup(gomock.Any(), id).
		Return(group, nil)

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/groups/%s", id), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, id.String(), resp["id"])
}

func TestGetGroup_InvalidUUID(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/groups/not-a-uuid", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetGroup_NotFound(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	svc.EXPECT().
		GetGroup(gomock.Any(), id).
		Return(nil, notFoundErr("group", id.String()))

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/groups/%s", id), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ── UpdateGroup ───────────────────────────────────────────────────────────────

func TestUpdateGroup_Valid(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	updated := makeGroup(id, "new-name")

	svc.EXPECT().
		UpdateGroup(gomock.Any(), id, gomock.Any()).
		Return(updated, nil)

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/groups/%s", id),
		bytes.NewBufferString(`{"name":"new-name"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "new-name", resp["name"])
}

func TestUpdateGroup_InvalidUUID(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodPut, "/groups/not-a-uuid",
		bytes.NewBufferString(`{"name":"new-name"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── DeleteGroup ───────────────────────────────────────────────────────────────

func TestDeleteGroup_ReturnsNoContent(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	svc.EXPECT().
		DeleteGroup(gomock.Any(), id).
		Return(nil)

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/groups/%s", id), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestDeleteGroup_NotFound(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	svc.EXPECT().
		DeleteGroup(gomock.Any(), id).
		Return(notFoundErr("group", id.String()))

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/groups/%s", id), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ── ListGroupMembers ──────────────────────────────────────────────────────────

func TestListGroupMembers_ReturnsPaginatedHosts(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	host1 := makeHost(uuid.New(), "10.0.0.10")
	host2 := makeHost(uuid.New(), "10.0.0.11")

	// page=1, page_size=10 → offset=0, limit=10
	svc.EXPECT().
		GetGroupMembers(gomock.Any(), groupID, 0, 10, "").
		Return([]*db.Host{host1, host2}, int64(2), nil)

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/groups/%s/hosts?page=1&page_size=10", groupID), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	data, ok := resp["data"].([]interface{})
	require.True(t, ok, "expected 'data' key with a JSON array value")
	require.Len(t, data, 2)

	ips := []string{
		data[0].(map[string]interface{})["ip_address"].(string),
		data[1].(map[string]interface{})["ip_address"].(string),
	}
	assert.Contains(t, ips, "10.0.0.10")
	assert.Contains(t, ips, "10.0.0.11")
}

func TestListGroupMembers_DisplayName(t *testing.T) {
	groupID, hostID := uuid.New(), uuid.New()
	serve := func(names stubHostIdentities) *httptest.ResponseRecorder {
		h, svc, ctrl := newGroupHandlerWithMock(t)
		defer ctrl.Finish()
		member := makeHost(hostID, "192.0.2.10")
		member.Hostname = ptrNamedHost(hostID).Hostname
		svc.EXPECT().GetGroupMembers(gomock.Any(), groupID, gomock.Any(), gomock.Any(), "").
			Return([]*db.Host{member}, int64(1), nil)
		w := httptest.NewRecorder()
		newGroupRouter(h.WithHostNames(services.NewHostNamer(names, nil))).
			ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/groups/"+groupID.String()+"/hosts", nil))
		return w
	}

	w := serve(stubHostIdentities{hosts: []*db.Host{ptrNamedHost(hostID)}})
	require.Equal(t, http.StatusOK, w.Code)
	rows, ok := decodeRaw(t, w)["data"].([]any)
	require.True(t, ok)
	require.Len(t, rows, 1)
	assertPTRNamed(t, rows[0])

	w = serve(stubHostIdentities{err: fmt.Errorf("connection refused")})
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestListGroupMembers_PassesSearchAndOffset(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	svc.EXPECT().GetGroupMembers(gomock.Any(), groupID, 10, 10, "switch").
		Return(nil, int64(0), nil)

	path := fmt.Sprintf("/groups/%s/hosts?page=2&page_size=10&search=%%20switch%%20", groupID)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestListGroupMembers_InvalidUUID(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodGet, "/groups/not-a-uuid/hosts", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestListGroupMembers_EmptyGroupIsArray(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	svc.EXPECT().
		GetGroupMembers(gomock.Any(), groupID, gomock.Any(), gomock.Any(), "").
		Return([]*db.Host{}, int64(0), nil)

	req := httptest.NewRequest(http.MethodGet, "/groups/"+groupID.String()+"/hosts", nil)
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	data, ok := resp["data"].([]any)
	require.True(t, ok, "empty member list must be [] not null")
	assert.Empty(t, data)
}

func TestListGroupMembers_GroupNotFound(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	svc.EXPECT().
		GetGroupMembers(gomock.Any(), groupID, gomock.Any(), gomock.Any(), "").
		Return(nil, int64(0), apierrors.ErrNotFoundWithID("group", groupID.String()))

	req := httptest.NewRequest(http.MethodGet, "/groups/"+groupID.String()+"/hosts", nil)
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "group not found")
}

// ── AddGroupMembers ───────────────────────────────────────────────────────────

func TestAddGroupMembers_Valid(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	hostID1 := uuid.New()
	hostID2 := uuid.New()

	svc.EXPECT().
		AddHostsToGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(2), nil)

	r := newGroupRouter(h)
	body := fmt.Sprintf(`{"host_ids":[%q,%q]}`, hostID1, hostID2)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/groups/%s/hosts", groupID),
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"added":2}`, w.Body.String())
}

// #1311: the counts are memberships the store changed, not IDs sent.
func TestGroupMembers_ReportRowsChanged(t *testing.T) {
	h1, h2 := uuid.New(), uuid.New()
	tests := []struct {
		name    string
		method  string
		ids     []uuid.UUID
		changed int64
		want    string
	}{
		{"add with a repeated ID", http.MethodPost, []uuid.UUID{h1, h2, h1}, 2, `{"added":2}`},
		{"add hosts already in the group", http.MethodPost, []uuid.UUID{h1}, 0, `{"added":0}`},
		{"remove hosts not in the group", http.MethodDelete, []uuid.UUID{h1, h2}, 0, `{"removed":0}`},
		{"remove with a repeated ID", http.MethodDelete, []uuid.UUID{h1, h1}, 1, `{"removed":1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, svc, ctrl := newGroupHandlerWithMock(t)
			defer ctrl.Finish()

			groupID := uuid.New()
			if tt.method == http.MethodPost {
				svc.EXPECT().AddHostsToGroup(gomock.Any(), groupID, tt.ids).Return(tt.changed, nil)
			} else {
				svc.EXPECT().RemoveHostsFromGroup(gomock.Any(), groupID, tt.ids).Return(tt.changed, nil)
			}

			raw := make([]string, len(tt.ids))
			for i, id := range tt.ids {
				raw[i] = id.String()
			}
			body, err := json.Marshal(GroupMembershipRequest{HostIDs: raw})
			require.NoError(t, err)

			req := httptest.NewRequest(tt.method, fmt.Sprintf("/groups/%s/hosts", groupID), bytes.NewReader(body))
			w := httptest.NewRecorder()
			newGroupRouter(h).ServeHTTP(w, req)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.JSONEq(t, tt.want, w.Body.String())
		})
	}
}

func TestAddGroupMembers_InvalidHostUUID(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/groups/%s/hosts", groupID),
		bytes.NewBufferString(`{"host_ids":["not-a-uuid"]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAddGroupMembers_EmptyList(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	r := newGroupRouter(h)
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/groups/%s/hosts", groupID),
		bytes.NewBufferString(`{"host_ids":[]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── RemoveGroupMembers ────────────────────────────────────────────────────────

func TestRemoveGroupMembers_Valid(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	hostID := uuid.New()

	svc.EXPECT().
		RemoveHostsFromGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(1), nil)

	r := newGroupRouter(h)
	body := fmt.Sprintf(`{"host_ids":[%q]}`, hostID)
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/groups/%s/hosts", groupID),
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"removed":1}`, w.Body.String())
}

func TestRemoveGroupMembers_InvalidUUID(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	hostID := uuid.New()
	r := newGroupRouter(h)
	body := fmt.Sprintf(`{"host_ids":[%q]}`, hostID)
	req := httptest.NewRequest(http.MethodDelete,
		"/groups/not-a-uuid/hosts",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdateGroup_InvalidBody(t *testing.T) {
	h, _, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	req := httptest.NewRequest(http.MethodPut, "/groups/"+id.String(),
		strings.NewReader("{not valid json}"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdateGroup_ServiceError(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	mock.EXPECT().UpdateGroup(gomock.Any(), id, gomock.Any()).
		Return(nil, fmt.Errorf("db timeout"))

	body := strings.NewReader(`{"name":"new-name"}`)
	req := httptest.NewRequest(http.MethodPut, "/groups/"+id.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestListGroupMembers_ServiceError(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	mock.EXPECT().GetGroupMembers(gomock.Any(), id, gomock.Any(), gomock.Any(), "").
		Return(nil, int64(0), fmt.Errorf("db timeout"))

	req := httptest.NewRequest(http.MethodGet, "/groups/"+id.String()+"/hosts", nil)
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestAddGroupMembers_ServiceError(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	hostID := uuid.New()
	mock.EXPECT().AddHostsToGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(0), fmt.Errorf("db timeout"))

	body := fmt.Sprintf(`{"host_ids":[%q]}`, hostID)
	req := httptest.NewRequest(http.MethodPost, "/groups/"+groupID.String()+"/hosts",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestRemoveGroupMembers_ServiceError(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	hostID := uuid.New()
	mock.EXPECT().RemoveHostsFromGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(0), fmt.Errorf("db timeout"))

	body := fmt.Sprintf(`{"host_ids":[%q]}`, hostID)
	req := httptest.NewRequest(http.MethodDelete, "/groups/"+groupID.String()+"/hosts",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestAddGroupMembers_UnknownHost_NotFound(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	mock.EXPECT().AddHostsToGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(0), apierrors.NewScanError(apierrors.CodeNotFound, "one or more hosts not found"))

	body := fmt.Sprintf(`{"host_ids":[%q]}`, uuid.New())
	req := httptest.NewRequest(http.MethodPost, "/groups/"+groupID.String()+"/hosts",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Contains(t, raw["message"], "one or more hosts not found")
}

func TestAddGroupMembers_UnknownGroup_NotFound(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	mock.EXPECT().AddHostsToGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(0), apierrors.ErrNotFoundWithID("group", groupID.String()))

	body := fmt.Sprintf(`{"host_ids":[%q]}`, uuid.New())
	req := httptest.NewRequest(http.MethodPost, "/groups/"+groupID.String()+"/hosts",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Contains(t, raw["message"], groupID.String())
}

func TestCreateGroup_ValidationError_BadRequest(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	svc.EXPECT().
		CreateGroup(gomock.Any(), gomock.Any()).
		Return(nil, apierrors.NewScanError(apierrors.CodeValidation, "group name must be at most 100 characters"))

	body := fmt.Sprintf(`{"name":%q}`, strings.Repeat("a", 101))
	req := httptest.NewRequest(http.MethodPost, "/groups", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Contains(t, raw["message"], "at most 100 characters")
}

// TestUpdateGroup_RejectsInvalidFields runs the real GroupService behind the
// handler; its repository has no database, so reaching it would panic.
func TestUpdateGroup_RejectsInvalidFields(t *testing.T) {
	svc := services.NewGroupService(db.NewGroupRepository(nil), createTestLogger())
	h := NewGroupHandler(svc, createTestLogger(), metrics.NewRegistry())

	tests := []struct {
		name string
		body string
		want string
	}{
		{"empty name", `{"name":""}`, "must not be empty"},
		{"name over 100 characters", fmt.Sprintf(`{"name":%q}`, strings.Repeat("a", 101)), "at most 100"},
		{"color over 7 characters", `{"color":"#12345678"}`, "at most 7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/groups/"+uuid.New().String(),
				strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			newGroupRouter(h).ServeHTTP(w, req)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			var raw map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
			assert.Contains(t, raw["message"], tt.want)
		})
	}
}

// TestUpdateGroup_NoFields runs the real service and repository, whose answer
// for an update that sets nothing decides the status.
func TestUpdateGroup_NoFields(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	database := &db.DB{DB: sqlx.NewDb(sqlDB, "sqlmock")}
	h := NewGroupHandler(services.NewGroupService(db.NewGroupRepository(database), createTestLogger()),
		createTestLogger(), metrics.NewRegistry())

	for _, body := range []string{`{}`, `{"name":null}`} {
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT EXISTS").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectRollback()

		req := httptest.NewRequest(http.MethodPut, "/groups/"+uuid.New().String(), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		newGroupRouter(h).ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Contains(t, raw["message"], "no fields to update", body)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdateGroup_PassesOnlyPresentFields(t *testing.T) {
	h, svc, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	id := uuid.New()
	svc.EXPECT().
		UpdateGroup(gomock.Any(), id, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ uuid.UUID, in db.UpdateGroupInput) (*db.HostGroup, error) {
			assert.Nil(t, in.Name)
			require.NotNil(t, in.Description)
			assert.Equal(t, "", *in.Description)
			assert.Nil(t, in.Color)
			return makeGroup(id, "kept"), nil
		})

	req := httptest.NewRequest(http.MethodPut, "/groups/"+id.String(),
		strings.NewReader(`{"description":""}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestRemoveGroupMembers_UnknownGroup_NotFound(t *testing.T) {
	h, mock, ctrl := newGroupHandlerWithMock(t)
	defer ctrl.Finish()

	groupID := uuid.New()
	mock.EXPECT().RemoveHostsFromGroup(gomock.Any(), groupID, gomock.Any()).
		Return(int64(0), apierrors.ErrNotFoundWithID("group", groupID.String()))

	body := fmt.Sprintf(`{"host_ids":[%q]}`, uuid.New())
	req := httptest.NewRequest(http.MethodDelete, "/groups/"+groupID.String()+"/hosts",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	newGroupRouter(h).ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Contains(t, raw["message"], "group with ID "+groupID.String()+" not found")
}
