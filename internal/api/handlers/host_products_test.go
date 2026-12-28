package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/products"
	"github.com/anstrom/scanorama/internal/services"
	"github.com/anstrom/scanorama/internal/structured"
)

type hostProductReadFunc func([]uuid.UUID) (map[uuid.UUID]db.HostProducts, error)

func (f hostProductReadFunc) HostProducts(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]db.HostProducts, error) {
	return f(ids)
}

func TestHostProductSummaries(t *testing.T) {
	h, svc, _ := newHostHandlerWithMock(t)
	host, other := makeHost(uuid.New(), "192.0.2.1"), makeHost(uuid.New(), "192.0.2.2")
	private := "private note"
	host.ProductConfirmationReason = &private
	var calls [][]uuid.UUID
	catalog := &ProductsHandler{AuthEnabled: true, Catalog: products.LoadEmbedded}
	h.WithHostProducts(hostProductReadFunc(func(ids []uuid.UUID) (map[uuid.UUID]db.HostProducts, error) {
		calls = append(calls, ids)
		return map[uuid.UUID]db.HostProducts{
			host.ID: {ConfirmedID: "devialet", Model: "Phantom I 108 dB", Current: []productcatalog.Product{
				{ID: "gitlab", Name: "GitLab", Kind: productcatalog.Software, Vendor: "GitLab"},
			}},
		}, nil
	}), catalog)
	router := mux.NewRouter()
	router.HandleFunc("/hosts", h.ListHosts)
	router.HandleFunc("/hosts/{id}", h.GetHost)
	session := &auth.SessionInfo{ID: "session", Role: auth.RoleReadonly}
	ctx := context.WithValue(t.Context(), middleware.SessionInfoKey, session)
	request := func(path string) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), private)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
		return raw
	}
	want := []any{
		map[string]any{"product_id": "devialet", "kind": "device", "name": "Devialet",
			"manufacturer": "Devialet", "model": "Phantom I 108 dB"},
		map[string]any{"product_id": "gitlab", "kind": "software", "name": "GitLab", "manufacturer": "GitLab"},
	}
	for _, sort := range []string{"display_name", "last_seen", "knowledge_score"} {
		svc.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 2, 2).Return([]*db.Host{host, other}, int64(50), nil)
		rows := request("/hosts?page=2&page_size=2&sort_by=" + sort)["data"].([]any)
		assert.Equal(t, want, rows[0].(map[string]any)["products"])
		assert.Equal(t, []any{}, rows[1].(map[string]any)["products"])
		assert.Equal(t, [][]uuid.UUID{{host.ID, other.ID}}, calls)
		calls = nil
	}
	svc.EXPECT().GetHost(gomock.Any(), host.ID).Return(host, nil)
	assert.Equal(t, want, request("/hosts/" + host.ID.String())["products"])
	assert.Equal(t, [][]uuid.UUID{{host.ID}}, calls)
}

func TestHostProductSummariesUnavailable(t *testing.T) {
	h, svc, _ := newHostHandlerWithMock(t)
	host := makeHost(uuid.New(), "192.0.2.1")
	svc.EXPECT().GetHost(gomock.Any(), host.ID).Return(host, nil).Times(3)
	catalog := &ProductsHandler{AuthEnabled: true, Catalog: func() (*products.Catalog, error) {
		return nil, assert.AnError
	}}
	calls := 0
	h.WithHostProducts(hostProductReadFunc(func(_ []uuid.UUID) (map[uuid.UUID]db.HostProducts, error) {
		calls++
		if calls == 1 {
			return nil, assert.AnError
		}
		return map[uuid.UUID]db.HostProducts{host.ID: {ConfirmedID: "local-device", Model: "Custom"}}, nil
	}), catalog)
	router := mux.NewRouter()
	router.HandleFunc("/hosts/{id}", h.GetHost)
	read := func() any {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hosts/"+host.ID.String(), nil))
		require.Equal(t, http.StatusOK, rec.Code)
		var raw map[string]any
		require.NoError(t, json.NewDecoder(rec.Body).Decode(&raw))
		if calls == 1 {
			assert.Equal(t, true, raw["device_suggestions_disabled"])
		}
		return raw["products"]
	}
	assert.Equal(t, []any{}, read())
	assert.Zero(t, calls, "an anonymous request must not load private product data")
	catalog.AuthEnabled = false
	assert.Equal(t, []any{}, read(), "a product query failure keeps the host readable")
	assert.Equal(t, []any{map[string]any{
		"kind": "device", "product_id": "local-device", "name": "local-device", "model": "Custom",
	}}, read())
}

