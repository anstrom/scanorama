package handlers

import (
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

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/metrics"
)

// captureUpdateHostServicer records the UpdateHostInput the handler builds.
// It returns host when set, otherwise a bare host with the requested ID.
type captureUpdateHostServicer struct {
	nilHostServicer
	got  *db.UpdateHostInput
	host *db.Host
	err  error
}

func (m *captureUpdateHostServicer) UpdateHost(
	_ context.Context, id uuid.UUID, input db.UpdateHostInput,
) (*db.Host, error) {
	m.got = &input
	if m.err != nil {
		return nil, m.err
	}
	if m.host != nil {
		return m.host, nil
	}
	return &db.Host{ID: id}, nil
}

func putHost(t *testing.T, svc HostServicer, body string) *httptest.ResponseRecorder {
	t.Helper()
	handler := NewHostHandler(svc, createTestLogger(), metrics.NewRegistry()).
		WithHostIdentities(mockHostIdentities{})
	id := uuid.New().String()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/hosts/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = mux.SetURLVars(req, map[string]string{"id": id})
	w := httptest.NewRecorder()
	handler.UpdateHost(w, req)
	return w
}

func TestHostHandler_UpdateHost_OmittedFieldsAreUnchanged(t *testing.T) {
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, `{"hostname":"new-name"}`)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got)
	require.NotNil(t, svc.got.Hostname)
	assert.Equal(t, "new-name", *svc.got.Hostname)
	assert.Nil(t, svc.got.IgnoreScanning, "omitted active must not change ignore_scanning")
	assert.Nil(t, svc.got.ExcludeScheduledScans)
	assert.Nil(t, svc.got.IsVIP)
	assert.Nil(t, svc.got.VIPReason)
	assert.Nil(t, svc.got.OSFamily)
	assert.Nil(t, svc.got.OSName)
	assert.Nil(t, svc.got.Tags)
	assert.Nil(t, svc.got.Notes, "omitted notes must not change notes")
}

