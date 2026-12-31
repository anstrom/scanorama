package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

// mockProfileWriteServicer is a ProfileServicer that delegates only
// GetProfile, CreateProfile, UpdateProfile and CloneProfile.
type mockProfileWriteServicer struct {
	nilProfileServicer
	createProfileFn func(ctx context.Context, input db.CreateProfileInput) (*db.ScanProfile, error)
	updateProfileFn func(ctx context.Context, id string, input db.UpdateProfileInput) (*db.ScanProfile, error)
	getProfileFn    func(ctx context.Context, id string) (*db.ScanProfile, error)
	cloneProfileFn  func(ctx context.Context, fromID, newName string) (*db.ScanProfile, error)
}

func (m *mockProfileWriteServicer) CloneProfile(
	ctx context.Context, fromID, newName string,
) (*db.ScanProfile, error) {
	return m.cloneProfileFn(ctx, fromID, newName)
}

func (m *mockProfileWriteServicer) GetProfile(ctx context.Context, id string) (*db.ScanProfile, error) {
	if m.getProfileFn == nil {
		return &db.ScanProfile{ID: id, ScanType: db.ScanTypeConnect}, nil
	}
	return m.getProfileFn(ctx, id)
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
		path += "/" + url.PathEscape(id)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	w := httptest.NewRecorder()
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/profiles", handler.CreateProfile).Methods(http.MethodPost)
	router.HandleFunc("/api/v1/profiles/{id}", handler.UpdateProfile).Methods(http.MethodPut)
	router.ServeHTTP(w, req)
	return w
}

func TestProfileWrite_RejectsUnusedFields(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		id := ""
		if method == http.MethodPut {
			id = "custom"
		}
		for _, key := range []string{
			"tags", "default", "timing.min_rtt_timeout", "timing.max_rtt_timeout", "timing.initial_rtt_timeout",
			"timing.max_retries", "timing.host_timeout", "timing.scan_delay", "timing.max_scan_delay",
		} {
			t.Run(method+"/"+key, func(t *testing.T) {
				body := map[string]any{"name": "p", "scan_type": "connect"}
				field, nested := strings.CutPrefix(key, "timing.")
				if nested {
					body["timing"] = map[string]any{"template": "normal", field: nil}
				} else {
					body[field] = nil
				}
				w := sendProfile(t, &mockProfileWriteServicer{}, method, id, body)
				require.Equal(t, http.StatusBadRequest, w.Code)
				assert.Contains(t, decodeErrorBody(t, w), `unknown field "`+field+`"`)
			})
		}
	}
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
	{"host timeout negative", "host_timeout", "-1ms", "host timeout cannot be negative"},
	{"host timeout too long", "host_timeout", "30m1ms", "host timeout too large"},
	{"host timeout too short", "host_timeout", "500us", "whole number of milliseconds"},
	{"host timeout invalid", "host_timeout", "later", "invalid duration format"},
	{"scan delay negative", "scan_delay", "-1ms", "scan delay cannot be negative"},
	{"scan delay too long", "scan_delay", "60s1ms", "scan delay too large"},
	{"negative max retries", "max_retries", -1, "cannot be negative"},
	{"empty port entry", "ports", "22,,80", "port list entry 2 is empty"},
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