func TestHostProductInferredSummary(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	brand, automatic, declined, exact := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	page := hostProductPage{
		items: map[uuid.UUID]db.HostProducts{
			brand:    {ConfirmedID: "devialet"},
			declined: {Declined: true},
			exact:    {ConfirmedID: "devialet", Model: "Phantom Ultimate 108 dB"},
		},
		catalog: func() *products.Catalog { return catalog },
	}
	in := services.IdentityInputs{PTRRecords: []services.PTRObservation{{Name: "Phantom108dB-ABC123.lan"}}}
	want := HostProductSummary{
		ProductID: "devialet", Kind: "device", Name: "Devialet", Manufacturer: "Devialet",
		Model: "Phantom 108 dB", DetectionSource: "ptr", HardwareProductID: "devialet-phantom-108-db",
	}
	assert.Equal(t, []HostProductSummary{want}, page.forHost(&db.Host{ID: automatic}, &in))
	assert.Equal(t, []HostProductSummary{want}, page.forHost(&db.Host{ID: brand}, &in))
	assert.Equal(t, []HostProductSummary{}, page.forHost(&db.Host{ID: declined}, &in))
	want.Model, want.DetectionSource, want.HardwareProductID = "Phantom Ultimate 108 dB", "", ""
	assert.Equal(t, []HostProductSummary{want}, page.forHost(&db.Host{ID: exact}, &in))
	page.catalog = func() *products.Catalog { return nil }
	assert.Equal(t, []HostProductSummary{}, page.forHost(&db.Host{ID: automatic}, &in))
	assert.Equal(t, []HostProductSummary{{ProductID: "devialet", Kind: "device", Name: "devialet"}},
		page.forHost(&db.Host{ID: brand}, &in))
}

// A saved device answer hides an accepted OS or software product with the same ID.
// This is a known problem. The agreed rule compares kind and subject, so all three
// answers stay (#2162).
func TestHostProducts_SavedAnswerHidesSameID(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	current := []productcatalog.Product{
		{ID: "synology-dsm", Name: "DSM", Kind: productcatalog.OS},
		{ID: "plex", Name: "Plex Media Server", Kind: productcatalog.Software},
	}
	for saved, want := range map[string][][2]string{
		"":             {{"synology-dsm", "os"}, {"plex", "software"}},
		"synology-dsm": {{"synology-dsm", "device"}, {"plex", "software"}},
		"plex":         {{"plex", "device"}, {"synology-dsm", "os"}},
	} {
		host := &db.Host{ID: uuid.New()}
		page := hostProductPage{
			catalog: func() *products.Catalog { return catalog },
			items:   map[uuid.UUID]db.HostProducts{host.ID: {ConfirmedID: saved, Current: current}},
		}
		var got [][2]string
		for _, p := range page.forHost(host, &services.IdentityInputs{}) {
			got = append(got, [2]string{p.ProductID, p.Kind})
		}
		assert.Equal(t, want, got, saved)
	}
}

func TestHostProductLGWebOSTV(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	page := hostProductPage{catalog: func() *products.Catalog { return catalog }}
	deviceType, osName := "tv_media", "Amazon Fire TV"
	host := &db.Host{ID: uuid.New(), DeviceType: &deviceType, OSName: &osName}
	in := services.IdentityInputs{PTRRecords: []services.PTRObservation{{Name: "LGwebOSTV"}}}

	assert.Equal(t, []HostProductSummary{{
		ProductID: "lg", Kind: "device", Name: "LG", Manufacturer: "LG",
		HardwareProductID: "lg-webos-tv", DetectionSource: "ptr",
	}}, page.forHost(host, &in))
}

