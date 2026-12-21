package enrichment_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment"
)

// serveMDNS runs a loopback responder. Returning false simulates a silent service.
func serveMDNS(t *testing.T, reply func(dns.Question, *dns.Msg) bool) int {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	ready := make(chan struct{})
	server := &dns.Server{
		PacketConn:        pc,
		NotifyStartedFunc: func() { close(ready) },
		Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
			if req.Question[0].Name != reverseLoopback {
				if opt := req.IsEdns0(); assert.NotNil(t, opt) {
					assert.Equal(t, uint16(4096), opt.UDPSize())
					assert.False(t, opt.Do())
				}
			}
			resp := new(dns.Msg).SetReply(req)
			if reply(req.Question[0], resp) {
				assert.NoError(t, w.WriteMsg(resp))
			}
		}),
	}
	go func() { assert.NoError(t, server.ActivateAndServe()) }()
	<-ready
	t.Cleanup(func() { assert.NoError(t, server.Shutdown()) })
	return pc.LocalAddr().(*net.UDPAddr).Port
}

func ptrRecord(name, value string) *dns.PTR {
	return &dns.PTR{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypePTR, Class: dns.ClassINET}, Ptr: value}
}

func txtRecord(name string, fields ...string) *dns.TXT {
	return &dns.TXT{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeTXT, Class: dns.ClassINET}, Txt: fields}
}

const reverseLoopback = "1.0.0.127.in-addr.arpa."

func startFakeMDNSServer(t *testing.T, responseName string) int {
	t.Helper()
	return serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
		if q.Name == reverseLoopback {
			resp.Answer = []dns.RR{ptrRecord(q.Name, responseName+".")}
		}
		return true
	})
}

func TestMDNSEnricher_ServiceRecords(t *testing.T) {
	const (
		deviceInfo = "screen._device-info._tcp.local."
		airPlay    = "_airplay._tcp.local."
		raop       = "_raop._tcp.local."
		speaker    = "HomePod." + raop
		tv         = "LivingRoom." + airPlay
	)
	for _, tc := range []struct {
		name                   string
		direct                 []string
		airplay                []string
		raop                   []string
		wantModel, wantVersion string
	}{
		{
			name:    "device-info wins over both services",
			direct:  []string{"flag", "model=", "MoDeL= MacBookPro18,3 ", "OSXVERS=23"},
			airplay: []string{"model=AppleTV11,1"}, raop: []string{"am=AudioAccessory5,1"},
			wantModel: "MacBookPro18,3", wantVersion: "23",
		},
		{
			name:   "AirPlay PTR with additional TXT",
			direct: []string{"osxvers=24"}, airplay: []string{"model=AppleTV11,1"},
			wantModel: "AppleTV11,1", wantVersion: "24",
		},
		{
			name: "RAOP PTR requires a TXT follow-up",
			raop: []string{"am=AudioAccessory5,1"}, wantModel: "AudioAccessory5,1",
		},
		{
			name: "RAOP prefers am over model",
			raop: []string{"model=Other", "AM=AudioAccessory5,1"}, wantModel: "AudioAccessory5,1",
		},
		{
			name:   "RAOP falls back to model and other services ignore am",
			direct: []string{"am=Other"}, airplay: []string{"am=Other"},
			raop: []string{"am= ", "model=AppleTV5,3"}, wantModel: "AppleTV5,3",
		},
		{
			name:   "empty and unrelated TXT ignored",
			direct: []string{"model= ", "model", "osxvers=", "other=model=Foo"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
				switch q.Name {
				case reverseLoopback:
					resp.Answer = []dns.RR{ptrRecord(q.Name, "screen.LOCAL.")}
					resp.Extra = []dns.RR{txtRecord("other._http._tcp.local.", "model=ignore")}
				case deviceInfo:
					assert.Equal(t, dns.TypeTXT, q.Qtype)
					resp.Answer = []dns.RR{txtRecord(strings.ToUpper(deviceInfo), tc.direct...)}
				case airPlay:
					assert.Equal(t, dns.TypePTR, q.Qtype)
					if tc.airplay != nil {
						resp.Answer = []dns.RR{ptrRecord(q.Name, tv)}
						resp.Extra = []dns.RR{txtRecord(tv, tc.airplay...)}
					}
				case raop:
					if tc.raop != nil {
						resp.Answer = []dns.RR{ptrRecord(q.Name, speaker)}
					}
				case speaker:
					assert.Equal(t, dns.TypeTXT, q.Qtype)
					resp.Answer = []dns.RR{txtRecord(speaker, tc.raop...)}
				default:
					t.Errorf("unexpected question %v", q)
				}
				return true
			})
			e := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port))
			info, err := e.Enrich(context.Background(), "127.0.0.1")
			require.NoError(t, err)
			assert.Equal(t, db.MDNSInfo{Name: "screen.LOCAL", Model: tc.wantModel, OSXVersion: tc.wantVersion}, info)
		})
	}
}

func TestMDNSEnricher_ModelWithoutNameTriggersRefresh(t *testing.T) {
	port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
		assert.Equal(t, reverseLoopback, q.Name)
		resp.Extra = []dns.RR{
			txtRecord("Home._raop._tcp.local.", "model=AudioAccessory5,1"),
			txtRecord("Home._device-info._tcp.local.", "model=Mac14,2", "osxvers=23"),
		}
		return true
	})
	e := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port))
	host := &db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.1")}}
	writer := &fakeMDNSWriter{}
	assert.Equal(t, []uuid.UUID{host.ID}, e.EnrichHosts(context.Background(), []*db.Host{host}, writer))
	assert.Equal(t, db.MDNSInfo{Model: "Mac14,2", OSXVersion: "23"}, writer.written[host.ID])
}