func TestProfileWrite_DurationStrings(t *testing.T) {
	// Simulate the JSON options column, which stores durations as nanoseconds.
	stored := func(opts map[string]any) *db.ScanProfile {
		raw, err := json.Marshal(opts)
		require.NoError(t, err)
		return &db.ScanProfile{ID: "custom", Options: raw}
	}
	svc := &mockProfileWriteServicer{
		createProfileFn: func(_ context.Context, input db.CreateProfileInput) (*db.ScanProfile, error) {
			assert.Equal(t, 30*time.Minute, input.Options["host_timeout"])
			assert.Equal(t, time.Minute, input.Options["scan_delay"])
			assert.NotContains(t, input.Options, "default")
			return stored(input.Options), nil
		},
		updateProfileFn: func(_ context.Context, _ string, input db.UpdateProfileInput) (*db.ScanProfile, error) {
			return stored(input.Options), nil
		},
	}
	for _, tt := range []struct {
		method, id, timeout, delay, wantTimeout, wantDelay string
		status                                             int
	}{
		{http.MethodPost, "", "30m", "60s", "30m0s", "1m0s", http.StatusCreated},
		{http.MethodPut, "custom", "1ms", "250ms", "1ms", "250ms", http.StatusOK},
		{http.MethodPut, "custom", "0s", "0s", "", "", http.StatusOK},
	} {
		t.Run(tt.method+"/"+tt.timeout, func(t *testing.T) {
			w := sendProfile(t, svc, tt.method, tt.id, map[string]any{
				"name": "custom", "scan_type": "connect", "host_timeout": tt.timeout, "scan_delay": tt.delay,
			})
			require.Equal(t, tt.status, w.Code, w.Body.String())
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			if tt.wantTimeout == "" {
				assert.NotContains(t, raw, "host_timeout")
				assert.NotContains(t, raw, "scan_delay")
				return
			}
			assert.Equal(t, tt.wantTimeout, raw["host_timeout"])
			assert.Equal(t, tt.wantDelay, raw["scan_delay"])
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

// updateInputFor sends body as PUT /profiles/custom-1 and returns the input
// the handler passed to the service.
func updateInputFor(t *testing.T, body map[string]any) db.UpdateProfileInput {
	t.Helper()
	var got db.UpdateProfileInput
	svc := &mockProfileWriteServicer{
		updateProfileFn: func(_ context.Context, id string, input db.UpdateProfileInput) (*db.ScanProfile, error) {
			got = input
			return &db.ScanProfile{ID: id, Name: "p", ScanType: "connect"}, nil
		},
	}
	w := sendProfile(t, svc, http.MethodPut, "custom-1", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return got
}

func TestProfileHandler_UpdateProfile_FormBodyLeavesOptionsAlone(t *testing.T) {
	// The fields the profile form sends: none of them is stored in options.
	got := updateInputFor(t, map[string]any{
		"name": "web", "scan_type": "syn", "ports": "22,80", "description": "edited",
	})

	assert.Nil(t, got.Options, "an update that sends no option must not touch the stored options")
	require.NotNil(t, got.Name)
	assert.Equal(t, "web", *got.Name)
}

func TestProfileHandler_UpdateProfile_SendsOnlyOptionsInBody(t *testing.T) {
	got := updateInputFor(t, map[string]any{
		"os_detection": false,
		"max_retries":  0,
		"host_timeout": "30s",
	})

	// Zero values that are sent are kept: they clear the stored value on purpose.
	assert.Equal(t, map[string]any{
		"os_detection": false,
		"max_retries":  0,
		"host_timeout": 30 * time.Second,
	}, got.Options)
}

func TestProfileHandler_UpdateProfile_FreeFormOptionsMerge(t *testing.T) {
	got := updateInputFor(t, map[string]any{
		"options": map[string]any{"min_parallelism": "4", "os_detection": "yes"},
	})

	// A free-form option named like an option field is dropped, as on create,
	// where the field overwrites it.
	assert.Equal(t, map[string]any{"min_parallelism": "4"}, got.Options)
}

func TestProfileHandler_UpdateProfile_RejectsBadBodies(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode int
		wantMsg  string
	}{
		{"array", `[1]`, http.StatusBadRequest, "invalid JSON"},
		{"null", `null`, http.StatusBadRequest, "must be an object"},
		{"unknown field", `{"bogus":1}`, http.StatusBadRequest, "unknown field"},
		{"trailing data", `{"name":"x"} {}`, http.StatusBadRequest, "unexpected data after the JSON value"},
		{"too large", `{"description":"` + strings.Repeat("a", int(DefaultMaxRequestBodySize)) + `"}`,
			http.StatusRequestEntityTooLarge, "too large"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := NewProfileHandler(nilProfileServicer{}, createTestLogger(), metrics.NewRegistry())
			req := httptest.NewRequest(http.MethodPut, "/api/v1/profiles/custom-1", strings.NewReader(tt.body))
			w := httptest.NewRecorder()

			// nilProfileServicer panics if called: parsing must stop the request first.
			handler.UpdateProfile(w, mux.SetURLVars(req, map[string]string{"id": "custom-1"}))

			assert.Equal(t, tt.wantCode, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), tt.wantMsg)
		})
	}
}

func TestProfileHandler_UpdateProfile_ChecksHostGroupSizeAgainstStored(t *testing.T) {
	stored := &db.ScanProfile{
		ID: "custom-1", Name: "p", ScanType: "connect",
		Options: db.JSONB(`{"min_host_group_size": 8, "max_host_group_size": 64}`),
	}
	tests := []struct {
		name     string
		body     map[string]any
		wantCode int
	}{
		{"min above stored max", map[string]any{"min_host_group_size": 100}, http.StatusBadRequest},
		{"max below stored min", map[string]any{"max_host_group_size": 4}, http.StatusBadRequest},
		{"min within stored max", map[string]any{"min_host_group_size": 10}, http.StatusOK},
		{"max zero lifts the cap", map[string]any{"max_host_group_size": 0}, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			updated := false
			svc := &mockProfileWriteServicer{
				getProfileFn: func(_ context.Context, id string) (*db.ScanProfile, error) {
					assert.Equal(t, "custom-1", id)
					return stored, nil
				},
				updateProfileFn: func(_ context.Context, _ string, _ db.UpdateProfileInput) (*db.ScanProfile, error) {
					updated = true
					return stored, nil
				},
			}

			w := sendProfile(t, svc, http.MethodPut, "custom-1", tt.body)

			assert.Equal(t, tt.wantCode, w.Code, w.Body.String())
			assert.Equal(t, tt.wantCode == http.StatusOK, updated)
			if tt.wantCode == http.StatusBadRequest {
				assert.Contains(t, decodeErrorBody(t, w), "min host group size cannot be greater")
			}
		})
	}
}

func TestProfileHandler_UpdateProfile_BothHostGroupSizesSkipLookup(t *testing.T) {
	// getProfileFn is nil, so a lookup panics: a request with both sizes is checked on its own.
	got := updateInputFor(t, map[string]any{"min_host_group_size": 4, "max_host_group_size": 16})

	assert.Equal(t, 4, got.Options["min_host_group_size"])
	assert.Equal(t, 16, got.Options["max_host_group_size"])
}

func TestProfileHandler_UpdateProfile_HostGroupLookupErrors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode int
	}{
		{"not found", apierrors.ErrNotFound("profile"), http.StatusNotFound},
		{"db failure", errors.New("connection refused"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &mockProfileWriteServicer{
				getProfileFn: func(_ context.Context, _ string) (*db.ScanProfile, error) {
					return nil, tt.err
				},
			}

			w := sendProfile(t, svc, http.MethodPut, "custom-1", map[string]any{"min_host_group_size": 2})

			assert.Equal(t, tt.wantCode, w.Code)
		})
	}
}

