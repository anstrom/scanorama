package handlers

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
)

// savedRankOrder is the saved identity.rank_order setting; it counts reads.
type savedRankOrder struct {
	order []string
	reads int
}

func (s *savedRankOrder) GetStringSliceSetting(context.Context, string) ([]string, error) {
	s.reads++
	return s.order, nil
}

// Every host response names a host by the order saved at the time of the
// request, and reads it once however many hosts it shows.
func TestHostHandler_SavedRankOrder(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	saved := &savedRankOrder{}
	h.WithIdentityRanking(services.NewIdentityRanking(saved, createTestLogger()))

	mdns := "printer.local"
	host := makeHost(uuid.New(), "192.0.2.5") // PTR name host.example.com
	host.MDNSName = &mdns
	other := makeHost(uuid.New(), "192.0.2.6")
	var filters []*db.HostFilters
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, gomock.Any()).AnyTimes().
		DoAndReturn(func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
			filters = append(filters, f)
			return []*db.Host{host, other}, 2, nil
		})
	store.EXPECT().GetHost(gomock.Any(), host.ID).Return(host, nil).AnyTimes()
	store.EXPECT().UpdateCustomName(gomock.Any(), host.ID, gomock.Any()).Return(host, nil).AnyTimes()

	serve := func(handle http.HandlerFunc, method, body, query string) *httptest.ResponseRecorder {
		router, _ := routerWithID(method, "/hosts/{id}", handle)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/hosts/"+host.ID.String()+query, strings.NewReader(body)))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w
	}
	object := func(w *httptest.ResponseRecorder) map[string]any {
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		return raw
	}
	views := map[string]func() map[string]any{
		"list": func() map[string]any {
			return object(serve(h.ListHosts, http.MethodGet, "", ""))["data"].([]any)[0].(map[string]any)
		},
		"detail": func() map[string]any { return object(serve(h.GetHost, http.MethodGet, "", "")) },
		"response to a change": func() map[string]any {
			return object(serve(h.UpdateCustomName, http.MethodPatch, `{"custom_name":null}`, ""))
		},
		"JSON export": func() map[string]any {
			var rows []map[string]any
			w := serve(h.ExportHosts, http.MethodGet, "", "?format=json")
			require.NoError(t, json.NewDecoder(w.Body).Decode(&rows))
			return rows[0]
		},
		"CSV export": func() map[string]any {
			rows, err := csv.NewReader(serve(h.ExportHosts, http.MethodGet, "", "").Body).ReadAll()
			require.NoError(t, err)
			row := map[string]any{}
			for i, column := range rows[0] {
				row[column] = rows[1][i]
			}
			return row
		},
	}
	for name, view := range views {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				order        []string
				name, source string
			}{
				{nil, "printer", "mdns"},
				{[]string{"ptr", "mdns", "cert", "snmp", "dns_zone"}, "host.example.com", "ptr"},
				{[]string{"mdns", "ptr", "cert", "snmp", "dns_zone"}, "printer", "mdns"},
			} {
				saved.order, saved.reads, filters = tc.order, 0, nil
				got := view()
				assert.Equal(t, tc.name, got["display_name"])
				assert.Equal(t, tc.source, got["display_name_source"])
				assert.Equal(t, 1, saved.reads)
				for _, f := range filters {
					if tc.order != nil {
						assert.Equal(t, tc.order, f.NameRankOrder, "the service sorts by the names shown")
					}
				}
				if candidates, _ := got["name_candidates"].([]any); name == "detail" {
					require.Len(t, candidates, 2)
					assert.Equal(t, tc.source, candidates[0].(map[string]any)["source"])
				}
			}
		})
	}
}

// The order of name sources decides which name is shown and nothing else: the
// evidence for the device, its products and its OS reads the same.
func TestHostHandler_RankOrderChangesOnlyTheName(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	saved := &savedRankOrder{}
	h.WithIdentityRanking(services.NewIdentityRanking(saved, createTestLogger()))
	host := makeHost(uuid.New(), "192.0.2.5") // PTR name host.example.com
	mdns, role, source, family := "USW-Flex.local", "switch", db.DeviceTypeSourceInferred, "Linux"
	host.MDNSName, host.DeviceType, host.DeviceTypeSource, host.OSFamily = &mdns, &role, &source, &family
	h.WithHostProducts(hostProductReadFunc(func([]uuid.UUID) (map[uuid.UUID]db.HostProducts, error) {
		return map[uuid.UUID]db.HostProducts{host.ID: {MDNSName: mdns, Current: []productcatalog.Product{
			{ID: "gitlab", Name: "GitLab", Kind: productcatalog.Software, Vendor: "GitLab"},
		}}}, nil
	}), &ProductsHandler{Catalog: products.LoadEmbedded})
	store.EXPECT().GetHost(gomock.Any(), host.ID).Return(host, nil).AnyTimes()
	router, _ := routerWithID(http.MethodGet, "/hosts/{id}", h.GetHost)

	response := func(order ...string) map[string]any {
		t.Helper()
		saved.order = order
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosts/"+host.ID.String(), http.NoBody))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var raw map[string]any
		require.NoError(t, json.NewDecoder(w.Body).Decode(&raw))
		return raw
	}
	first := response("mdns", "ptr", "cert", "snmp", "dns_zone")
	second := response("ptr", "mdns", "cert", "snmp", "dns_zone")
	assert.Equal(t, "USW-Flex", first["display_name"])
	assert.Equal(t, "host.example.com", second["display_name"])
	assert.ElementsMatch(t, first["name_candidates"], second["name_candidates"])
	device := first["products"].([]any)[0].(map[string]any)
	require.Equal(t, "ubiquiti-usw-flex", device["hardware_product_id"], "the name is evidence in either order")
	for _, field := range []string{"display_name", "display_name_source", "name_candidates"} {
		delete(first, field)
		delete(second, field)
	}
	assert.Equal(t, first, second)
}
