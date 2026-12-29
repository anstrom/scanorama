//go:build inventorybench

package inventory

// The opt-in benchmark, for one inventory size per process so that peak memory
// belongs to that size. README.md has the commands.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
)

type settings struct {
	size, samples, warmup int
	clients               []int
	out, run              string
	only                  *regexp.Regexp
}

// setting reads the variable INVENTORY_BENCH_name.
func setting(name, fallback string) string {
	return cmp.Or(os.Getenv("INVENTORY_BENCH_"+name), fallback)
}

func settingInt(t *testing.T, name string, fallback int) int {
	t.Helper()
	n, err := strconv.Atoi(setting(name, strconv.Itoa(fallback)))
	require.NoError(t, err, name)
	return n
}

func readSettings(t *testing.T) settings {
	t.Helper()
	s := settings{
		size: settingInt(t, "SIZE", 1000), samples: settingInt(t, "SAMPLES", 40), warmup: settingInt(t, "WARMUP", 5),
		out: setting("OUT", os.TempDir()), run: setting("RUN", "1"), only: regexp.MustCompile(setting("SCENARIOS", "")),
	}
	for _, c := range strings.Split(setting("CLIENTS", "1,8"), ",") {
		n, err := strconv.Atoi(c)
		require.NoError(t, err, "CLIENTS")
		s.clients = append(s.clients, n)
	}
	return s
}

// benchServer connects to the PostgreSQL the benchmark is told to use and to
// no other, as it creates a database there. It migrates nothing but that new
// database. Errors leave out the URL, which holds a password.
func benchServer(t *testing.T, ctx context.Context) (*db.DB, db.Config) {
	t.Helper()
	const variable = "INVENTORY_BENCH_DATABASE_URL"
	u, err := url.Parse(os.Getenv(variable))
	require.True(t, err == nil && u.Scheme == "postgres" && u.User != nil && u.Hostname() != "" &&
		u.Port() != "" && len(u.Path) > 1,
		"set %s to postgres://user:password@host:port/database: see README.md", variable)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err, variable)
	password, _ := u.User.Password()
	server := db.Config{
		Host: u.Hostname(), Port: port, Database: strings.TrimPrefix(u.Path, "/"), Username: u.User.Username(),
		Password: password, SSLMode: cmp.Or(u.Query().Get("sslmode"), "disable"),
	}
	admin, err := db.Connect(ctx, &server)
	require.NoError(t, err, "connect to the database of %s", variable)
	t.Cleanup(func() { _ = admin.Close() })
	return admin, server
}

type scenario struct {
	name     string
	detailID string
	query    query
	total    int // hosts the request has to report
}

const dashboard = "dashboard"

func (s scenario) path() string {
	if s.detailID != "" {
		return "/hosts/" + s.detailID
	}
	if s.name == dashboard {
		return "/stats/summary"
	}
	return s.query.path()
}

// scenarios are the measured requests. Later pages are from the middle of the
// list they page through.
func scenarios(hosts []*Host) []scenario {
	const openPorts, scanCount, broadSearch = "open_ports", "scan_count", "example"
	list := []scenario{
		{name: "default/first", query: query{}},
		{name: "default/middle", query: query{page: -1}},
		{name: "name/first", query: query{byName: true}},
		{name: "name/middle", query: query{byName: true, page: -1}},
		{name: "missing+default/first", query: query{missingName: true}},
		{name: "missing+default/middle", query: query{missingName: true, page: -1}},
		{name: "missing+name/first", query: query{missingName: true, byName: true}},
		{name: "coverage", query: query{coverage: true}},
		{name: "coverage+missing", query: query{coverage: true, missingName: true}},
		{name: "broad-status/default", query: query{status: "up"}},
		{name: "broad-status/name", query: query{status: "up", byName: true}},
		{name: "broad-search/default", query: query{search: broadSearch}},
		{name: "broad-search/default/middle", query: query{search: broadSearch, page: -1}},
		{name: "broad-search/name", query: query{search: broadSearch, byName: true}},
		{name: "open-ports/first", query: query{sortBy: openPorts}},
		{name: "open-ports/middle", query: query{sortBy: openPorts, page: -1}},
		{name: "broad-search/open-ports/first", query: query{sortBy: openPorts, search: broadSearch}},
		{name: "broad-search/open-ports/middle", query: query{sortBy: openPorts, search: broadSearch, page: -1}},
		{name: "scan-count/first", query: query{sortBy: scanCount}},
		{name: "scan-count/middle", query: query{sortBy: scanCount, page: -1}},
		{name: "broad-search/scan-count/first", query: query{sortBy: scanCount, search: broadSearch}},
		{name: "broad-search/scan-count/middle", query: query{sortBy: scanCount, search: broadSearch, page: -1}},
		{name: "selective-search/default", query: query{search: selectiveToken}},
		{name: "selective-search/name", query: query{search: selectiveToken, byName: true}},
		{name: "selective-search/coverage", query: query{search: selectiveToken, coverage: true}},
		{name: "selective-network/default", query: query{network: selectiveNetwork}},
		{name: "selective-network/name", query: query{network: selectiveNetwork, byName: true}},
		{name: "selective-network/missing+name",
			query: query{network: selectiveNetwork, missingName: true, byName: true}},
		{name: "selective-network/coverage+missing",
			query: query{network: selectiveNetwork, missingName: true, coverage: true}},
	}
	for i := range list {
		s := &list[i]
		s.total = len(filtered(hosts, s.query.keep()))
		if s.query.page < 0 {
			s.query.page = max(2, (s.total+pageSize-1)/pageSize/2)
		}
	}
	// Host 2 has two recognized services, a rescan and mDNS advertisements.
	if len(hosts) > 2 {
		list = append(list, scenario{name: "detail", detailID: hosts[2].ID, total: 1})
	}
	return append(list, scenario{name: dashboard, total: len(hosts)})
}