func TestSavedModelAndInventoryShareHardwareTarget(t *testing.T) {
	c, err := products.LoadEmbedded()
	require.NoError(t, err)
	host := &db.Host{ID: uuid.New()}
	item := db.HostProducts{ConfirmedID: "devialet", Model: "Phantom 108 dB", Current: []productcatalog.Product{
		{ID: "devialet-phantom-108-db", Name: "Phantom 108 dB", Kind: productcatalog.Hardware, Vendor: "Devialet"},
	}}
	page := hostProductPage{
		items:   map[uuid.UUID]db.HostProducts{host.ID: item},
		catalog: func() *products.Catalog { return c },
	}
	got := page.forHost(host, &services.IdentityInputs{})
	require.Len(t, got, 1)
	assert.Empty(t, got[0].DetectionSource)
	assert.Equal(t, item.Model, got[0].Model)
	item.Model = "Phantxm 108 dB"
	page.items[host.ID] = item
	assert.Len(t, page.forHost(host, &services.IdentityInputs{}), 2)
}

func TestRecognitionChoicesRespectPrivateOverrides(t *testing.T) {
	store, err := products.OpenStore(t.TempDir(), "")
	require.NoError(t, err)
	active := store.Snapshot()
	const id = "ubiquiti"
	choices := func(c *products.Catalog) []string {
		for _, row := range deviceChoices(c).Products {
			if row.ID == id {
				return row.Models
			}
		}
		return nil
	}
	require.Contains(t, choices(active.Catalog), "USW-Flex")
	preview, err := store.Preview(active.Revision, []products.LocalRule{{
		ID: "local-switches", Override: &products.Override{TargetID: id, TargetVersion: active.Entries[id].Version},
		YAML: `schema_version: 1
kind: product
id: ubiquiti
name: Ubiquiti
manufacturer: Ubiquiti
models: [Custom]
provenance: Synthetic
`,
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{"Custom"}, choices(preview.Catalog()))
	in := services.IdentityInputs{PTRRecords: []services.PTRObservation{{Name: "USW-Flex-2"}}}
	assert.Empty(t, (&hostProductPage{}).detectHardware(
		preview.Catalog(), &db.HostProducts{}, &in, services.DeviceHints{}))
}

func TestStructuredSuggestionSummary(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	rules, err := identity.LoadDeviceRecognition([]byte(`
version: 1
devices:
  - device_id: devialet
    brand: Devialet
    model_hints:
      - devialet-mania
    structured_hints:
      - id: speaker
        product: devialet-dione
        match: {source: lab.device, fields: {board: secret-board}}
`))
	require.NoError(t, err)
	host := &db.Host{ID: uuid.New()}
	item := db.HostProducts{Structured: []structured.Reply{{Source: "lab.device",
		Fields: map[string]string{"board": "secret-board"}}}}
	page := hostProductPage{catalog: func() *products.Catalog { return catalog }, recognition: rules,
		items: map[uuid.UUID]db.HostProducts{host.ID: item}}
	var resp HostResponse
	page.apply(&resp, page.currentHost(host), &services.IdentityInputs{})
	require.Len(t, resp.Products, 1)
	assert.Equal(t, "lab.device", resp.Products[0].DetectionSource)
	assert.Equal(t, "devialet-dione", resp.Products[0].HardwareProductID)
	data, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "secret-board")
	other := "Mania"
	host.MDNSModel = &other
	page.apply(&resp, page.currentHost(host), &services.IdentityInputs{})
	require.Len(t, resp.Products, 1, "cached display history is not current evidence")
	item.Structured = append(item.Structured, structured.Reply{Source: "mdns.device",
		Fields: map[string]string{"model": other}})
	page.items[host.ID] = item
	page.apply(&resp, page.currentHost(host), &services.IdentityInputs{})
	assert.Empty(t, resp.Products)
	assert.True(t, resp.DeviceSuggestionsDisabled)
	host.MDNSModel = nil
	item.Structured = item.Structured[:1]
	item.ConfirmedID, item.Model = "devialet", other
	page.items[host.ID] = item
	page.apply(&resp, page.currentHost(host), &services.IdentityInputs{})
	require.Len(t, resp.Products, 1)
	assert.Equal(t, other, resp.Products[0].Model)
	assert.Empty(t, resp.Products[0].DetectionSource)
	page.items[host.ID] = db.HostProducts{Declined: true, Structured: item.Structured}
	page.apply(&resp, page.currentHost(host), &services.IdentityInputs{})
	assert.Empty(t, resp.Products)
	assert.True(t, resp.DeviceSuggestionsDisabled)
}

func TestUniFiDiscoverySummary(t *testing.T) {
	catalog, err := products.LoadEmbedded()
	require.NoError(t, err)
	host := &db.Host{ID: uuid.New()}
	reply := structured.Reply{Source: "ubiquiti.discovery", Fields: map[string]string{
		"platform": "UFP-UAP-B", "chipset": "MT7622_SOC", "board": "a620", "name": "private-name",
	}}
	page := hostProductPage{
		catalog: func() *products.Catalog { return catalog },
		items:   map[uuid.UUID]db.HostProducts{host.ID: {Structured: []structured.Reply{reply}}},
	}
	assert.Equal(t, []HostProductSummary{{
		ProductID: "ubiquiti", HardwareProductID: "ubiquiti-u6-lr", Manufacturer: "Ubiquiti",
		Kind: "device", Name: "Ubiquiti", Model: "U6-LR", DetectionSource: "ubiquiti.discovery",
	}}, page.forHost(host, &services.IdentityInputs{}))
	reply.Fields["board"] = "ffff"
	assert.Empty(t, page.forHost(host, &services.IdentityInputs{}))
}

func TestLinkedModelRetainsConfirmedProduct(t *testing.T) {
	c, err := products.LoadEmbedded()
	require.NoError(t, err)
	role, model := "tv_media", "WiiM Pro"
	host := &db.Host{ID: uuid.New(), DeviceType: &role, MDNSModel: &model}
	for _, id := range []string{"wiim", "wiim-pro"} {
		page := hostProductPage{catalog: func() *products.Catalog { return c },
			items: map[uuid.UUID]db.HostProducts{host.ID: {ConfirmedID: id, CertIssuers: []string{"WiiM Pro"}}}}
		rows := page.forHost(host, &services.IdentityInputs{})
		require.Len(t, rows, 1)
		assert.Equal(t, id, rows[0].ProductID)
		assert.Equal(t, "wiim-pro", rows[0].HardwareProductID)
		assert.Equal(t, "WiiM Pro", rows[0].Model)
	}
}

func TestBundledPickerUsesHardwareChoices(t *testing.T) {
	c, err := products.LoadEmbedded()
	require.NoError(t, err)
	r, err := identity.DefaultDeviceRecognition()
	require.NoError(t, err)
	choices := make(map[string][]string)
	for _, row := range deviceChoices(c).Products {
		choices[row.ID] = row.Models
		for _, label := range row.Models {
			match := identity.ModelMatch{DeviceID: row.ID, Model: label}
			selected, ok := r.Selection(match)
			require.True(t, ok)
			require.NotEmpty(t, selected.ID)
			require.Equal(t, r.HardwareID(match), selected.ID)
			require.Equal(t, row.Manufacturer, selected.Vendor)
		}
	}
	require.Len(t, choices["devialet"], 14)
	require.Contains(t, choices["devialet"], "Phantom 108 dB")
	require.Empty(t, choices["wiim"])
	require.Empty(t, choices["plejd-gateway"])
	require.Empty(t, choices["plex"])
	require.Empty(t, choices["synology-dsm"])
}

func TestSavedWiiMModelUsesInventoryTarget(t *testing.T) {
	c, err := products.LoadEmbedded()
	require.NoError(t, err)
	host := &db.Host{ID: uuid.New()}
	page := hostProductPage{
		catalog: func() *products.Catalog { return c },
		items: map[uuid.UUID]db.HostProducts{host.ID: {
			ConfirmedID: "wiim", Model: "WiiM Pro",
			Current: []productcatalog.Product{{ID: "wiim-pro", Kind: productcatalog.Hardware, Model: "WiiM Pro"}},
		}},
	}
	require.Equal(t, "wiim-pro", page.confirmedHardwareID("wiim", "WiiM Pro"))
	rows := page.forHost(host, &services.IdentityInputs{})
	require.Len(t, rows, 1)
	require.Equal(t, "wiim", rows[0].ProductID)
	require.Equal(t, "WiiM Pro", rows[0].Model)
	require.Empty(t, rows[0].DetectionSource)
}

func TestCurrentCertSubjects(t *testing.T) {
	subjects := []services.CertSubject{{Name: "Old.example.test"}, {Name: "NEW.example.test."}}
	assert.Equal(t, subjects[1:], currentCertSubjects(subjects, []string{"new.example.test"}))
	assert.Empty(t, currentCertSubjects(subjects, nil))
	assert.Len(t, subjects, 2, "the names of the host stay as they are")
	assert.Equal(t, "Old.example.test", subjects[0].Name)
}