func TestMDNSEnricher_SilentServicesKeepName(t *testing.T) {
	port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
		if q.Name != reverseLoopback {
			return false
		}
		resp.Answer = []dns.RR{ptrRecord(q.Name, "printer.local.")}
		return true
	})
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSPort(port), enrichment.WithMDNSServiceTimeout(50*time.Millisecond),
	)
	start := time.Now()
	info, err := e.Enrich(context.Background(), "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, db.MDNSInfo{Name: "printer.local"}, info)
	assert.Less(t, time.Since(start), 500*time.Millisecond)
}

func TestMDNSEnricher_Enrich_Success(t *testing.T) {
	port := startFakeMDNSServer(t, "mydevice.local")

	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(2*time.Second),
		enrichment.WithMDNSPort(port),
	)

	info, err := e.Enrich(context.Background(), "127.0.0.1")
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(info.Name, ".local"),
		"expected .local suffix, got %q", info.Name)
}

func TestMDNSEnricher_Enrich_NoResponse(t *testing.T) {
	// Use port 1 — unreachable, should time out immediately and return ("", nil).
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(100*time.Millisecond),
		enrichment.WithMDNSPort(1),
	)

	info, err := e.Enrich(context.Background(), "127.0.0.1")
	assert.NoError(t, err, "timeout must not be returned as an error")
	assert.Empty(t, info)
}

func TestMDNSEnricher_Enrich_ContextDeadlineRespected(t *testing.T) {
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(5*time.Second),
		enrichment.WithMDNSPort(1),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	info, err := e.Enrich(ctx, "127.0.0.1")
	elapsed := time.Since(start)

	assert.NoError(t, err)
	assert.Empty(t, info)
	// Should have returned in under 1s, not waited the full 5s enricher timeout.
	assert.Less(t, elapsed, time.Second, "should respect context deadline")
}

type fakeMDNSWriter struct {
	mu      sync.Mutex
	written map[uuid.UUID]db.MDNSInfo
	err     error
}

func (w *fakeMDNSWriter) UpdateMDNSInfo(_ context.Context, hostID uuid.UUID, info db.MDNSInfo) error {
	if w.err != nil {
		return w.err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.written == nil {
		w.written = make(map[uuid.UUID]db.MDNSInfo)
	}
	w.written[hostID] = info
	return nil
}

func TestMDNSEnricher_EnrichHosts_PersistsResolvedName(t *testing.T) {
	port := startFakeMDNSServer(t, "printer.local")
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(2*time.Second),
		enrichment.WithMDNSPort(port),
	)

	hostID := uuid.New()
	hosts := []*db.Host{
		nil,
		{ID: uuid.New()}, // empty IP — skipped
		{ID: hostID, IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.1")}},
	}
	writer := &fakeMDNSWriter{}

	updated := e.EnrichHosts(context.Background(), hosts, writer)
	assert.Equal(t, []uuid.UUID{hostID}, updated)
	assert.Equal(t, "printer.local", writer.written[hostID].Name)
}

func TestMDNSEnricher_EnrichHosts_NoResponseDoesNotWrite(t *testing.T) {
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(100*time.Millisecond),
		enrichment.WithMDNSPort(1),
	)
	writer := &fakeMDNSWriter{}
	hosts := []*db.Host{{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.1")}}}

	updated := e.EnrichHosts(context.Background(), hosts, writer)
	assert.Empty(t, updated)
	assert.Empty(t, writer.written)
}

func TestMDNSEnricher_EnrichHosts_WriterErrorSkipped(t *testing.T) {
	port := startFakeMDNSServer(t, "laptop.local")
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(2*time.Second),
		enrichment.WithMDNSPort(port),
	)
	writer := &fakeMDNSWriter{err: errors.New("db down")}
	hosts := []*db.Host{{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.1")}}}

	updated := e.EnrichHosts(context.Background(), hosts, writer)
	assert.Empty(t, updated)
}

func TestMDNSEnricher_EnrichHosts_EmptyOrNilWriter(t *testing.T) {
	e := enrichment.NewMDNSEnricher()
	assert.Nil(t, e.EnrichHosts(context.Background(), nil, &fakeMDNSWriter{}))
	assert.Nil(t, e.EnrichHosts(context.Background(), []*db.Host{{ID: uuid.New()}}, nil))
}

func TestMDNSEnricher_Enrich_IgnoresNonLocalPTR(t *testing.T) {
	port := startFakeMDNSServer(t, "router.example.com")
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(2*time.Second),
		enrichment.WithMDNSPort(port),
	)

	info, err := e.Enrich(context.Background(), "127.0.0.1")
	require.NoError(t, err)
	assert.Empty(t, info, "non-.local PTR responses must be ignored")
}

func TestMDNSEnricher_EnrichHosts_CanceledContextStopsPromptly(t *testing.T) {
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(5*time.Second),
		enrichment.WithMDNSPort(1),
	)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	hosts := []*db.Host{
		{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.1")}},
		{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.2")}},
	}
	writer := &fakeMDNSWriter{}

	updated := e.EnrichHosts(ctx, hosts, writer)
	assert.Empty(t, updated)
	assert.Empty(t, writer.written)
}