func TestProfileHandler_UpdateProfile_EmptyStringClears(t *testing.T) {
	got := updateInputFor(t, map[string]any{"description": "", "ports": ""})

	require.NotNil(t, got.Description)
	assert.Empty(t, *got.Description)
	require.NotNil(t, got.Ports)
	assert.Empty(t, *got.Ports)
}

func TestProfileHandler_UpdateProfile_OmittedOrNullTextIsKept(t *testing.T) {
	for name, body := range map[string]map[string]any{
		"omitted": {"name": "p"},
		"null":    {"name": "p", "description": nil, "ports": nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := updateInputFor(t, body)

			assert.Nil(t, got.Description)
			assert.Nil(t, got.Ports)
		})
	}
}

func TestProfileHandler_CreateProfile_OSFamily(t *testing.T) {
	var got db.CreateProfileInput
	svc := &mockProfileWriteServicer{
		createProfileFn: func(_ context.Context, input db.CreateProfileInput) (*db.ScanProfile, error) {
			got = input
			return &db.ScanProfile{ID: "p", Name: input.Name, OSFamily: input.OSFamily}, nil
		},
	}

	w := sendProfile(t, svc, http.MethodPost, "", map[string]any{
		"name": "p", "scan_type": "connect", "os_family": []string{"linux", "FreeBSD", "Linux"},
	})

	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, []string{"Linux", "BSD"}, got.OSFamily)
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, []any{"Linux", "BSD"}, raw["os_family"])
}

func TestProfileHandler_Profile_RejectsUnknownOSFamily(t *testing.T) {
	body := map[string]any{"name": "p", "scan_type": "connect", "os_family": []string{"Plan 9"}}
	for method, id := range map[string]string{http.MethodPost: "", http.MethodPut: "custom-1"} {
		t.Run(method, func(t *testing.T) {
			w := sendProfile(t, nilProfileServicer{}, method, id, body)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, decodeErrorBody(t, w), "unknown OS family")
		})
	}
}

func TestProfileHandler_UpdateProfile_OSFamily(t *testing.T) {
	tests := []struct {
		name string
		body map[string]any
		want []string
	}{
		{"left out keeps the stored families", map[string]any{"name": "p"}, nil},
		{"empty list clears them", map[string]any{"os_family": []string{}}, []string{}},
		{"sent list replaces them", map[string]any{"os_family": []string{"mac os x"}}, []string{"macOS"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got db.UpdateProfileInput
			svc := &mockProfileWriteServicer{
				updateProfileFn: func(
					_ context.Context, id string, input db.UpdateProfileInput,
				) (*db.ScanProfile, error) {
					got = input
					return &db.ScanProfile{ID: id}, nil
				},
			}

			w := sendProfile(t, svc, http.MethodPut, "custom-1", tt.body)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, tt.want, got.OSFamily)
		})
	}
}

