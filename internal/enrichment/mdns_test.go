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
		wantConflict           []string
	}{
		{
			name:    "services agree",
			direct:  []string{"flag", "model=", "MoDeL= MacBookPro18,3 ", "OSXVERS=23"},
			airplay: []string{"model=macbookpro18,3"}, raop: []string{"am=MacBookPro18,3"},
			wantModel: "MacBookPro18,3", wantVersion: "23",
		},
		{
			name:   "reviewed service names and device codes both count",
			direct: []string{"model=WiiM Pro Plus Receiver"}, airplay: []string{"model=AppleTV6,2"},
			wantConflict: []string{"WiiM Pro Plus Receiver", "AppleTV6,2"},
		},
		{
			name:    "different hardware gives no model",
			airplay: []string{"model=MacBookPro18,3"}, raop: []string{"am=AppleTV6,2"},
			wantConflict: []string{"MacBookPro18,3", "AppleTV6,2"},
		},
		{
			name:   "different hardware in device-info gives no model",
			direct: []string{"model=MacBookPro18,3", "osxvers=23"}, airplay: []string{"model=AppleTV11,1"},
			wantConflict: []string{"MacBookPro18,3", "AppleTV11,1"},
		},
		{
			name:      "host device-info has no service port",
			direct:    []string{"model=Mac14,2", "osxvers=24"},
			wantModel: "Mac14,2", wantVersion: "24",
		},
		{
			name:   "AirPlay PTR with additional TXT",
			direct: []string{"osxvers=24"}, airplay: []string{"model=AppleTV11,1"},
			wantModel: "AppleTV11,1",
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
				case "LivingRoom._device-info._tcp.local.":
					assert.Equal(t, dns.TypeTXT, q.Qtype)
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
				case tv:
					assert.Equal(t, dns.TypeSRV, q.Qtype)
				case speaker:
					if q.Qtype == dns.TypeSRV {
						return true
					}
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
			assert.Equal(t, db.MDNSInfo{
				Name: "screen.LOCAL", Model: tc.wantModel, OSXVersion: tc.wantVersion, Conflict: tc.wantConflict,
			}, info)
		})
	}
}

func srvRecord(name, target string) *dns.SRV {
	return &dns.SRV{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeSRV, Class: dns.ClassINET},
		Target: target, Port: 7000}
}

func TestMDNSEnricher_ReverseTXTRequiresOwner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer bool
		extra  []dns.RR
		want   db.MDNSInfo
	}{
		{"no reverse name", false, []dns.RR{
			txtRecord("Home._device-info._tcp.local.", "model=Mac14,2"),
		}, db.MDNSInfo{}},
		{"host label", true, []dns.RR{
			txtRecord("Other._device-info._tcp.local.", "model=Mac14,2", "osxvers=23"),
			txtRecord("HOME._device-info._tcp.local.", "model=Mac14,3"),
		}, db.MDNSInfo{Name: "home.local", Model: "Mac14,3"}},
		{"verified instance", true, []dns.RR{
			txtRecord("Other._airplay._tcp.local.", "model=Mac14,2"),
			txtRecord("Kitchen._airplay._tcp.local.", "model=AppleTV5,3"),
			srvRecord("Kitchen._airplay._tcp.local.", "home.LOCAL."),
		}, db.MDNSInfo{Name: "home.local", Model: "AppleTV5,3", ServicePort: 7000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
				if q.Name == reverseLoopback {
					if tc.answer {
						resp.Answer = []dns.RR{ptrRecord(q.Name, "home.local.")}
					}
					resp.Extra = tc.extra
				}
				return true
			})
			info, err := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port)).Enrich(t.Context(), "127.0.0.1")
			require.NoError(t, err)
			assert.Equal(t, tc.want, info)
		})
	}
}

