//go:build integration || inventorybench

package inventory

// Requests go through the server's router: authentication, handlers,
// services, repositories and product summaries, as a client gets them.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api"
	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/test/helpers"
)

const apiKey = "sk_test_inventory_benchmark_key_0000000000"

const (
	pageSize     = 50
	maxPageSize  = 100
	missingNames = `{"field":"missing","cmp":"is","value":"name"}`
)

// createDatabase makes an empty database next to server's, through admin, and
// drops it with the test. Close admin with a cleanup registered before this.
func createDatabase(t *testing.T, ctx context.Context, admin *db.DB, server db.Config, name string) *db.Config {
	t.Helper()
	_, err := admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(name))
	require.NoError(t, err)
	t.Cleanup(func() { helpers.DropScratchDatabase(admin, name, t.Logf) })
	server.Database = name
	// The defaults of a server installation.
	server.MaxOpenConns, server.MaxIdleConns = config.DefaultMaxOpenConns, config.DefaultMaxIdleConns
	return &server
}

func connect(t *testing.T, ctx context.Context, cfg *db.Config) *db.DB {
	t.Helper()
	database, err := db.ConnectAndMigrate(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// through returns cfg with its connections going through a recording proxy.
func through(t *testing.T, cfg *db.Config) (*db.Config, *proxy) {
	t.Helper()
	p := newProxy(t, net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	proxied := *cfg
	proxied.Host, proxied.Port = "127.0.0.1", p.port()
	return &proxied, p
}

type client struct{ router http.Handler }

func newClient(t *testing.T, database *db.DB) *client {
	t.Helper()
	// Request logs would be written for every measured request.
	previous := logging.Default()
	logging.SetDefault(&logging.Logger{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(func() { logging.SetDefault(previous) })
	cfg := &config.Config{API: config.APIConfig{
		Host: "127.0.0.1", Port: 8080, ReadTimeout: time.Minute, WriteTimeout: time.Minute,
		IdleTimeout: time.Minute, MaxHeaderBytes: 1 << 20, AuthEnabled: true, APIKeys: []string{apiKey},
	}}
	cfg.Daemon.WorkDir = t.TempDir() // the private product catalog lives here
	server, err := api.New(cfg, database)
	require.NoError(t, err)
	return &client{router: server.GetRouter()}
}

func (c *client) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", apiKey)
	w := httptest.NewRecorder()
	c.router.ServeHTTP(w, req)
	return w
}

// query is one list or coverage request.
type query struct {
	coverage           bool
	byName, descending bool
	missingName        bool
	status, search     string
	network            string
	sortBy             string
	page, size         int
}

func (q query) path() string {
	v := url.Values{}
	path := "/hosts"
	if q.coverage {
		path += "/coverage"
	}
	if q.byName {
		v.Set("sort_by", "display_name")
		v.Set("sort_order", "asc")
		if q.descending {
			v.Set("sort_order", "desc")
		}
	}
	if q.sortBy != "" {
		v.Set("sort_by", q.sortBy)
	}
	if q.missingName {
		v.Set("filter", missingNames)
	}
	for key, value := range map[string]string{"status": q.status, "search": q.search, "network": q.network} {
		if value != "" {
			v.Set(key, value)
		}
	}
	if q.page > 1 {
		v.Set("page", strconv.Itoa(q.page))
	}
	if q.size != 0 {
		v.Set("page_size", strconv.Itoa(q.size))
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

func (q query) keep() func(*Host) bool {
	var conditions []func(*Host) bool
	if q.missingName {
		conditions = append(conditions, isNameless)
	}
	if q.status == "up" {
		conditions = append(conditions, isUp)
	}
	if q.search != "" {
		conditions = append(conditions, matches(q.search))
	}
	if q.network != "" {
		conditions = append(conditions, inSelectiveNetwork)
	}
	return func(h *Host) bool {
		for _, c := range conditions {
			if !c(h) {
				return false
			}
		}
		return true
	}
}

// expectedIDs are the IDs of all hosts q lists, in order.
func (q query) expectedIDs(hosts []*Host, order []string) []string {
	selected := filtered(hosts, q.keep())
	if q.byName {
		return byName(selected, order, !q.descending)
	}
	return byLastSeen(selected)
}

type listedHost struct {
	ID           string                `json:"id"`
	DisplayName  string                `json:"display_name"`
	Identity     identity.HostIdentity `json:"identity"`
	MDNSServices []MDNSService         `json:"mdns_services"`
}

type hostList struct {
	Data       []listedHost `json:"data"`
	Pagination struct {
		TotalItems int `json:"total_items"`
	} `json:"pagination"`
}

func (c *client) list(t *testing.T, q query) hostList {
	t.Helper()
	w := c.do(http.MethodGet, q.path(), "")
	require.Equal(t, http.StatusOK, w.Code, "%s: %s", q.path(), w.Body.String())
	var out hostList
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func (c *client) coverage(t *testing.T, q query) coverage {
	t.Helper()
	q.coverage = true
	w := c.do(http.MethodGet, q.path(), "")
	require.Equal(t, http.StatusOK, w.Code, "%s: %s", q.path(), w.Body.String())
	var out struct {
		Total   int `json:"total"`
		Missing struct {
			Name       int `json:"name"`
			OS         int `json:"os"`
			DeviceType int `json:"device_type"`
			MAC        int `json:"mac"`
			Ports      int `json:"ports"`
			Services   int `json:"services"`
		} `json:"missing"`
		Stale         int `json:"not_port_scanned_7d"`
		WithOpenPorts int `json:"with_open_ports"`
		Score         struct {
			Below25 int `json:"0_25"`
			Below50 int `json:"25_50"`
			Below75 int `json:"50_75"`
			Top     int `json:"75_100"`
		} `json:"knowledge_score"`
		AverageScore float64 `json:"avg_knowledge_score"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	m := out.Missing
	return coverage{Total: out.Total, Name: m.Name, OS: m.OS, DeviceType: m.DeviceType, MAC: m.MAC,
		Ports: m.Ports, Services: m.Services, Stale: out.Stale, WithOpenPorts: out.WithOpenPorts,
		ScoreBands:   [4]int{out.Score.Below25, out.Score.Below50, out.Score.Below75, out.Score.Top},
		AverageScore: rounded(out.AverageScore)}
}

func (c *client) setRankOrder(t *testing.T, order []string) {
	t.Helper()
	value, err := json.Marshal(order)
	require.NoError(t, err)
	body, err := json.Marshal(map[string]string{"key": "identity.rank_order", "value": string(value)})
	require.NoError(t, err)
	w := c.do(http.MethodPut, "/admin/settings", string(body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// checkList compares pages of q with the expected order and total: every page
// when all is set, otherwise the first two, a middle one and the last.
func (c *client) checkList(t *testing.T, hosts []*Host, q query, order []string, all bool) {
	t.Helper()
	want := q.expectedIDs(hosts, order)
	byID := make(map[string]*Host, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
	}
	q.size = pageSize
	if all {
		q.size = maxPageSize
	}
	last := max(1, (len(want)+q.size-1)/q.size)
	pages := []int{1, min(2, last), (last + 1) / 2, last}
	if all {
		pages = pages[:0]
		for p := 1; p <= last; p++ {
			pages = append(pages, p)
		}
	}
	for _, page := range pages {
		q.page = page
		got := c.list(t, q)
		require.Equal(t, len(want), got.Pagination.TotalItems, "total of %s", q.path())
		from := min((page-1)*q.size, len(want))
		expected := want[from:min(from+q.size, len(want))]
		actual := make([]string, len(got.Data))
		for i := range got.Data {
			row := &got.Data[i]
			actual[i] = row.ID
			checkRow(t, byID[row.ID], row, order)
		}
		require.Equal(t, expected, actual, "order of %s", q.path())
	}
}

// checkRow checks that a row carries the name, the products, the operator's
// refusal of a device and the advertised services of its host.
func checkRow(t *testing.T, h *Host, row *listedHost, order []string) {
	t.Helper()
	require.NotNil(t, h, "unknown host %s", row.ID)
	name := displayName(h, order)
	if name == "" {
		name = h.IP
	}
	require.Equal(t, name, row.DisplayName, "name of host %d", h.Index)
	checkHardware(t, h, &row.Identity.Hardware)
	checkOS(t, h, &row.Identity.OS)
	checkSoftware(t, h, row.Identity.Software)
	require.Equal(t, h.Services, row.MDNSServices, "mDNS services of host %d", h.Index)
}

func checkHardware(t *testing.T, h *Host, a *identity.Answer) {
	t.Helper()
	require.Equal(t, identity.Scope{Type: identity.ScopeHost}, a.Scope)
	hint := suggestedHardware(h)
	switch h.Review.Answer {
	case "none", "unknown":
		require.Equal(t, identity.AnswerUnknown, a.State)
		require.Equal(t, identity.SuggestionsHidden, a.SuggestionState)
		require.Nil(t, a.ProductID)
	case "confirmed":
		require.Equal(t, identity.AnswerAccepted, a.State)
		require.Equal(t, modelID(h), value(a.ProductID))
	default:
		require.Nil(t, a.ProductID)
		require.Nil(t, a.Source)
		switch {
		case hint != "":
			require.NotNil(t, a.Shown)
			require.Equal(t, hint, value(a.Shown.Target.ProductID))
		case h.Vendor != "" || h.DeviceType != "":
			require.Nil(t, a.Label)
			require.NotEmpty(t, value(a.Description))
			if h.Vendor != "" {
				require.Contains(t, value(a.Description), h.Vendor)
			}
		}
		require.Equal(t, identity.SupportNotAssessed, a.Support)
		require.Equal(t, identity.AnswerUnidentified, a.State)
	}
	if h.Review.Answer != "" {
		require.Equal(t, identity.SourceOperator, value(a.Source))
		require.Len(t, a.DecisionIDs, 1)
	}
	if hint == "" {
		require.Empty(t, a.Suggestions)
		return
	}
	require.Equal(t, identity.SuggestionsAvailable, a.SuggestionState)
	require.Len(t, a.Suggestions, 1)
	require.Equal(t, hint, value(a.Suggestions[0].ProductID))
	require.Equal(t, "certificate", a.Suggestions[0].Evidence.Source)
}

func value[T ~string](p *T) T {
	if p == nil {
		return ""
	}
	return *p
}

func checkOS(t *testing.T, h *Host, a *identity.OSAnswer) {
	t.Helper()
	require.Equal(t, identity.Scope{Type: identity.ScopeHost}, a.Scope)
	if h.Review.Answer == "confirmed" && h.Review.Model == "Dione" {
		require.Equal(t, identity.AnswerAccepted, a.State)
		require.Equal(t, identity.SourceCatalog, value(a.Source))
		require.Equal(t, "devialet-os", value(a.ProductID))
		require.Equal(t, "Devialet OS", value(a.Label))
		require.Nil(t, a.Family)
		require.Nil(t, a.Version)
		return
	}
	name, family := h.OSName, h.OSFamily
	if osApplicability(h) == "embedded" {
		name, family = "", ""
	}
	if osProduct(name) == "" {
		name = ""
	}
	require.Equal(t, osProduct(name), value(a.ProductID), "host %d", h.Index)
	require.Equal(t, name, value(a.Label), "host %d", h.Index)
	require.Equal(t, family, value(a.Family), "host %d", h.Index)
	if family == "" {
		require.Equal(t, identity.AnswerUnidentified, a.State)
		return
	}
	require.Equal(t, identity.AnswerAccepted, a.State)
	require.Equal(t, identity.SourceObserved, value(a.Source))
}

func checkSoftware(t *testing.T, h *Host, answers []identity.SoftwareAnswer) {
	t.Helper()
	ports := make(map[int]Port)
	for _, p := range h.Ports {
		if p.State == "open" && p.ProductID != "" {
			ports[p.Number] = p
		}
	}
	require.Len(t, answers, len(ports), "software of host %d", h.Index)
	for i := range answers {
		a := &answers[i]
		p, ok := ports[a.Scope.Port]
		require.True(t, ok, "unexpected or repeated endpoint on host %d: %+v", h.Index, a.Scope)
		delete(ports, p.Number)
		require.Equal(t, identity.Scope{Type: identity.ScopeEndpoint, Endpoint: identity.Endpoint{
			Address: h.IP, Transport: "tcp", Port: p.Number,
		}}, a.Scope)
		require.Empty(t, a.Suggestions)
		if p.Number == h.Review.RejectPort {
			require.Equal(t, identity.AnswerUnidentified, a.State)
			require.Nil(t, a.ProductID)
			require.Len(t, a.Rejected, 1)
			require.Equal(t, p.ProductID, value(a.Rejected[0].ProductID))
			continue
		}
		require.Empty(t, a.Rejected)
		require.Equal(t, identity.AnswerAccepted, a.State)
		require.Equal(t, identity.SourceObserved, value(a.Source))
		require.Equal(t, p.ProductID, value(a.ProductID))
		require.Equal(t, p.Version, value(a.Version))
	}
}

// correctnessQueries are the list requests whose order and pages are checked.
func correctnessQueries() []query {
	return []query{
		{}, {status: "up"}, {search: selectiveToken}, {network: selectiveNetwork}, {search: "example"},
		{byName: true}, {byName: true, descending: true}, {byName: true, search: selectiveToken},
		{byName: true, descending: true, network: selectiveNetwork},
		{missingName: true}, {missingName: true, byName: true}, {missingName: true, byName: true, descending: true},
		{missingName: true, network: selectiveNetwork},
		{byName: true, status: "up"}, {byName: true, search: "example"},
		{byName: true, network: selectiveNetwork}, {byName: true, missingName: true, network: selectiveNetwork},
	}
}

// verify checks order, pagination, counts and coverage, then that a changed
// rank order changes the order as expected.
func (c *client) verify(t *testing.T, hosts []*Host, everyPage bool) {
	t.Helper()
	for _, q := range correctnessQueries() {
		c.checkList(t, hosts, q, defaultRankOrder, everyPage)
	}
	for _, q := range []query{
		{}, {missingName: true}, {status: "up"}, {search: selectiveToken}, {network: selectiveNetwork},
		{missingName: true, network: selectiveNetwork},
	} {
		require.Equal(t, coverageOf(filtered(hosts, q.keep())), c.coverage(t, q), "coverage of %+v", q)
	}
	byNames := query{byName: true}
	assert.NotEqual(t, byNames.expectedIDs(hosts, defaultRankOrder), byNames.expectedIDs(hosts, swappedRankOrder),
		"the inventory must order differently under the other rank order")
	c.setRankOrder(t, swappedRankOrder)
	c.checkList(t, hosts, byNames, swappedRankOrder, everyPage)
	c.checkList(t, hosts, query{byName: true, descending: true}, swappedRankOrder, false)
	c.setRankOrder(t, defaultRankOrder)
}
