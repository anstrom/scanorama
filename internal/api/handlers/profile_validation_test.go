package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/errors"
)

// forbiddenErr returns a ScanError with CodeForbidden, matching what the
// real DB layer returns for built-in profile guards.
func forbiddenErr(msg string) error {
	return errors.ErrForbidden(msg)
}

// ── errors package: IsForbidden / ErrForbidden ────────────────────────────────

func TestIsForbidden(t *testing.T) {
	t.Run("true for ErrForbidden", func(t *testing.T) {
		err := errors.ErrForbidden("cannot delete built-in profile")
		assert.True(t, errors.IsForbidden(err))
	})

	t.Run("false for nil", func(t *testing.T) {
		assert.False(t, errors.IsForbidden(nil))
	})

	t.Run("false for plain error", func(t *testing.T) {
		assert.False(t, errors.IsForbidden(fmt.Errorf("something went wrong")))
	})

	t.Run("false for not-found error", func(t *testing.T) {
		assert.False(t, errors.IsForbidden(errors.ErrNotFoundWithID("profile", "abc")))
	})

	t.Run("false for conflict error", func(t *testing.T) {
		assert.False(t, errors.IsForbidden(errors.ErrConflictWithReason("profile", "duplicate")))
	})

	t.Run("IsForbidden does not fire for CodeConflict", func(t *testing.T) {
		err := errors.NewScanError(errors.CodeConflict, "conflict")
		assert.False(t, errors.IsForbidden(err))
	})
}

func TestErrForbidden(t *testing.T) {
	err := errors.ErrForbidden("cannot update built-in profile")
	require.NotNil(t, err)
	assert.True(t, errors.IsForbidden(err))
	assert.Contains(t, err.Error(), "cannot update built-in profile")
	assert.True(t, errors.IsCode(err, errors.CodeForbidden))
}

// ── ProfileHandler: UpdateProfile ────────────────────────────────────────────

func TestProfileHandler_UpdateProfile_Mock(t *testing.T) {
	profileBody := `{"name":"Updated","scan_type":"connect","ports":"80"}`

	t.Run("updates profile and returns 200", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		profile := makeProfile("my-profile", "Updated")
		store.EXPECT().
			UpdateProfile(gomock.Any(), "my-profile", gomock.Any()).
			Return(profile, nil)

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.UpdateProfile).Methods(http.MethodPut)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/my-profile", bytes.NewBufferString(profileBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var resp map[string]interface{}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "my-profile", resp["id"])
	})

	t.Run("returns 404 when profile not found", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			UpdateProfile(gomock.Any(), "missing", gomock.Any()).
			Return(nil, errors.ErrNotFoundWithID("profile", "missing"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.UpdateProfile).Methods(http.MethodPut)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/missing", bytes.NewBufferString(profileBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("returns 403 when profile is built-in", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			UpdateProfile(gomock.Any(), "linux-server", gomock.Any()).
			Return(nil, forbiddenErr("cannot update built-in profile"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.UpdateProfile).Methods(http.MethodPut)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/linux-server", bytes.NewBufferString(profileBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("returns 500 on unexpected store error", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			UpdateProfile(gomock.Any(), "my-profile", gomock.Any()).
			Return(nil, fmt.Errorf("db error"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.UpdateProfile).Methods(http.MethodPut)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/my-profile", bytes.NewBufferString(profileBody))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("returns 400 for invalid JSON body", func(t *testing.T) {
		h, _, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.UpdateProfile).Methods(http.MethodPut)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/my-profile", bytes.NewBufferString("{bad}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})
}

// ── ProfileHandler: DeleteProfile (forbidden path) ───────────────────────────

func TestProfileHandler_DeleteProfile_Forbidden(t *testing.T) {
	t.Run("returns 403 when profile is built-in", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			DeleteProfile(gomock.Any(), "linux-server").
			Return(forbiddenErr("cannot delete built-in profile"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.DeleteProfile).Methods(http.MethodDelete)
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/profiles/linux-server", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusForbidden, w.Code)
	})
}

// ── ProfileHandler: validateProfileRequest sub-validators ────────────────────