func TestHostHandler_UpdateHost_ActiveMapsToIgnoreScanning(t *testing.T) {
	tests := []struct {
		body string
		want bool
	}{
		{`{"active":true}`, false},
		{`{"active":false}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.body, func(t *testing.T) {
			svc := &captureUpdateHostServicer{}

			w := putHost(t, svc, tt.body)

			require.Equal(t, http.StatusOK, w.Code)
			require.NotNil(t, svc.got.IgnoreScanning)
			assert.Equal(t, tt.want, *svc.got.IgnoreScanning)
			assert.Nil(t, svc.got.ExcludeScheduledScans)
		})
	}
}

func TestHostHandler_UpdateHost_EmptyHostnameClears(t *testing.T) {
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, `{"hostname":""}`)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got.Hostname, "an explicit empty hostname must reach the DB layer")
	assert.Empty(t, *svc.got.Hostname)
}

func TestHostHandler_UpdateHost_NullHostnameIsUnchanged(t *testing.T) {
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, `{"hostname":null,"active":true}`)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Nil(t, svc.got.Hostname)
}

func TestHostHandler_UpdateHost_HostnameTooLong(t *testing.T) {
	body, err := json.Marshal(map[string]string{"hostname": strings.Repeat("a", maxHostnameLength+1)})
	require.NoError(t, err)

	w := putHost(t, &captureUpdateHostServicer{}, string(body))

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestHostHandler_UpdateHost_TrimsHostname(t *testing.T) {
	longest := strings.Repeat("a", maxHostnameLength)
	tests := []struct {
		name     string
		hostname string
		want     string
	}{
		{"only spaces clears", "   ", ""},
		{"only other whitespace clears", "\t\r\n\u00a0\u3000", ""},
		{"only invisible characters clears", " \u200b\u2060\ufeff", ""},
		{"only joiners clears", "\u200c\u200d", ""},
		{"a joiner in a name is kept", "می\u200cخواهم", "می\u200cخواهم"},
		{"surrounding spaces", "  web-01  ", "web-01"},
		{"within the limit once trimmed", " " + longest + " ", longest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"hostname": tt.hostname})
			require.NoError(t, err)
			svc := &captureUpdateHostServicer{}

			w := putHost(t, svc, string(body))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotNil(t, svc.got)
			require.NotNil(t, svc.got.Hostname, "a sent hostname must reach the DB layer")
			assert.Equal(t, tt.want, *svc.got.Hostname)
		})
	}
}

func TestHostHandler_UpdateHost_OmittedHostnameIsUnchanged(t *testing.T) {
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, `{"active":true}`)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got)
	assert.Nil(t, svc.got.Hostname)
}

func TestHostHandler_UpdateHost_TrimsOS(t *testing.T) {
	longest := strings.Repeat("a", maxOSNameLength)
	tests := []struct {
		name         string
		body         string
		family, info *string
	}{
		{"surrounding whitespace", `{"os":" freebsd\t","os_version":" FreeBSD 14\u00a0"}`,
			strPtr("BSD"), strPtr("FreeBSD 14")},
		{"blank version with a family", `{"os":"Linux","os_version":"  "}`, strPtr("Linux"), nil},
		{"blank family with a version", `{"os":"  ","os_version":"Debian 12"}`, nil, strPtr("Debian 12")},
		{"both blank", `{"active":true,"os":" ","os_version":"\t"}`, nil, nil},
		{"within the limit once trimmed", `{"os_version":" ` + longest + ` "}`, nil, &longest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &captureUpdateHostServicer{}

			w := putHost(t, svc, tt.body)

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotNil(t, svc.got)
			assert.Equal(t, tt.family, svc.got.OSFamily)
			assert.Equal(t, tt.info, svc.got.OSName)
		})
	}

	for _, field := range []string{"os", "os_version"} {
		t.Run(field+" too long", func(t *testing.T) {
			w := putHost(t, &captureUpdateHostServicer{}, `{"`+field+`":"`+longest+`a"}`)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

func TestHostHandler_UpdateHost_NoUpdatableFields(t *testing.T) {
	for _, body := range []string{`{}`, `{"hostname":null}`, `{"notes":null}`,
		`{"os":"","os_version":""}`, `{"os":"  "}`, `{"os_version":" \u00a0\t"}`} {
		t.Run(body, func(t *testing.T) {
			w := putHost(t, &captureUpdateHostServicer{}, body)

			assert.Equal(t, http.StatusBadRequest, w.Code)
			var raw map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
			assert.Contains(t, raw["message"], "no updatable fields")
		})
	}
}

func TestHostHandler_UpdateHost_NotesOnlySavesNotes(t *testing.T) {
	notes := "rack 4, owned by infra"
	svc := &captureUpdateHostServicer{host: &db.Host{ID: uuid.New(), Notes: &notes}}

	w := putHost(t, svc, `{"notes":"rack 4, owned by infra"}`)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got.Notes)
	assert.Equal(t, notes, *svc.got.Notes)
	assert.Nil(t, svc.got.Hostname, "a notes-only update must not touch hostname")

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Equal(t, notes, raw["notes"])
}

func TestHostHandler_UpdateHost_EmptyNotesClear(t *testing.T) {
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, `{"notes":""}`)

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got.Notes, "an explicit empty notes value must reach the DB layer")
	assert.Empty(t, *svc.got.Notes)

	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.NotContains(t, raw, "notes", "cleared notes are omitted from the response")
}

func TestHostHandler_UpdateHost_NotesTooLong(t *testing.T) {
	body, err := json.Marshal(map[string]string{"notes": strings.Repeat("a", maxHostNotesLength+1)})
	require.NoError(t, err)
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, string(body))

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Nil(t, svc.got, "an invalid request must not reach the service")
	var raw map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
	assert.Contains(t, raw["message"], "notes too long")
}

func TestHostHandler_UpdateHost_NotesAtLimitAccepted(t *testing.T) {
	body, err := json.Marshal(map[string]string{"notes": strings.Repeat("a", maxHostNotesLength)})
	require.NoError(t, err)
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, string(body))

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got.Notes)
	assert.Len(t, *svc.got.Notes, maxHostNotesLength)
}

func TestHostHandler_UpdateHost_NotesLimitCountsCharacters(t *testing.T) {
	// Multi-byte characters count once each, matching the error message.
	body, err := json.Marshal(map[string]string{"notes": strings.Repeat("ø", maxHostNotesLength)})
	require.NoError(t, err)
	svc := &captureUpdateHostServicer{}

	w := putHost(t, svc, string(body))

	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got)
}

func TestHostHandler_UpdateHost_ServiceErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"not found", apierrors.ErrNotFoundWithID("host", uuid.New().String()), http.StatusNotFound},
		{"database failure", fmt.Errorf("connection reset"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := putHost(t, &captureUpdateHostServicer{err: tt.err}, `{"hostname":"web-01"}`)

			assert.Equal(t, tt.want, w.Code)
		})
	}
}

func TestHostHandler_UpdateHost_ScheduledExclusion(t *testing.T) {
	for _, excluded := range []bool{true, false} {
		svc := &captureUpdateHostServicer{host: &db.Host{ExcludeScheduledScans: excluded}}
		w := putHost(t, svc, fmt.Sprintf(`{"exclude_scheduled_scans":%t}`, excluded))
		require.Equal(t, http.StatusOK, w.Code)
		require.NotNil(t, svc.got)
		require.NotNil(t, svc.got.ExcludeScheduledScans)
		assert.Equal(t, excluded, *svc.got.ExcludeScheduledScans)
		assert.Nil(t, svc.got.IgnoreScanning)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
		assert.Equal(t, excluded, raw["exclude_scheduled_scans"])
	}
	svc := &captureUpdateHostServicer{}
	w := putHost(t, svc, `{"exclude_scheduled_scans":"no"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Nil(t, svc.got)
}

func TestHostHandler_UpdateHost_VIP(t *testing.T) {
	reason := "MetalLB"
	svc := &captureUpdateHostServicer{host: &db.Host{IsVIP: true, VIPReason: &reason}}
	w := putHost(t, svc, `{"is_vip":true,"vip_reason":"MetalLB"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got.IsVIP)
	assert.True(t, *svc.got.IsVIP)
	assert.Equal(t, &reason, svc.got.VIPReason)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, true, raw["is_vip"])
	assert.Equal(t, reason, raw["vip_reason"])
	assert.NotContains(t, raw, "vip_hint")

	svc.host = &db.Host{VIPHint: "Virtual MAC prefix (HSRP)"}
	w = putHost(t, svc, `{"is_vip":false}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, svc.got.IsVIP)
	assert.False(t, *svc.got.IsVIP)
	assert.Nil(t, svc.got.VIPReason)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, false, raw["is_vip"])
	assert.Equal(t, svc.host.VIPHint, raw["vip_hint"])

	w = putHost(t, svc, `{"vip_reason":""}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Nil(t, svc.got.IsVIP)
	require.NotNil(t, svc.got.VIPReason)
	assert.Empty(t, *svc.got.VIPReason)
}

func TestHostHandler_UpdateHost_InvalidVIP(t *testing.T) {
	for _, body := range []string{
		`{"is_vip":"yes"}`, `{"vip_reason":false}`,
		`{"vip_reason":"` + strings.Repeat("a", maxHostNotesLength+1) + `"}`,
	} {
		svc := &captureUpdateHostServicer{}
		w := putHost(t, svc, body)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Nil(t, svc.got)
	}
}