func TestMDNSVersionRequiresOwnedService(t *testing.T) {
	const service = "_airplay._tcp.local."
	const instance = "Player." + service
	for _, tc := range []struct {
		name, initial, later, explicit, addresses string
		model, version                            string
	}{
		{name: "no SRV", model: "AppleTV6,2"},
		{name: "proxy in follow-up", initial: "home.local.", later: "guest.local."},
		{name: "proxy in explicit SRV", explicit: "guest.local."},
		{name: "neither address matches", initial: "home.local.", addresses: "192.0.2.9 192.0.2.10"},
		{name: "one address matches", initial: "home.local.", addresses: "192.0.2.9 127.0.0.1",
			model: "AppleTV6,2", version: "18.2"},
		{name: "owned in follow-up", later: "home.local.", addresses: "127.0.0.1",
			model: "AppleTV6,2", version: "18.2"},
		{name: "explicit SRV only", explicit: "home.local.", model: "AppleTV6,2", version: "18.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
				switch q.Name {
				case reverseLoopback:
					resp.Answer = []dns.RR{ptrRecord(q.Name, "home.local.")}
				case service:
					resp.Answer = []dns.RR{ptrRecord(service, instance)}
					if tc.initial != "" {
						resp.Extra = []dns.RR{srvRecord(instance, tc.initial)}
					}
				case instance:
					if q.Qtype == dns.TypeSRV {
						if tc.explicit != "" {
							resp.Answer = []dns.RR{srvRecord(instance, tc.explicit)}
						}
						return true
					}
					resp.Answer = []dns.RR{txtRecord(instance, "model=AppleTV6,2", "osvers=18.2")}
					if tc.later != "" {
						resp.Extra = append(resp.Extra, srvRecord(instance, tc.later))
					}
					for _, address := range strings.Fields(tc.addresses) {
						resp.Extra = append(resp.Extra, &dns.A{Hdr: dns.RR_Header{Name: "home.local.",
							Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.ParseIP(address)})
					}
				}
				return true
			})
			info, err := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port)).Enrich(t.Context(), "127.0.0.1")
			require.NoError(t, err)
			require.Equal(t, tc.model, info.Model)
			require.Equal(t, tc.version, info.OSVersion)
		})
	}
}

func TestMDNSEnricher_SleepProxy(t *testing.T) {
	for _, service := range []string{"_airplay._tcp.local.", "_raop._tcp.local."} {
		t.Run(service, func(t *testing.T) {
			guest, home := "Sleeping."+service, "Kitchen."+service
			port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
				switch q.Name {
				case reverseLoopback:
					resp.Answer = []dns.RR{ptrRecord(q.Name, "Home.local.")}
					resp.Extra = []dns.RR{txtRecord(guest, "model=Mac14,5")}
				case service:
					resp.Answer = []dns.RR{ptrRecord(service, guest), ptrRecord(service, home)}
					resp.Extra = []dns.RR{
						srvRecord(guest, "mac.local."), txtRecord(guest, "model=Mac14,5"),
						srvRecord(home, "home.LOCAL."),
					}
				case home:
					resp.Answer = []dns.RR{txtRecord(guest, "model=Mac14,5"), txtRecord(home, "model=AppleTV5,3")}
				case guest:
					t.Error("followed the proxied instance")
				}
				return true
			})
			info, err := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port)).Enrich(t.Context(), "127.0.0.1")
			require.NoError(t, err)
			assert.Equal(t, db.MDNSInfo{Name: "Home.local", Model: "AppleTV5,3", ServicePort: 7000}, info)
		})
	}
}

func TestMDNSEnricher_ModelRequiresConsistentSRV(t *testing.T) {
	for _, service := range []string{"_airplay._tcp.local.", "_raop._tcp.local."} {
		for _, tc := range []struct{ name, target, model string }{
			{"proxy", "guest.local.", ""},
			{"own service", "home.local.", "AppleTV6,2"},
			{"no answer", "", "AppleTV6,2"},
		} {
			t.Run(service+tc.name, func(t *testing.T) {
				instance := "Player." + service
				port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
					switch {
					case q.Name == reverseLoopback:
						resp.Answer = []dns.RR{ptrRecord(q.Name, "home.local.")}
					case q.Name == service:
						resp.Answer = []dns.RR{ptrRecord(service, instance)}
					case q.Name == instance && q.Qtype == dns.TypeTXT:
						resp.Answer = []dns.RR{txtRecord(instance, "model=AppleTV6,2")}
					case q.Name == instance && q.Qtype == dns.TypeSRV:
						if tc.target == "" {
							return false
						}
						resp.Answer = []dns.RR{srvRecord(instance, tc.target)}
					}
					return true
				})
				info, err := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port),
					enrichment.WithMDNSServiceTimeout(200*time.Millisecond)).Enrich(t.Context(), "127.0.0.1")
				require.NoError(t, err)
				assert.Equal(t, "home.local", info.Name)
				assert.Equal(t, tc.model, info.Model)
			})
		}
	}
}