// measurement is one scenario with a number of concurrent clients.
type measurement struct {
	Run      string  `json:"run"`
	Size     int     `json:"size"`
	Scenario string  `json:"scenario"`
	Matching int     `json:"matching_hosts"`
	Clients  int     `json:"clients"`
	Samples  int     `json:"samples"`
	P50ms    float64 `json:"p50_ms"`
	P95ms    float64 `json:"p95_ms"`
	PerSec   float64 `json:"requests_per_second"`
	AllocMB  float64 `json:"alloc_mb_per_request"`
	Allocs   uint64  `json:"allocations_per_request"`
	// PeakRSSMiB is the highest resident size of this whole process, server,
	// clients and benchmark, while measuring; BaseRSSMiB what it held before.
	BaseRSSMiB float64 `json:"base_rss_mib"`
	PeakRSSMiB float64 `json:"peak_rss_mib"`
	Statements int     `json:"statements_per_request"`
}

func percentile(sorted []time.Duration, p int) float64 {
	i := (len(sorted)*p+99)/100 - 1
	return float64(sorted[max(i, 0)].Microseconds()) / 1000
}

func readProc(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// statusMiB reads a size in kB from /proc/self/status, in MiB.
func statusMiB(field string) float64 {
	for _, line := range strings.Split(readProc("/proc/self/status"), "\n") {
		if rest, ok := strings.CutPrefix(line, field+":"); ok {
			kb, _ := strconv.Atoi(strings.Fields(rest)[0])
			return float64(kb) / 1024
		}
	}
	return 0
}

func (c *client) measure(t *testing.T, s scenario, clients int, cfg settings) measurement {
	t.Helper()
	path := s.path()
	// Every response has to be as long as one made alone: a failed product
	// summary, for one, still answers 200.
	length := c.do(http.MethodGet, path, "").Body.Len()
	request := func() time.Duration {
		start := time.Now()
		w := c.do(http.MethodGet, path, "")
		took := time.Since(start)
		if w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		} else if w.Body.Len() != length {
			t.Errorf("%s: %d bytes, %d when made alone", path, w.Body.Len(), length)
		}
		return took
	}
	for range cfg.warmup {
		request()
	}
	// Each client takes several turns, so that the clients overlap.
	each := max((cfg.samples+clients-1)/clients, 6)
	latencies := make([]time.Duration, each*clients)

	runtime.GC()
	debug.FreeOSMemory()
	require.NoError(t, os.WriteFile("/proc/self/clear_refs", []byte("5"), 0o600), "reset the peak resident size")
	m := measurement{Run: cfg.run, Size: cfg.size, Scenario: s.name, Matching: s.total, Clients: clients,
		Samples: len(latencies), BaseRSSMiB: statusMiB("VmRSS")}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	var wg sync.WaitGroup
	for worker := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				latencies[worker*each+i] = request()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)

	n := uint64(len(latencies))
	m.PeakRSSMiB = statusMiB("VmHWM")
	m.AllocMB = float64((after.TotalAlloc-before.TotalAlloc)/n) / 1e6
	m.Allocs = (after.Mallocs - before.Mallocs) / n
	m.PerSec = float64(n) / elapsed.Seconds()
	slices.Sort(latencies)
	m.P50ms, m.P95ms = percentile(latencies, 50), percentile(latencies, 95)
	return m
}

var spaces = regexp.MustCompile(`\s+`)

func compact(sql string, limit int) string {
	sql = strings.TrimSpace(spaces.ReplaceAllString(sql, " "))
	if len(sql) > limit {
		return sql[:limit] + "..."
	}
	return sql
}

