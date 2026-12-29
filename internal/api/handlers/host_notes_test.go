package handlers

import (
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
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

func postNotes(t *testing.T, svc HostServicer, id, body string) (status int, raw map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/"+id+"/notes", strings.NewReader(body))
	req = mux.SetURLVars(req, map[string]string{"id": id})
	w := httptest.NewRecorder()
	NewHostHandler(svc, createTestLogger(), metrics.NewRegistry()).
		WithHostIdentities(mockHostIdentities{}).AppendHostNotes(w, req)
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	return w.Code, raw
}

func TestHostHandler_AppendHostNotes(t *testing.T) {
	id := uuid.New()

	for _, text := range []string{" b\n", strings.Repeat("ø", maxHostNotesLength)} {
		svc := mocks.NewMockHostServicer(gomock.NewController(t))
		notes := "a\n" + text
		svc.EXPECT().AppendNotes(gomock.Any(), id, text).Return(&db.Host{ID: id, Notes: &notes}, nil)
		body, err := json.Marshal(map[string]string{"append": text})
		require.NoError(t, err)
		status, raw := postNotes(t, svc, id.String(), string(body))
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, id.String(), raw["id"])
		assert.Equal(t, notes, raw["notes"])
	}

	for name, tc := range map[string]struct{ id, body, message string }{
		"bad ID":        {"nope", `{"append":"b"}`, ""},
		"bad JSON":      {id.String(), `{`, "invalid JSON"},
		"unknown field": {id.String(), `{"notes":"b"}`, "unknown field"},
		"no text":       {id.String(), `{}`, "append is required"},
		"null text":     {id.String(), `{"append":null}`, "append is required"},
		"blank text":    {id.String(), `{"append":" \n"}`, "append is required"},
		"long text": {id.String(), `{"append":"` + strings.Repeat("a", maxHostNotesLength+1) + `"}`,
			"append too long (max 10000 characters)"},
	} {
		t.Run(name, func(t *testing.T) {
			status, raw := postNotes(t, nilHostServicer{}, tc.id, tc.body)
			assert.Equal(t, http.StatusBadRequest, status)
			assert.Contains(t, raw["message"], tc.message)
		})
	}

	for _, tc := range []struct {
		err    error
		status int
	}{
		{apierrors.NewScanError(apierrors.CodeValidation, "the notes would be too long"), http.StatusBadRequest},
		{apierrors.ErrNotFoundWithID("host", id.String()), http.StatusNotFound},
		{fmt.Errorf("connection reset"), http.StatusInternalServerError},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			svc := mocks.NewMockHostServicer(gomock.NewController(t))
			svc.EXPECT().AppendNotes(gomock.Any(), id, "b").Return(nil, tc.err)
			status, _ := postNotes(t, svc, id.String(), `{"append":"b"}`)
			assert.Equal(t, tc.status, status)
		})
	}
}

func TestHostHandler_UpdateHost_ExpectedNotes(t *testing.T) {
	str := func(s string) *string { return &s }
	for body, want := range map[string]*string{
		`{"notes":"b"}`:                        nil,
		`{"notes":"b","expected_notes":null}`:  nil,
		`{"notes":"b","expected_notes":""}`:    str(""),
		`{"notes":"","expected_notes":" a\n"}`: str(" a\n"),
	} {
		svc := &captureUpdateHostServicer{}
		w := putHost(t, svc, body)
		require.Equal(t, http.StatusOK, w.Code, body)
		assert.Equal(t, want, svc.got.ExpectedNotes, body)
	}

	for _, body := range []string{
		`{"expected_notes":"a"}`, `{"notes":null,"expected_notes":"a"}`, `{"hostname":"x","expected_notes":"a"}`,
	} {
		svc := &captureUpdateHostServicer{}
		w := putHost(t, svc, body)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		assert.Nil(t, svc.got, body)
	}

	svc := &captureUpdateHostServicer{err: apierrors.ErrConflictWithReason("host", "its notes have changed")}
	w := putHost(t, svc, `{"notes":"b","expected_notes":"a"}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "its notes have changed")
}
