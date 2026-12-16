package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

// mockProfileWriteServicer is a ProfileServicer that delegates only
// CreateProfile and UpdateProfile.
type mockProfileWriteServicer struct {
	nilProfileServicer
	createProfileFn func(ctx context.Context, input db.CreateProfileInput) (*db.ScanProfile, error)
	updateProfileFn func(ctx context.Context, id string, input db.UpdateProfileInput) (*db.ScanProfile, error)
}

func (m *mockProfileWriteServicer) CreateProfile(
	ctx context.Context, input db.CreateProfileInput,
) (*db.ScanProfile, error) {
	return m.createProfileFn(ctx, input)
}

func (m *mockProfileWriteServicer) UpdateProfile(
	ctx context.Context, id string, input db.UpdateProfileInput,
) (*db.ScanProfile, error) {
	return m.updateProfileFn(ctx, id, input)
}

func sendProfile(t *testing.T, svc ProfileServicer, method, id string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	handler := NewProfileHandler(svc, createTestLogger(), metrics.NewRegistry())
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	path := "/api/v1/profiles"
	if id != "" {
		path += "/" + id
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	w := httptest.NewRecorder()
	if method == http.MethodPost {
		handler.CreateProfile(w, req)
	} else {
		handler.UpdateProfile(w, mux.SetURLVars(req, map[string]string{"id": id}))
	}
	return w
}

// invalidProfileFields are values both create and update must reject.
var invalidProfileFields = []struct {
	name    string
	field   string
	value   any
	wantMsg string
}{
	{"ports with nmap flag", "ports", "22 --script=x", "whitespace not allowed"},
	{"ports out of range", "ports", "0-99999", "between 1 and 65535"},
	{"ports not a number", "ports", "ssh", "must be a number"},
	{"udp scan type", "scan_type", "udp", "invalid scan type"},
	{"unknown scan type", "scan_type", "stealth", "invalid scan type"},
	{"unknown timing template", "timing", map[string]any{"template": "ludicrous"}, "invalid timing template"},
	{"negative max retries", "max_retries", -1, "cannot be negative"},
}

func TestProfileHandler_CreateProfile_RejectsInvalidFields(t *testing.T) {
	for _, tt := range invalidProfileFields {
		t.Run(tt.name, func(t *testing.T) {
			body := map[string]any{"name": "p", "scan_type": "connect", "ports": "22"}
			body[tt.field] = tt.value

			// nilProfileServicer panics if called: validation must stop the request first.
			w := sendProfile(t, nilProfileServicer{}, http.MethodPost, "", body)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), tt.wantMsg)
		})
	}
}

func TestProfileHandler_UpdateProfile_RejectsLongText(t *testing.T) {
	tests := []struct {
		name    string
		body    map[string]any
		wantMsg string
	}{
		{"name too long", map[string]any{"name": strings.Repeat("a", maxProfileNameLength+1)}, "profile name too long"},
		{"description too long", map[string]any{"description": strings.Repeat("a", maxProfileDescLength+1)},
			"description too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := sendProfile(t, nilProfileServicer{}, http.MethodPut, "custom-1", tt.body)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), tt.wantMsg)
		})
	}
}

func TestProfileHandler_UpdateProfile_RejectsInvalidFields(t *testing.T) {
	for _, tt := range invalidProfileFields {
		t.Run(tt.name, func(t *testing.T) {
			w := sendProfile(t, nilProfileServicer{}, http.MethodPut, "custom-1",
				map[string]any{tt.field: tt.value})

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), tt.wantMsg)
		})
	}
}

func TestProfileHandler_CreateProfile_ValidPortsReachService(t *testing.T) {
	var got db.CreateProfileInput
	svc := &mockProfileWriteServicer{
		createProfileFn: func(_ context.Context, input db.CreateProfileInput) (*db.ScanProfile, error) {
			got = input
			return &db.ScanProfile{ID: "custom-1", Name: input.Name, ScanType: input.ScanType, Ports: input.Ports}, nil
		},
	}

	w := sendProfile(t, svc, http.MethodPost, "",
		map[string]any{"name": "p", "scan_type": "syn", "ports": "T:22,U:53,8000-8100"})

	require.Equal(t, http.StatusCreated, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "T:22,U:53,8000-8100", raw["ports"])
	assert.Equal(t, "T:22,U:53,8000-8100", got.Ports)
}

func TestProfileHandler_UpdateProfile_PartialUpdateReachesService(t *testing.T) {
	var got db.UpdateProfileInput
	svc := &mockProfileWriteServicer{
		updateProfileFn: func(_ context.Context, id string, input db.UpdateProfileInput) (*db.ScanProfile, error) {
			assert.Equal(t, "custom-1", id)
			got = input
			return &db.ScanProfile{ID: id, Name: "p", ScanType: "connect", Ports: *input.Ports}, nil
		},
	}

	// Name and scan type may be omitted on update.
	w := sendProfile(t, svc, http.MethodPut, "custom-1",
		map[string]any{"ports": "22,443", "timing": map[string]any{"template": "polite"}})

	require.Equal(t, http.StatusOK, w.Code)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, "22,443", raw["ports"])
	assert.Nil(t, got.Name)
	assert.Nil(t, got.ScanType)
	require.NotNil(t, got.Timing)
	assert.Equal(t, "polite", *got.Timing)
}

func TestProfileHandler_UpdateProfile_NotFound(t *testing.T) {
	svc := &mockProfileWriteServicer{
		updateProfileFn: func(_ context.Context, _ string, _ db.UpdateProfileInput) (*db.ScanProfile, error) {
			return nil, apierrors.ErrNotFound("profile")
		},
	}

	w := sendProfile(t, svc, http.MethodPut, "missing", map[string]any{"ports": "22"})

	assert.Equal(t, http.StatusNotFound, w.Code)
}
