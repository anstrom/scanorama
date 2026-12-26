package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/metrics"
	"github.com/anstrom/scanorama/internal/services"
)

// cjk is three bytes in UTF-8, so a limit that counts bytes is reached after a
// third of the characters.
const cjk = "界"

// TestTextLimits_CountCharacters checks that each limit on user text accepts
// that many multi-byte characters and refuses one more.
func TestTextLimits_CountCharacters(t *testing.T) {
	hosts := &HostHandler{}
	profiles := &ProfileHandler{}
	schedules := &ScheduleHandler{}
	discoveries := &DiscoveryHandler{}
	networks := &NetworkHandler{}
	scans := &ScanHandler{}

	const cidr = "192.0.2.0/29"
	const ip = "192.0.2.1"
	const cron = "0 2 * * *"

	cases := []struct {
		name  string
		limit int
		check func(text string) error
	}{
		{"host hostname", maxHostnameLength, func(s string) error {
			return hosts.validateHostRequest(&HostRequest{IP: ip, Hostname: s})
		}},
		{"host description", maxHostDescriptionLength, func(s string) error {
			return hosts.validateHostRequest(&HostRequest{IP: ip, Description: s})
		}},
		{"host OS", maxOSInfoLength, func(s string) error {
			return hosts.validateHostRequest(&HostRequest{IP: ip, OS: s})
		}},
		{"host OS version", maxOSVersionLength, func(s string) error {
			return hosts.validateHostRequest(&HostRequest{IP: ip, OSVersion: s})
		}},
		{"host tag", maxHostTagLength, func(s string) error {
			return hosts.validateHostRequest(&HostRequest{IP: ip, Tags: []string{s}})
		}},
		{"host update hostname", maxHostnameLength, func(s string) error {
			return validateHostUpdateRequest(&HostUpdateRequest{Hostname: &s})
		}},
		{"host update OS", maxOSInfoLength, func(s string) error {
			return validateHostUpdateRequest(&HostUpdateRequest{OS: &s})
		}},
		{"host update OS version", maxOSInfoLength, func(s string) error {
			return validateHostUpdateRequest(&HostUpdateRequest{OSVersion: &s})
		}},
		{"tag list", maxHostTagLength, func(s string) error {
			return validateTagList([]string{s})
		}},
		{"profile name", maxProfileIDLength, func(s string) error {
			return profiles.validateBasicProfileFields(&ProfileRequest{Name: s, ScanType: "connect"})
		}},
		{"profile description", maxProfileDescLength, func(s string) error {
			return profiles.validateBasicProfileFields(
				&ProfileRequest{Name: "p", ScanType: "connect", Description: s})
		}},
		{"profile update name", maxProfileNameLength, func(s string) error {
			return profiles.validateProfileUpdateRequest(&ProfileRequest{Name: s})
		}},
		{"profile update description", maxProfileDescLength, func(s string) error {
			return profiles.validateProfileUpdateRequest(&ProfileRequest{Description: s})
		}},
		{"profile tag", maxProfileTagLength, func(s string) error {
			return profiles.validateProfileTags([]string{s})
		}},
		{"schedule name", maxScheduleNameLength, func(s string) error {
			return schedules.validateBasicScheduleFields(&ScheduleRequest{Name: s})
		}},
		{"schedule description", maxScheduleDescLength, func(s string) error {
			return schedules.validateBasicScheduleFields(&ScheduleRequest{Name: "s", Description: s})
		}},
		{"smart scan schedule name", maxScheduleNameLength, func(s string) error {
			return schedules.validateSmartScanScheduleRequest(
				&SmartScanScheduleRequest{Name: s, CronExpr: cron})
		}},
		{"schedule tag", maxScheduleTagLength, func(s string) error {
			return schedules.validateScheduleTags([]string{s})
		}},
		{"schedule notification email", maxScheduleNameLength, func(s string) error {
			// The limit is on the whole address.
			const domain = "@example.com"
			address := strings.TrimSuffix(s, strings.Repeat(cjk, len(domain))) + domain
			return schedules.validateScheduleOptions(
				&ScheduleRequest{NetworkID: uuid.New(), NotifyEmails: []string{address}})
		}},
		{"discovery job name", maxDiscoveryNameLength, func(s string) error {
			return discoveries.validateBasicFields(&DiscoveryRequest{Name: s, Networks: []string{cidr}})
		}},
		{"network name", maxNetworkNameLen, func(s string) error {
			return networks.validateCreateNetworkRequest(
				&CreateNetworkRequest{Name: s, CIDR: cidr, DiscoveryMethod: "tcp"})
		}},
		{"network update name", maxNetworkNameLen, func(s string) error {
			return networks.validateUpdateNetworkRequest(&UpdateNetworkRequest{Name: &s})
		}},
		{"network new name", maxNetworkNameLen, func(s string) error {
			return networks.validateRenameNetworkRequest(&RenameNetworkRequest{NewName: s})
		}},
		{"scan name", services.MaxScanNameLength, func(s string) error {
			return scans.validateScanRequest(
				&ScanRequest{Name: s, Targets: []string{ip}, ScanType: "connect", Ports: "22"})
		}},
		{"scan update name", services.MaxScanNameLength, func(s string) error {
			return validateScanUpdateRequest(&ScanRequest{Name: s})
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.NoError(t, tc.check(strings.Repeat(cjk, tc.limit)), "%d characters", tc.limit)
			err := tc.check(strings.Repeat(cjk, tc.limit+1))
			require.Error(t, err, "%d characters", tc.limit+1)
			assert.Contains(t, err.Error(), "max")
		})
	}
}

