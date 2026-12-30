package handlers

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/anstrom/scanorama/internal/api/handlers/mocks"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
)

// sampleHost builds a minimal *db.Host for export tests.
func sampleHost(ip string) *db.Host {
	hostname := "testhost.local"
	vendor := "Acme Corp"
	osFamily := "Linux"
	return &db.Host{
		IPAddress: db.IPAddr{IP: net.ParseIP(ip)},
		Hostname:  &hostname,
		Vendor:    &vendor,
		OSFamily:  &osFamily,
		Status:    "up",
		OpenPorts: 3,
		FirstSeen: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		LastSeen:  time.Date(2026, 5, 18, 0, 0, 0, 0, time.UTC),
	}
}

func TestHostHandler_ExportHosts_DefaultsToCSV(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	// Returning 1 host (< exportPageSize) ends the loop on the first page.
	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{sampleHost("10.0.0.1")}, int64(1), nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Disposition"), "hosts-")
	assert.Contains(t, w.Header().Get("Content-Disposition"), ".csv")
	assert.Contains(t, w.Header().Get("Content-Type"), "text/csv")
}

func TestHostHandler_ExportHosts_CSVFormat(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	host := sampleHost("192.168.1.1")
	notes := "rack 4, \"spare\"\nline two"
	host.Notes = &notes

	// One host returned on first page — loop stops without a second call.
	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{host}, int64(1), nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=csv", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	r := csv.NewReader(strings.NewReader(w.Body.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2) // header + 1 data row

	header := rows[0]
	assert.Equal(t, "ip", header[0])
	assert.Equal(t, "hostname", header[1])
	assert.Equal(t, "open_port_count", header[8])
	assert.Equal(t, "device_type", header[9])
	assert.Equal(t, "notes", header[10])
	assert.Equal(t, []string{"display_name", "display_name_source"}, header[11:13], "new columns come last")

	data := rows[1]
	assert.Equal(t, "192.168.1.1", data[0])
	assert.Equal(t, "testhost.local", data[1])
	assert.Equal(t, "up", data[5])
	assert.Equal(t, "3", data[8]) // open_port_count field (OpenPorts)
	assert.Equal(t, "unknown", data[9], "unclassified hosts export as unknown")
	assert.Equal(t, "rack 4, \"spare\"\nline two", data[10])
}

func TestHostHandler_ExportHosts_JSONFormat(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	host := sampleHost("10.1.2.3")

	// One host — loop stops after the first page.
	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{host}, int64(1), nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=json", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
	assert.Contains(t, w.Header().Get("Content-Disposition"), ".json")

	body := w.Body.String()
	// Must be a JSON array.
	var rows []map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(body), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "10.1.2.3", rows[0]["ip"])
	assert.Equal(t, "testhost.local", rows[0]["hostname"])
	assert.Equal(t, "up", rows[0]["status"])
	assert.Equal(t, float64(3), rows[0]["open_port_count"])
	assert.Equal(t, "unknown", rows[0]["device_type"])
	assert.Equal(t, "", rows[0]["notes"], "a host without notes exports an empty string")
}

// An export carries the display name and, unchanged, the stored hostname.
func TestHostHandler_ExportHosts_DisplayName(t *testing.T) {
	named, unnamed := ptrNamedHost(uuid.New()), &db.Host{ID: uuid.New()}
	named.IPAddress = db.IPAddr{IP: net.ParseIP("192.0.2.10")}
	unnamed.IPAddress = db.IPAddr{IP: net.ParseIP("192.0.2.12")}
	export := func(format string) string {
		h, store, ctrl := newHostHandlerWithMock(t)
		defer ctrl.Finish()
		store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
			Return([]*db.Host{named, unnamed}, int64(2), nil)
		w := httptest.NewRecorder()
		h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format="+format, nil))
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}

	lines, err := csv.NewReader(strings.NewReader(export("csv"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, lines, 3)
	assert.Equal(t, "old.example.test", lines[1][1])
	assert.Equal(t, []string{"new.example.test", "ptr"}, lines[1][11:13])
	assert.Equal(t, []string{"192.0.2.12", "ip"}, lines[2][11:13])

	var rows []map[string]any
	require.NoError(t, json.Unmarshal([]byte(export("json")), &rows))
	require.Len(t, rows, 2)
	assertPTRNamed(t, rows[0])
	assert.Equal(t, "192.0.2.12", rows[1]["display_name"])
	assert.Equal(t, "ip", rows[1]["display_name_source"])
}

func TestHostHandler_ExportHosts_JSONIncludesNotes(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	host := sampleHost("10.1.2.4")
	notes := "swap the disk"
	host.Notes = &notes
	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{host}, int64(1), nil)

	w := httptest.NewRecorder()
	h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=json", nil))

	var rows []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "swap the disk", rows[0]["notes"])
}