// statementProfile is one statement of a request, over several requests.
type statementProfile struct {
	Scenario string  `json:"scenario"`
	Position int     `json:"position"`
	Ms       float64 `json:"median_ms"`
	Rows     int     `json:"rows"`
	SQL      string  `json:"sql"`
}

// profile records the statements of a request and how long each takes.
func profile(t *testing.T, c *client, recorder *proxy, s scenario) ([]statementProfile, []statement) {
	t.Helper()
	const rounds = 5
	serve := func() {
		require.Equal(t, http.StatusOK, c.do(http.MethodGet, s.path(), "").Code, s.path())
	}
	serve()
	runs := make([][]statement, rounds)
	for i := range runs {
		runs[i] = recorder.record(serve)
		require.Len(t, runs[i], len(runs[0]), "statement count of %s", s.name)
	}
	out := make([]statementProfile, len(runs[0]))
	for i := range out {
		took := make([]time.Duration, rounds)
		for j := range runs {
			took[j] = runs[j][i].Took
		}
		slices.Sort(took)
		out[i] = statementProfile{Scenario: s.name, Position: i + 1, Ms: percentile(took, 50),
			Rows: runs[0][i].Rows, SQL: compact(runs[0][i].SQL, 200)}
	}
	return out, runs[rounds-1]
}

// explain writes the plan of every statement of a request that takes at least
// a millisecond, with the parameters the server sent.
func explain(t *testing.T, ctx context.Context, database *db.DB, out *os.File, s scenario, taken []statement) {
	t.Helper()
	for i, st := range taken {
		query := strings.ToUpper(compact(st.SQL, 8))
		if st.Took < time.Millisecond || (!strings.HasPrefix(query, "SELECT") && !strings.HasPrefix(query, "WITH ")) {
			continue
		}
		rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+st.SQL, st.Args...)
		require.NoError(t, err, compact(st.SQL, 200))
		fmt.Fprintf(out, "\n### %s, statement %d, %.1f ms, %d rows\n%s\n", s.name, i+1,
			float64(st.Took.Microseconds())/1000, st.Rows, compact(st.SQL, 1500))
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			// Lists of thousands of IDs would hide the plan.
			fmt.Fprintln(out, elide(line))
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
}

var longArray = regexp.MustCompile(`'\{[^}]{80,}\}'`)

func elide(line string) string { return longArray.ReplaceAllString(line, "'{...}'") }