// Clone and fork name a new profile, so they check the name as create does,
// whether or not the source exists.
func TestProfileHandler_CloneProfile_Name(t *testing.T) {
	longName := strings.Repeat("a", maxProfileIDLength+1)
	tests := []struct {
		name   string
		source string
		copyAs string
		status int
	}{
		{name: "too long, existing source", source: "ssh", copyAs: longName, status: http.StatusBadRequest},
		{name: "too long, missing source", source: "missing", copyAs: longName, status: http.StatusBadRequest},
		{name: "empty, missing source", source: "missing", copyAs: "", status: http.StatusBadRequest},
		{name: "at the limit", source: "ssh", copyAs: strings.Repeat("ø", maxProfileIDLength),
			status: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			looked := false
			svc := &mockProfileWriteServicer{
				cloneProfileFn: func(_ context.Context, fromID, name string) (*db.ScanProfile, error) {
					looked = true
					if fromID == "missing" {
						return nil, apierrors.ErrNotFoundWithID("profile", fromID)
					}
					return &db.ScanProfile{ID: name, Name: name}, nil
				},
			}
			handler := NewProfileHandler(svc, createTestLogger(), metrics.NewRegistry())
			raw, err := json.Marshal(map[string]any{"name": tt.copyAs})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles/"+tt.source+"/clone",
				bytes.NewReader(raw))
			w := httptest.NewRecorder()

			handler.CloneProfile(w, mux.SetURLVars(req, map[string]string{"id": tt.source}))

			require.Equal(t, tt.status, w.Code, w.Body.String())
			assert.Equal(t, tt.status == http.StatusCreated, looked, "source looked up")
			if tt.status != http.StatusBadRequest {
				return
			}
			created := sendProfile(t, svc, http.MethodPost, "",
				map[string]any{"name": tt.copyAs, "scan_type": "connect", "ports": "22"})
			require.Equal(t, http.StatusBadRequest, created.Code, created.Body.String())
			var cloneBody, createBody map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&cloneBody))
			require.NoError(t, json.NewDecoder(created.Body).Decode(&createBody))
			assert.Equal(t, createBody["message"], cloneBody["message"])
			assert.NotEmpty(t, cloneBody["message"])
		})
	}
}

// A new name whose ID could not be used in a URL path is rejected before the
// service is called, on create, clone and fork.
func TestProfileHandler_NewProfileName_URLUnsafe(t *testing.T) {
	for _, name := range []string{".", "..", "a/b", `a\b`, "a?b", "a#b", "a%b", "a\nb", "a\x00b"} {
		t.Run(name, func(t *testing.T) {
			// nilProfileServicer panics if called: validation must stop the request first.
			handler := NewProfileHandler(nilProfileServicer{}, createTestLogger(), metrics.NewRegistry())
			for action, serve := range map[string]http.HandlerFunc{
				"create": handler.CreateProfile,
				"clone":  handler.CloneProfile,
				"fork":   handler.ForkProfile,
			} {
				payload := map[string]any{"name": name}
				if action == "create" {
					payload["scan_type"] = "connect"
				}
				raw, err := json.Marshal(payload)
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPost, "/api/v1/profiles", bytes.NewReader(raw))
				w := httptest.NewRecorder()
				serve(w, mux.SetURLVars(req, map[string]string{"id": "ssh"}))

				require.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", action, w.Body.String())
				var body map[string]any
				require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
				assert.Contains(t, body["message"], "profile name cannot", action)
			}
		})
	}
}

// An update keeps the ID, so it accepts any name, and a stored ID that a new
// profile could not get still works.
func TestProfileHandler_UpdateProfile_KeepsExistingIDs(t *testing.T) {
	var updatedID, updatedName string
	svc := &mockProfileWriteServicer{
		updateProfileFn: func(
			_ context.Context, id string, input db.UpdateProfileInput,
		) (*db.ScanProfile, error) {
			updatedID, updatedName = id, *input.Name
			return &db.ScanProfile{ID: id, Name: *input.Name}, nil
		},
	}

	w := sendProfile(t, svc, http.MethodPut, "tcp?udp", map[string]any{"name": "TCP/UDP 100%"})

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "tcp?udp", updatedID)
	assert.Equal(t, "TCP/UDP 100%", updatedName)
}

func TestProfileWriteRejectsUDPOnlyConnect(t *testing.T) {
	svc := &mockProfileWriteServicer{
		getProfileFn: func(context.Context, string) (*db.ScanProfile, error) {
			return &db.ScanProfile{ScanType: db.ScanTypeConnect, Ports: "U:161"}, nil
		},
	}
	w := sendProfile(t, svc, http.MethodPost, "", map[string]any{
		"name": "UDP profile", "scan_type": db.ScanTypeConnect, "ports": "U:161",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "requires at least one TCP port")
	for _, body := range []map[string]any{{"ports": "U:161"}, {"scan_type": db.ScanTypeConnect}} {
		w = sendProfile(t, svc, http.MethodPut, "example", body)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "requires at least one TCP port")
	}
}