func TestHostHandler_ExportHosts_ContentDispositionFilename(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{}, int64(0), nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	cd := w.Header().Get("Content-Disposition")
	assert.True(t, strings.HasPrefix(cd, `attachment; filename="`), "expected attachment; got: %s", cd)
	assert.Contains(t, cd, "hosts-")
}

// Sorting by display name resolves the names of every host, so an export does
// it once, not once per page.
func TestHostHandler_ExportHosts_SortByDisplayName(t *testing.T) {
	ids := make([]uuid.UUID, exportPageSize+1)
	for i := range ids {
		ids[i] = uuid.New()
	}
	for _, format := range []string{"csv", "json"} {
		t.Run(format, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			store.EXPECT().ListHostIDsByName(gomock.Any(), gomock.Any()).Times(1).Return(ids, nil)
			gomock.InOrder(
				// A host deleted meanwhile makes a page short; the export goes on.
				store.EXPECT().ListHostsByID(gomock.Any(), ids[:exportPageSize]).
					Return([]*db.Host{sampleHost("192.0.2.1")}, nil),
				store.EXPECT().ListHostsByID(gomock.Any(), ids[exportPageSize:]).
					Return([]*db.Host{sampleHost("192.0.2.2")}, nil),
			)
			w := httptest.NewRecorder()
			h.ExportHosts(w, httptest.NewRequest(http.MethodGet,
				"/api/v1/hosts/export?sort_by=display_name&format="+format, nil))
			require.Equal(t, http.StatusOK, w.Code)
			body := w.Body.String()
			first, second := strings.Index(body, "192.0.2.1"), strings.Index(body, "192.0.2.2")
			assert.Positive(t, first)
			assert.Greater(t, second, first)
			if format == "json" {
				assert.True(t, json.Valid(w.Body.Bytes()))
			}
		})
	}
}

func TestHostHandler_ExportHosts_SortByDisplayName_Errors(t *testing.T) {
	for name, expect := range map[string]func(store *mocks.MockHostServicer){
		"names": func(store *mocks.MockHostServicer) {
			store.EXPECT().ListHostIDsByName(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))
		},
		"page": func(store *mocks.MockHostServicer) {
			store.EXPECT().ListHostIDsByName(gomock.Any(), gomock.Any()).Return([]uuid.UUID{uuid.New()}, nil)
			store.EXPECT().ListHostsByID(gomock.Any(), gomock.Any()).Return(nil, fmt.Errorf("db error"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			expect(store)
			w := httptest.NewRecorder()
			h.ExportHosts(w, httptest.NewRequest(http.MethodGet,
				"/api/v1/hosts/export?sort_by=display_name&format=json", nil))
			assert.Equal(t, http.StatusInternalServerError, w.Code)
		})
	}
}