func TestValidateProfileRequest_SubValidators(t *testing.T) {
	h := &ProfileHandler{}
	baseReq := func() *ProfileRequest {
		return &ProfileRequest{
			Name:     "Test Profile",
			ScanType: "connect",
		}
	}

	t.Run("invalid timing template rejected", func(t *testing.T) {
		req := baseReq()
		req.Timing.Template = "turbo"
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid timing template")
	})

	t.Run("empty timing template accepted", func(t *testing.T) {
		req := baseReq()
		req.Timing.Template = ""
		assert.NoError(t, h.validateProfileRequest(req))
	})

	t.Run("valid timing templates accepted", func(t *testing.T) {
		for _, tmpl := range []string{"paranoid", "sneaky", "polite", "normal", "aggressive", "insane"} {
			req := baseReq()
			req.Timing.Template = tmpl
			assert.NoError(t, h.validateProfileRequest(req), "template %q should be valid", tmpl)
		}
	})

	t.Run("negative max retries rejected", func(t *testing.T) {
		req := baseReq()
		req.MaxRetries = -1
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "max retries cannot be negative")
	})

	t.Run("negative max rate PPS rejected", func(t *testing.T) {
		req := baseReq()
		req.MaxRatePPS = -1
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "max rate PPS cannot be negative")
	})

	t.Run("negative max host group size rejected", func(t *testing.T) {
		req := baseReq()
		req.MaxHostGroupSize = -1
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "max host group size cannot be negative")
	})

	t.Run("negative min host group size rejected", func(t *testing.T) {
		req := baseReq()
		req.MinHostGroupSize = -1
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "min host group size cannot be negative")
	})

	t.Run("min > max host group size rejected when max > 0", func(t *testing.T) {
		req := baseReq()
		req.MinHostGroupSize = 10
		req.MaxHostGroupSize = 5
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "min host group size cannot be greater than max host group size")
	})

	t.Run("min > max host group size allowed when max == 0 (unbounded)", func(t *testing.T) {
		req := baseReq()
		req.MinHostGroupSize = 10
		req.MaxHostGroupSize = 0
		assert.NoError(t, h.validateProfileRequest(req))
	})

	t.Run("empty tag rejected", func(t *testing.T) {
		req := baseReq()
		req.Tags = []string{"valid-tag", ""}
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tag 2 is empty")
	})

	t.Run("tag too long rejected", func(t *testing.T) {
		req := baseReq()
		req.Tags = []string{strings.Repeat("a", maxProfileTagLength+1)}
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tag 1 too long")
	})

	t.Run("valid tags accepted", func(t *testing.T) {
		req := baseReq()
		req.Tags = []string{"prod", "web", "external"}
		assert.NoError(t, h.validateProfileRequest(req))
	})

	t.Run("min RTT greater than max RTT rejected when max > 0", func(t *testing.T) {
		req := baseReq()
		req.Timing.MinRTTTimeout = Duration(200 * 1e6) // 200ms in nanoseconds
		req.Timing.MaxRTTTimeout = Duration(100 * 1e6) // 100ms in nanoseconds
		err := h.validateProfileRequest(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "min RTT timeout cannot be greater than max RTT timeout")
	})

	t.Run("min RTT greater than max RTT allowed when max is zero", func(t *testing.T) {
		req := baseReq()
		req.Timing.MinRTTTimeout = Duration(200 * 1e6)
		req.Timing.MaxRTTTimeout = Duration(0)
		assert.NoError(t, h.validateProfileRequest(req))
	})
}

// ── ProfileHandler: GetProfile 500 path ──────────────────────────────────────

func TestProfileHandler_GetProfile_InternalError(t *testing.T) {
	t.Run("returns 500 on unexpected store error", func(t *testing.T) {
		h, store, ctrl := newProfileHandlerWithMock(t)
		defer ctrl.Finish()

		store.EXPECT().
			GetProfile(gomock.Any(), "my-profile").
			Return(nil, fmt.Errorf("db connection lost"))

		router := mux.NewRouter()
		router.HandleFunc("/api/v1/profiles/{id}", h.GetProfile).Methods(http.MethodGet)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/profiles/my-profile", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