func TestSearchHandler_QueryLengthCountsCharacters(t *testing.T) {
	handler := NewSearchHandler(&mockSearchServicer{
		searchFn: func(context.Context, string, int) (*db.SearchResults, error) {
			return &db.SearchResults{}, nil
		},
	}, createTestLogger(), metrics.NewRegistry())

	for _, tc := range []struct {
		name string
		q    string
		want int
	}{
		{"one character", cjk, http.StatusBadRequest},
		{"two characters", strings.Repeat(cjk, 2), http.StatusOK},
		{"100 characters", strings.Repeat(cjk, 100), http.StatusOK},
		{"101 characters", strings.Repeat(cjk, 101), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/search?q="+url.QueryEscape(tc.q), nil)
			w := httptest.NewRecorder()
			handler.Search(w, req)

			assert.Equal(t, tc.want, w.Code, w.Body.String())
		})
	}
}

func TestHostHandler_UpdateCustomName_CountsCharacters(t *testing.T) {
	patch := func(t *testing.T, h *HostHandler, id uuid.UUID, name string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(CustomNameRequest{CustomName: &name})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPatch, "/hosts/"+id.String()+"/custom-name",
			strings.NewReader(string(body)))
		req = mux.SetURLVars(req, map[string]string{"id": id.String()})
		w := httptest.NewRecorder()
		h.UpdateCustomName(w, req)
		return w
	}

	for _, length := range []int{100, maxCustomNameLength} {
		h, store, _ := newHostHandlerWithMock(t)
		id := uuid.New()
		name := strings.Repeat(cjk, length)
		store.EXPECT().
			UpdateCustomName(gomock.Any(), id, &name).
			Return(&db.Host{ID: id, CustomName: &name}, nil)

		w := patch(t, h, id, name)

		require.Equal(t, http.StatusOK, w.Code, "%d characters: %s", length, w.Body.String())
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, name, resp["custom_name"])
	}

	h, _, _ := newHostHandlerWithMock(t)
	w := patch(t, h, uuid.New(), strings.Repeat(cjk, maxCustomNameLength+1))

	require.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "custom_name too long (max 255 characters)", resp["message"])
}