func TestHostHandler_ExportHosts_MultiPage_CSV(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	// Build a full first page of hosts.
	page1 := make([]*db.Host, exportPageSize)
	for i := range page1 {
		page1[i] = sampleHost(fmt.Sprintf("10.0.%d.%d", i/256, i%256))
	}
	page2 := []*db.Host{sampleHost("10.1.0.1")}

	// First call returns a full page → loop continues.
	// Second call returns a partial page → loop exits.
	gomock.InOrder(
		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
			Return(page1, int64(exportPageSize+1), nil),
		store.EXPECT().
			ListHosts(gomock.Any(), gomock.Any(), exportPageSize, exportPageSize).
			Return(page2, int64(exportPageSize+1), nil),
	)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=csv", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	r := csv.NewReader(strings.NewReader(w.Body.String()))
	rows, err := r.ReadAll()
	require.NoError(t, err)
	// header + exportPageSize data rows + 1 overflow row
	assert.Len(t, rows, exportPageSize+2)
}

// #1281: a bad ?network= used to fail in the database as a 500.
func TestHostHandler_ExportHosts_RejectsInvalidNetworkFilter(t *testing.T) {
	h, _, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?network=not-a-cidr", nil)
	w := httptest.NewRecorder()
	h.ExportHosts(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "not an IP address or CIDR range")
}

func TestCSVSafe(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "",
		"plain":             "plain",
		"=1+1":              "'=1+1",
		"+cmd":              "'+cmd",
		"-2":                "'-2",
		"@SUM(A1)":          "'@SUM(A1)",
		"\tx":               "'\tx",
		"\rx":               "'\rx",
		"a=b":               "a=b",
		"10.0.0.0/24;=evil": "10.0.0.0/24;=evil",
	} {
		assert.Equal(t, want, csvSafe(in), "input %q", in)
	}
}

func TestHostHandler_ExportHosts_CSVNeutralizesFormulas(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()

	host := sampleHost("192.168.1.9")
	evil := "=HYPERLINK(\"http://evil\")"
	host.Hostname = &evil
	notes := "@notes"
	host.Notes = &notes
	custom := "+cmd"
	host.CustomName = &custom
	store.EXPECT().
		ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{host}, int64(1), nil)

	w := httptest.NewRecorder()
	h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format=csv", nil))

	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "'"+evil, rows[1][1])
	assert.Equal(t, "'@notes", rows[1][10])
	assert.Equal(t, "'+cmd", rows[1][11])
}

func TestExportDeviceAnswers(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	host := sampleHost("192.0.2.14")
	host.ID = uuid.New()
	guess := &identity.ObservedItem{Evidence: identity.Evidence{Name: "=Example kernel"}, Family: "Linux"}
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{host}, int64(1), nil).Times(2)
	h.WithHostIdentities(mockHostIdentities{resolve: func(
		ids []uuid.UUID,
	) (map[uuid.UUID]identity.HostIdentity, error) {
		assert.Equal(t, []uuid.UUID{host.ID}, ids)
		a := identity.Answer{State: identity.AnswerUnidentified, SuggestionState: identity.SuggestionsAvailable,
			Shown: &identity.Shown{Label: "=Example", Source: "dns.reverse"},
			Suggestions: []identity.Suggestion{{
				Label: "=Example", Evidence: identity.AnswerEvidence{Source: "dns.reverse"},
			}}}
		system := identity.OSAnswer{Answer: identity.Answer{State: identity.AnswerUnidentified}, NmapGuess: guess}
		return map[uuid.UUID]identity.HostIdentity{host.ID: {Hardware: a, OS: system}}, nil
	}})
	download := func(format string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format="+format, nil))
		require.Equal(t, http.StatusOK, w.Code)
		return w
	}
	var data []map[string]any
	require.NoError(t, json.Unmarshal(download("json").Body.Bytes(), &data))
	require.Len(t, data, 1)
	assert.Empty(t, data[0]["os"])
	assert.NotContains(t, data[0], "nmap_guess")
	assert.Equal(t, "=Example", data[0]["device"])
	assert.Equal(t, "unidentified", data[0]["device_state"])
	assert.Equal(t, "dns.reverse", data[0]["device_source"])
	guess = nil // The cached family alone must not appear in the CSV either.
	rows, err := csv.NewReader(download("csv").Body).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"'=Example", "unidentified", "dns.reverse", "available"}, rows[1][13:17])
	assert.Equal(t, []string{"device_description"}, rows[0][17:])
	assert.NotContains(t, strings.Join(rows[1], ","), "Example kernel")
	assert.Empty(t, rows[1][4])
}