func environment(t *testing.T, ctx context.Context, database *db.DB) map[string]any {
	t.Helper()
	cpu := ""
	for _, line := range strings.Split(readProc("/proc/cpuinfo"), "\n") {
		if rest, ok := strings.CutPrefix(line, "model name"); ok {
			cpu = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), ":"))
			break
		}
	}
	memory, _, _ := strings.Cut(readProc("/proc/meminfo"), "\n")
	revision, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	var version string
	require.NoError(t, database.QueryRowContext(ctx, "SELECT version()").Scan(&version))
	rows, err := database.QueryContext(ctx, `SELECT name, current_setting(name) FROM pg_settings WHERE name IN
		('shared_buffers','work_mem','effective_cache_size','max_connections','max_parallel_workers_per_gather',
		 'jit','random_page_cost','synchronous_commit','data_checksums') ORDER BY name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	postgres := map[string]string{}
	for rows.Next() {
		var name, value string
		require.NoError(t, rows.Scan(&name, &value))
		postgres[name] = value
	}
	require.NoError(t, rows.Err())
	// JIT compilation changes the cost of large queries, and not every build has it.
	var jit bool
	require.NoError(t, database.QueryRowContext(ctx, "SELECT pg_jit_available()").Scan(&jit))
	return map[string]any{
		"revision": strings.TrimSpace(string(revision)), "go": runtime.Version(),
		"gomaxprocs": runtime.GOMAXPROCS(0), "gogc": cmp.Or(os.Getenv("GOGC"), "100"),
		"cpu": cpu, "memory": spaces.ReplaceAllString(memory, " "),
		"postgres": version, "postgres_settings": postgres, "jit_available": jit,
		"pool_max_open": config.DefaultMaxOpenConns, "pool_max_idle": config.DefaultMaxIdleConns,
		"page_size": pageSize,
	}
}

func TestInventoryBenchmark(t *testing.T) {
	cfg := readSettings(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Hour)
	defer cancel()
	admin, server := benchServer(t, ctx)
	hosts := generate(cfg.size)
	logical, workload := digest(hosts), workloadDigest(hosts)
	dbConfig := createDatabase(t, ctx, admin, server,
		fmt.Sprintf("inventory_bench_%d_%d", cfg.size, time.Now().UnixNano()))
	database := connect(t, ctx, dbConfig)
	start := time.Now()
	store(t, ctx, database, hosts)
	t.Logf("stored %d hosts in %s", cfg.size, time.Since(start).Round(time.Second))
	app := newClient(t, database)
	// Every page is read up to 10,000 hosts, a sample of pages beyond.
	start = time.Now()
	app.verify(t, hosts, cfg.size <= 10_000)
	t.Logf("order, pages and counts verified in %s", time.Since(start).Round(time.Second))

	name := func(kind, ext string) string {
		return filepath.Join(cfg.out, fmt.Sprintf("%s-%d-run%s.%s", kind, cfg.size, cfg.run, ext))
	}
	create := func(kind, ext string) *os.File {
		f, err := os.Create(name(kind, ext))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, f.Close()) })
		return f
	}
	results, statements, plans := create("results", "jsonl"), create("statements", "jsonl"), create("plans", "txt")
	write := func(f *os.File, v any) { require.NoError(t, json.NewEncoder(f).Encode(v)) }
	var size string
	require.NoError(t, database.QueryRowContext(ctx,
		"SELECT pg_size_pretty(pg_database_size(current_database()))").Scan(&size))
	env := environment(t, ctx, database)
	env["size"], env["seed"], env["database_size"] = cfg.size, seed, size
	env["digest"], env["workload_digest"] = logical, workload
	env["samples"], env["warmup"], env["clients"], env["run"] = cfg.samples, cfg.warmup, cfg.clients, cfg.run
	env["logical_inventory"], env["stored_rows"] = composition(hosts), tableRows(t, ctx, database)
	write(create("environment", "json"), env)

	list := scenarios(hosts)
	// hosts is not used below, so the measured process holds no copy of it.
	proxied, recorder := through(t, dbConfig)
	counting := newClient(t, connect(t, ctx, proxied))

	for _, s := range list {
		if !cfg.only.MatchString(s.name) {
			continue
		}
		checkTotal(t, app, s)
		spent, taken := profile(t, counting, recorder, s)
		for _, p := range spent {
			write(statements, p)
		}
		explain(t, ctx, database, plans, s, taken)
		for _, clients := range cfg.clients {
			m := app.measure(t, s, clients, cfg)
			m.Statements = len(spent)
			write(results, m)
			t.Logf("%-36s hosts=%-7d c=%d p50=%8.1fms p95=%8.1fms %7.1f/s %8.2fMB %8d allocs rss=%4.0f→%4.0fMiB q=%d",
				s.name, s.total, clients, m.P50ms, m.P95ms, m.PerSec, m.AllocMB, m.Allocs, m.BaseRSSMiB, m.PeakRSSMiB,
				m.Statements)
		}
	}
}

// composition counts what the logical inventory holds.
func composition(hosts []*Host) map[string]int {
	c := map[string]int{}
	add := func(key string, yes bool) {
		if yes {
			c[key]++
		}
	}
	names := map[string]int{}
	for _, h := range hosts {
		name := strings.ToLower(displayName(h, defaultRankOrder))
		names[name]++
		add("without_name", name == "")
		add("port_scanned", len(h.Ports) > 0)
		add("with_recognized_product", slices.ContainsFunc(h.Ports, func(p Port) bool { return p.ProductID != "" }))
		add("with_certificate", len(h.Certs) > 0)
		add("with_mdns_services", len(h.Services) > 0)
		add("device_confirmed", h.Review.Answer == "confirmed")
		add("device_declined", h.Review.Answer == "none" || h.Review.Answer == "unknown")
		add("product_rejected", h.Review.RejectPort != 0)
	}
	for name, n := range names {
		if name != "" && n > 1 {
			c["sharing_a_name"] += n
		}
	}
	return c
}

// checkTotal makes sure a measured request answers for the hosts it should.
func checkTotal(t *testing.T, c *client, s scenario) {
	t.Helper()
	if s.detailID != "" || s.name == dashboard {
		w := c.do(http.MethodGet, s.path(), "")
		require.Equal(t, http.StatusOK, w.Code, s.path())
		var result struct {
			ID       string         `json:"id"`
			ByStatus map[string]int `json:"hosts_by_status"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		if s.detailID != "" {
			require.Equal(t, s.detailID, result.ID)
		} else {
			require.Equal(t, s.total, result.ByStatus["up"]+result.ByStatus["down"])
		}
		return
	}
	if s.query.coverage {
		require.Equal(t, s.total, c.coverage(t, s.query).Total, s.name)
		return
	}
	got := c.list(t, s.query)
	require.Equal(t, s.total, got.Pagination.TotalItems, s.name)
	offset := (max(s.query.page, 1) - 1) * pageSize
	require.Len(t, got.Data, min(pageSize, max(s.total-offset, 0)), s.name)
}