func TestMDNSEnricher_SkipsUnownedInstances(t *testing.T) {
	const (
		airplay = "_airplay._tcp.local."
		raop    = "_raop._tcp.local."
	)
	port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
		switch q.Name {
		case reverseLoopback:
			resp.Answer = []dns.RR{ptrRecord(q.Name, "home.local.")}
		case "home._device-info._tcp.local.":
			resp.Extra = []dns.RR{txtRecord("Guest._device-info._tcp.local.", "model=Mac14,2")}
		case airplay:
			resp.Answer = []dns.RR{ptrRecord(q.Name, "Guest."+airplay)}
			resp.Extra = []dns.RR{
				srvRecord("Guest."+airplay, "guest.local."), txtRecord("Guest."+airplay, "model=Mac14,2"),
			}
		case raop:
			resp.Answer = []dns.RR{ptrRecord(q.Name, "A."+raop), ptrRecord(q.Name, "B."+raop)}
			resp.Extra = []dns.RR{txtRecord("A."+raop, "am=AppleTV5,3")}
		default:
			t.Errorf("unexpected follow-up %v", q)
		}
		return true
	})
	info, err := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port)).Enrich(t.Context(), "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, db.MDNSInfo{Name: "home.local"}, info)
}

func TestMDNSEnricher_FriendlyDeviceInfo(t *testing.T) {
	const (
		service  = "_airplay._tcp.local."
		friendly = `Alex\'s\ MacBook\ Pro.`
	)
	port := serveMDNS(t, func(q dns.Question, resp *dns.Msg) bool {
		switch q.Name {
		case reverseLoopback:
			resp.Answer = []dns.RR{ptrRecord(q.Name, "mbp.local.")}
		case "mbp._device-info._tcp.local.":
			return false
		case service:
			resp.Answer = []dns.RR{ptrRecord(service, friendly+service)}
			resp.Extra = []dns.RR{
				srvRecord(friendly+service, "mbp.local."), txtRecord(friendly+service, "model=Mac14,2", "osvers=15.1"),
			}
		case friendly + "_device-info._tcp.local.":
			resp.Answer = []dns.RR{txtRecord(q.Name, "model=Mac14,2", "osxvers=24")}
		case "_raop._tcp.local.":
			return false
		default:
			t.Errorf("unexpected query %v", q)
		}
		return true
	})
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSPort(port), enrichment.WithMDNSServiceTimeout(200*time.Millisecond),
	)
	info, err := e.Enrich(t.Context(), "127.0.0.1")
	require.NoError(t, err)
	assert.Equal(t, db.MDNSInfo{Name: "mbp.local", Model: "Mac14,2", ServicePort: 7000,
		OSVersion: "15.1", OSXVersion: "24"}, info)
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
	snapshotErr error
	mu          sync.Mutex
	written     map[uuid.UUID]db.MDNSInfo
	moved       bool // the host no longer holds the address
	err         error
}

func (w *fakeMDNSWriter) MDNSSnapshot(context.Context) (string, error) {
	return "before", w.snapshotErr
}

func (w *fakeMDNSWriter) UpdateMDNSInfo(
	_ context.Context, hostID uuid.UUID, _ db.IPAddr, info db.MDNSInfo,
) (bool, error) {
	if w.moved || w.err != nil {
		return false, w.err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.written == nil {
		w.written = make(map[uuid.UUID]db.MDNSInfo)
	}
	w.written[hostID] = info
	return true, nil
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
	assert.Equal(t, "before", writer.written[hostID].Snapshot)
	writer = &fakeMDNSWriter{snapshotErr: errors.New("database unavailable")}
	assert.Empty(t, e.EnrichHosts(context.Background(), hosts, writer))
	assert.Empty(t, writer.written)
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

// The caller refreshes the hosts it gets back, so a dropped answer is not one.
func TestMDNSEnricher_EnrichHosts_DroppedAnswerIsNotAnUpdate(t *testing.T) {
	port := startFakeMDNSServer(t, "laptop.local")
	e := enrichment.NewMDNSEnricher(enrichment.WithMDNSPort(port))
	hosts := []*db.Host{{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("127.0.0.1")}}}

	assert.Empty(t, e.EnrichHosts(context.Background(), hosts, &fakeMDNSWriter{moved: true}))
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