func TestExportUnidentifiedDevice(t *testing.T) {
	var row hostExportRow
	row.setDevice(&identity.Answer{State: identity.AnswerUnidentified, Description: new("=Example · Printer"),
		SuggestionState: identity.SuggestionsConflicting})
	encoded, err := json.Marshal(row)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(encoded, &fields))
	assert.Equal(t, "", fields["device"])
	assert.Equal(t, "=Example · Printer", fields["device_description"])
	assert.Equal(t, []string{"", "unidentified", "", "conflicting", "'=Example · Printer"}, row.csv()[13:])
}

func TestExportDeviceConflictAlongsideChoice(t *testing.T) {
	label, source := "Lab model", identity.SourceOperator
	row := hostExportRow{}
	row.setDevice(&identity.Answer{State: identity.AnswerAccepted, Label: &label, Source: &source,
		Shown:           &identity.Shown{Label: label, Source: string(source)},
		SuggestionState: identity.SuggestionsConflicting})
	encoded, err := json.Marshal(row)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"device_suggestion_state":"conflicting"`)
	assert.Equal(t, []string{label, "accepted", string(source), "conflicting"}, row.csv()[13:17])
}

func TestExportHostFailure(t *testing.T) {
	for _, failure := range []string{"read", "resolve"} {
		for _, format := range []string{"csv", "json"} {
			for _, failAt := range []int{0, 1} {
				t.Run(fmt.Sprintf("%s/%s/page%d", failure, format, failAt+1), func(t *testing.T) {
					h, store, c := newHostHandlerWithMock(t)
					defer c.Finish()
					host := sampleHost("192.0.2.1")
					if failAt > 0 {
						page := make([]*db.Host, exportPageSize)
						for i := range page {
							page[i] = host
						}
						store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
							Return(page, int64(exportPageSize+1), nil)
					}
					var readErr error
					if failure == "read" {
						readErr = fmt.Errorf("read failed")
					}
					store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), failAt*exportPageSize, exportPageSize).
						Return([]*db.Host{host}, int64(1), readErr)
					calls := 0
					resolve := func([]uuid.UUID) (map[uuid.UUID]identity.HostIdentity, error) {
						if calls == failAt {
							return nil, fmt.Errorf("resolver unavailable")
						}
						calls++
						return map[uuid.UUID]identity.HostIdentity{host.ID: {}}, nil
					}
					h.WithHostIdentities(mockHostIdentities{resolve: resolve})
					w := httptest.NewRecorder()
					h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/hosts/export?format="+format, nil))
					assert.Equal(t, http.StatusInternalServerError, w.Code)
					assert.Empty(t, w.Header().Get("Content-Disposition"))
					assert.NotContains(t, w.Body.String(), "192.0.2.1")
					assert.True(t, json.Valid(w.Body.Bytes()))
				})
			}
		}
	}
}

func TestHostAndExportUseLeadingSuggestions(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	const address = "192.0.2.55"
	host := sampleHost(address)
	host.ID = uuid.New()
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	at := time.Now()
	in := identity.ResolverInput{Host: identity.HostFacts{Address: address}}
	for i, family := range []string{"Linux", "Linux", "Windows"} {
		source := fmt.Sprintf("source-%d", i)
		device := "wiim-pro"
		if family == "Windows" {
			device = "apple-iphone-6"
		}
		r := identity.Report{Endpoint: identity.Endpoint{Address: address}, Source: source, ObservedAt: at,
			Kind: "os", Strength: identity.StrengthObserved, Release: identity.Release{Family: family}}
		in.Reports = append(in.Reports, r)
		r.Kind, r.Target.ProductID, r.Release = "hardware", device, identity.Release{}
		in.Reports = append(in.Reports, r)
	}
	view := identity.ProductLookup(catalog.ProductInfo).DetectedDevice(&in, at, 0)
	response := h.identifiedHost(host, view)
	assert.Equal(t, "Linux", response.Identity.OS.Shown.Label)
	assert.Nil(t, response.Identity.OS.Family)
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return([]*db.Host{host}, int64(1), nil).Times(2)
	h.WithHostIdentities(mockHostIdentities{resolve: func([]uuid.UUID) (map[uuid.UUID]identity.HostIdentity, error) {
		return map[uuid.UUID]identity.HostIdentity{host.ID: view}, nil
	}})
	download := func(format string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ExportHosts(w, httptest.NewRequest(http.MethodGet, "/api/v1/hosts/export?format="+format, nil))
		require.Equal(t, http.StatusOK, w.Code)
		return w
	}
	var data []map[string]any
	require.NoError(t, json.Unmarshal(download("json").Body.Bytes(), &data))
	require.Len(t, data, 1)
	assert.Equal(t, "Linux", data[0]["os"])
	assert.Equal(t, "WiiM Pro", data[0]["device"])
	assert.Equal(t, "conflicting", data[0]["device_suggestion_state"])
	rows, err := csv.NewReader(download("csv").Body).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "Linux", rows[1][4])
	assert.Equal(t, []string{"WiiM Pro", "unidentified", "source-0", "conflicting"}, rows[1][13:17])
}

func TestExportSpoolFailures(t *testing.T) {
	for _, failure := range []string{"create", "csv", "json"} {
		t.Run(failure, func(t *testing.T) {
			h, store, ctrl := newHostHandlerWithMock(t)
			defer ctrl.Finish()
			w := httptest.NewRecorder()
			w.Header().Set("Content-Disposition", "attachment")
			req := httptest.NewRequest(http.MethodGet, "/hosts/export", nil)
			create := func(string, string) (*os.File, error) {
				if failure == "create" {
					return nil, os.ErrPermission
				}
				file, err := os.CreateTemp(t.TempDir(), "test")
				require.NoError(t, err)
				require.NoError(t, file.Close())
				return os.Open(file.Name()) // read-only, so even the CSV flush fails
			}
			if failure == "csv" {
				store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
					Return(nil, int64(0), nil)
			}
			h.downloadExport(w, req, &db.HostFilters{}, failure, create)
			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.Empty(t, w.Header().Get("Content-Disposition"))
			assert.True(t, json.Valid(w.Body.Bytes()))
		})
	}
}

type exportSink struct {
	http.ResponseWriter
	deadline time.Time
	onWrite  func()
}

func (w *exportSink) SetWriteDeadline(at time.Time) error {
	w.deadline = at
	return nil
}

func (w *exportSink) Write(data []byte) (int, error) {
	w.onWrite()
	return w.ResponseWriter.Write(data)
}

func TestExportReleasesReadBeforeCopy(t *testing.T) {
	h, store, ctrl := newHostHandlerWithMock(t)
	defer ctrl.Finish()
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = pool.Close() }()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT transaction_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
	mock.ExpectRollback()
	read, err := db.NewIdentityRepository(&db.DB{DB: sqlx.NewDb(pool, "sqlmock")}).BeginInventory(t.Context())
	require.NoError(t, err)
	defer read.Close()
	ctx := read.Context(t.Context())
	out := httptest.NewRecorder()
	sink := &exportSink{ResponseWriter: out, onWrite: func() {
		require.Nil(t, db.InventoryFrom(ctx))
		require.NoError(t, mock.ExpectationsWereMet())
	}}
	store.EXPECT().ListHosts(gomock.Any(), gomock.Any(), 0, exportPageSize).
		Return(nil, int64(0), nil)
	start := time.Now()
	h.ExportHosts(sink, httptest.NewRequestWithContext(ctx, http.MethodGet, "/hosts/export?format=json", nil))
	assert.Equal(t, "[]", out.Body.String())
	assert.True(t, sink.deadline.After(start.Add(10*time.Second)))
	assert.False(t, sink.deadline.After(time.Now().Add(exportWriteTimeout)))
}
