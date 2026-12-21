package dnszone

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	testZone    = "example.test"
	testKeyName = "xfr-key."
	// base64 of "0123456789abcdef0123456789abcdef"
	testKey  = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	wrongKey = "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA="
)

func mustRR(t *testing.T, s string) dns.RR {
	t.Helper()
	rr, err := dns.NewRR(s)
	require.NoError(t, err)
	return rr
}

// zoneRRs is the test zone, SOA first and last as AXFR sends it.
func zoneRRs(t *testing.T) []dns.RR {
	soa := mustRR(t, "example.test. 3600 IN SOA ns1.example.test. admin.example.test. 2026122101 7200 3600 1209600 300")
	return []dns.RR{
		soa,
		mustRR(t, "example.test. 3600 IN NS ns1.example.test."),
		mustRR(t, "NS1.Example.Test. 300 IN A 10.0.0.53"),
		mustRR(t, "lb.example.test. 60 IN A 10.0.0.10"),
		mustRR(t, "lb.example.test. 60 IN A 10.0.0.11"),
		mustRR(t, "lb.example.test. 60 IN AAAA fd00::10"),
		mustRR(t, "app.example.test. 300 IN CNAME lb.example.test."),
		mustRR(t, "api.example.test. 300 IN CNAME app.example.test."),
		mustRR(t, "cdn.example.test. 300 IN CNAME edge.provider.net."),
		mustRR(t, "loop1.example.test. 300 IN CNAME loop2.example.test."),
		mustRR(t, "loop2.example.test. 300 IN CNAME loop1.example.test."),
		mustRR(t, `example.test. 300 IN TXT "v=spf1 " "-all"`),
		mustRR(t, "_ldap._tcp.example.test. 300 IN SRV 0 100 389 ns1.example.test."),
		mustRR(t, "example.test. 300 IN MX 10 mail.example.test."),
		soa,
	}
}

// startAXFRServer serves the test zone on a loopback TCP port, in two
// messages, and returns its address. With tsigSecret, requests must carry a
// valid TSIG signature by testKeyName.
func startAXFRServer(t *testing.T, rrs []dns.RR, tsigSecret string) string {
	t.Helper()
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		if tsigSecret != "" && (r.IsTsig() == nil || w.TsigStatus() != nil) {
			m := new(dns.Msg)
			m.SetRcode(r, dns.RcodeNotAuth)
			_ = w.WriteMsg(m)
			return
		}
		ch := make(chan *dns.Envelope, 2)
		half := len(rrs) / 2
		ch <- &dns.Envelope{RR: rrs[:half]}
		ch <- &dns.Envelope{RR: rrs[half:]}
		close(ch)
		_ = new(dns.Transfer).Out(w, r, ch)
	})
	return serve(t, handler, tsigSecret)
}

func serve(t *testing.T, handler dns.Handler, tsigSecret string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &dns.Server{Listener: ln, Net: "tcp", Handler: handler}
	if tsigSecret != "" {
		srv.TsigSecret = map[string]string{testKeyName: tsigSecret}
	}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return ln.Addr().String()
}

func axfrZone(server string, cfg db.DNSZoneConfig, secret string) *db.DNSZoneWithSecret {
	cfg.Server = server
	return &db.DNSZoneWithSecret{
		DNSZone: db.DNSZone{ZoneName: testZone, Provider: db.DNSZoneProviderAXFR, Config: cfg},
		Secret:  secret,
	}
}

// byName groups a result's records by "TYPE fqdn".
func byName(res *SyncResult) map[string][]Record {
	m := make(map[string][]Record)
	for _, r := range res.Records {
		k := r.Type + " " + r.FQDN
		m[k] = append(m[k], r)
	}
	return m
}

func TestAXFRSyncer_PlainTransfer(t *testing.T) {
	addr := startAXFRServer(t, zoneRRs(t), "")

	res, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.NoError(t, err)

	require.NotNil(t, res.Serial)
	assert.Equal(t, int64(2026122101), *res.Serial)

	got := byName(res)
	assert.Equal(t, "10.0.0.53", got["A ns1.example.test"][0].Value, "names are lowercased, dot dropped")
	assert.Equal(t, 300, got["A ns1.example.test"][0].TTL)
	assert.Len(t, got["A lb.example.test"], 2)

	// A CNAME to a three-address name: one record per address.
	app := got["CNAME app.example.test"]
	require.Len(t, app, 3)
	for _, r := range app {
		assert.Equal(t, "lb.example.test", r.Value)
	}
	assert.Equal(t, "10.0.0.10", app[0].ResolvedIP.String())
	assert.Equal(t, "10.0.0.11", app[1].ResolvedIP.String())
	assert.Equal(t, "fd00::10", app[2].ResolvedIP.String())
	assert.Len(t, got["CNAME api.example.test"], 3, "a chain resolves through the zone")

	require.Len(t, got["CNAME cdn.example.test"], 1)
	assert.False(t, got["CNAME cdn.example.test"][0].ResolvedIP.IsValid())
	require.Len(t, got["CNAME loop1.example.test"], 1)
	assert.False(t, got["CNAME loop1.example.test"][0].ResolvedIP.IsValid(), "a loop resolves to nothing")

	assert.Equal(t, "v=spf1 -all", got["TXT example.test"][0].Value)
	assert.Equal(t, "0 100 389 ns1.example.test", got["SRV _ldap._tcp.example.test"][0].Value)
	assert.NotContains(t, got, "MX example.test", "types a sync does not keep are skipped")
	assert.NotContains(t, got, "NS example.test")
}

func TestAXFRSyncer_TSIG(t *testing.T) {
	addr := startAXFRServer(t, zoneRRs(t), testKey)
	cfg := db.DNSZoneConfig{TSIGName: "XFR-Key", TSIGAlgorithm: "hmac-sha256"}

	t.Run("signed transfer succeeds", func(t *testing.T) {
		res, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, cfg, testKey))
		require.NoError(t, err)
		assert.NotEmpty(t, res.Records)
	})

	t.Run("wrong key is rejected", func(t *testing.T) {
		_, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, cfg, wrongKey))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), wrongKey, "the secret never appears in errors")
	})

	t.Run("unsigned request is refused", func(t *testing.T) {
		_, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
		require.Error(t, err)
	})
}

func TestAXFRSyncer_RefusedTransfer(t *testing.T) {
	addr := serve(t, dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetRcode(r, dns.RcodeRefused)
		_ = w.WriteMsg(m)
	}), "")

	_, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "zone transfer from")
}

func TestAXFRSyncer_ContextCancellation(t *testing.T) {
	release := make(chan struct{})
	addr := serve(t, dns.HandlerFunc(func(dns.ResponseWriter, *dns.Msg) {
		<-release // never answer
	}), "")
	t.Cleanup(func() { close(release) })

	t.Run("caller deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := NewAXFRSyncer().Sync(ctx, axfrZone(addr, db.DNSZoneConfig{}, ""))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Less(t, time.Since(start), 5*time.Second)
	})

	t.Run("caller cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := NewAXFRSyncer().Sync(ctx, axfrZone(addr, db.DNSZoneConfig{}, ""))
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("transfer timeout", func(t *testing.T) {
		s := NewAXFRSyncer()
		s.TransferTimeout = 100 * time.Millisecond
		_, err := s.Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestAXFRSyncer_MaxRecords(t *testing.T) {
	addr := startAXFRServer(t, zoneRRs(t), "")
	s := NewAXFRSyncer()
	s.MaxRecords = 5

	_, err := s.Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.ErrorIs(t, err, ErrTooManyRecords)
}

func TestAXFRSyncer_ConnectFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	_, err = NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connect to "+addr)
}

func TestAXFRSyncer_Validate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     db.DNSZoneConfig
		secret  string
		wantErr string
	}{
		{name: "host", cfg: db.DNSZoneConfig{Server: "ns1.example.com"}},
		{name: "host:port", cfg: db.DNSZoneConfig{Server: "10.0.0.1:5353"}},
		{name: "bare ipv6", cfg: db.DNSZoneConfig{Server: "fd00::53"}},
		{name: "bracketed ipv6 with port", cfg: db.DNSZoneConfig{Server: "[fd00::53]:53"}},
		{name: "tsig", cfg: db.DNSZoneConfig{Server: "ns1", TSIGName: "k"}, secret: testKey},
		{name: "tsig sha512", cfg: db.DNSZoneConfig{Server: "ns1", TSIGName: "k", TSIGAlgorithm: "HMAC-SHA512"},
			secret: testKey},
		{name: "no server", cfg: db.DNSZoneConfig{}, wantErr: "config.server is required"},
		{name: "bad port", cfg: db.DNSZoneConfig{Server: "ns1:99999"}, wantErr: "invalid port"},
		{name: "bad host", cfg: db.DNSZoneConfig{Server: "ns1/zone"}, wantErr: "not a valid host"},
		{name: "url", cfg: db.DNSZoneConfig{Server: "http://ns1"}, wantErr: "invalid port"},
		{name: "tsig without secret", cfg: db.DNSZoneConfig{Server: "ns1", TSIGName: "k"},
			wantErr: "needs a secret"},
		{name: "secret not base64", cfg: db.DNSZoneConfig{Server: "ns1", TSIGName: "k"}, secret: "not base64!",
			wantErr: "not a base64"},
		{name: "secret of line breaks", cfg: db.DNSZoneConfig{Server: "ns1", TSIGName: "k"}, secret: "\r\n\n",
			wantErr: "empty TSIG key"},
		{name: "md5 unsupported", cfg: db.DNSZoneConfig{Server: "ns1", TSIGName: "k", TSIGAlgorithm: "hmac-md5"},
			secret: testKey, wantErr: "not supported"},
		{name: "secret without key name", cfg: db.DNSZoneConfig{Server: "ns1"}, secret: testKey,
			wantErr: "needs config.tsig_name"},
		{name: "algorithm without key name", cfg: db.DNSZoneConfig{Server: "ns1", TSIGAlgorithm: "hmac-sha1"},
			wantErr: "needs config.tsig_name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := NewAXFRSyncer().Validate(axfrZone(tt.cfg.Server, tt.cfg, tt.secret))
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

const testSOA = "example.test. 3600 IN SOA ns1.example.test. admin.example.test. %d 7200 3600 1209600 300"

func soaRR(t *testing.T, serial int) dns.RR { return mustRR(t, fmt.Sprintf(testSOA, serial)) }

// collectRRs runs the collector of a transfer of testZone over messages, as
// the transfer goroutine would deliver them.
func collectRRs(msgs ...[]dns.RR) (*SyncResult, error) {
	ch := make(chan *dns.Envelope, len(msgs))
	for _, m := range msgs {
		ch <- &dns.Envelope{RR: m}
	}
	close(ch)
	return NewAXFRSyncer().collect(context.Background(), testZone, ch, func() {})
}

func TestAXFRSyncer_SOAFraming(t *testing.T) {
	host := mustRR(t, "h.example.test. 300 IN A 10.0.0.1")
	tests := []struct {
		name    string
		msgs    [][]dns.RR
		wantErr string
	}{
		{
			name: "opening SOA for another zone",
			msgs: [][]dns.RR{{
				mustRR(t, "other.test. 3600 IN SOA ns1.other.test. admin.other.test. 1 7200 3600 1209600 300"),
				host, soaRR(t, 1),
			}},
			wantErr: `has an SOA for "other.test"`,
		},
		{
			name: "closing SOA for another zone",
			msgs: [][]dns.RR{{
				soaRR(t, 1), host,
				mustRR(t, "sub.example.test. 3600 IN SOA ns1.example.test. admin.example.test. "+
					"1 7200 3600 1209600 300"),
			}},
			wantErr: `has an SOA for "sub.example.test"`,
		},
		{
			name:    "closing serial differs",
			msgs:    [][]dns.RR{{soaRR(t, 1), host}, {soaRR(t, 2)}},
			wantErr: "closes with SOA serial 2, not its opening serial 1",
		},
		{
			name:    "missing closing SOA",
			msgs:    [][]dns.RR{{soaRR(t, 1), host}, {host}},
			wantErr: "ended without its closing SOA",
		},
		{
			name:    "records after an intermediate SOA",
			msgs:    [][]dns.RR{{soaRR(t, 1), host, soaRR(t, 1), host}, {soaRR(t, 1)}},
			wantErr: "records after its closing SOA",
		},
		{
			name:    "a third SOA",
			msgs:    [][]dns.RR{{soaRR(t, 1), host, soaRR(t, 1)}, {soaRR(t, 1)}},
			wantErr: "records after its closing SOA",
		},
		{
			name:    "no opening SOA",
			msgs:    [][]dns.RR{{host, soaRR(t, 1)}},
			wantErr: "does not start with its SOA",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := collectRRs(tt.msgs...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}

	t.Run("an apex name in another case matches", func(t *testing.T) {
		res, err := collectRRs([]dns.RR{
			mustRR(t, "Example.TEST. 3600 IN SOA ns1.example.test. admin.example.test. 7 7200 3600 1209600 300"),
			host,
		}, []dns.RR{soaRR(t, 7)})
		require.NoError(t, err)
		assert.Equal(t, int64(7), *res.Serial)
		assert.Len(t, res.Records, 1)
	})
}

func TestAXFRSyncer_WrongApexOverTheWire(t *testing.T) {
	other := mustRR(t, "other.test. 3600 IN SOA ns1.other.test. admin.other.test. 1 7200 3600 1209600 300")
	addr := startAXFRServer(t, []dns.RR{other, mustRR(t, "h.other.test. 300 IN A 10.0.0.1"), other}, "")

	_, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `has an SOA for "other.test"`)
}

func TestAXFRSyncer_TruncatedTransfer(t *testing.T) {
	addr := serve(t, dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		ch := make(chan *dns.Envelope, 1)
		ch <- &dns.Envelope{RR: []dns.RR{soaRR(t, 1), mustRR(t, "h.example.test. 300 IN A 10.0.0.1")}}
		close(ch)
		_ = new(dns.Transfer).Out(w, r, ch)
		_ = w.Close() // the connection drops before the closing SOA
	}), "")

	_, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "zone transfer from")
}

func TestAXFRSyncer_OutOfZoneRecordsAreDropped(t *testing.T) {
	soa := soaRR(t, 1)
	addr := startAXFRServer(t, []dns.RR{
		soa,
		mustRR(t, "cdn.example.test. 300 IN CNAME edge.provider.net."),
		// Owned outside the zone: a server must not be able to point the
		// zone's CNAMEs at an address this way.
		mustRR(t, "edge.provider.net. 300 IN A 192.0.2.66"),
		mustRR(t, "badexample.test. 300 IN A 192.0.2.67"),
		mustRR(t, "deep.sub.example.test. 300 IN A 10.0.0.9"),
		soa,
	}, "")

	res, err := NewAXFRSyncer().Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.NoError(t, err)
	got := byName(res)
	assert.NotContains(t, got, "A edge.provider.net")
	assert.NotContains(t, got, "A badexample.test")
	assert.Contains(t, got, "A deep.sub.example.test")
	require.Len(t, got["CNAME cdn.example.test"], 1)
	assert.False(t, got["CNAME cdn.example.test"][0].ResolvedIP.IsValid(), "an external CNAME stays unresolved")
}

func TestAXFRSyncer_CNAMEExpansionCap(t *testing.T) {
	// Seven records in the transfer, but three aliases of a three-address
	// name expand past a cap of ten.
	soa := soaRR(t, 1)
	addr := startAXFRServer(t, []dns.RR{
		soa,
		mustRR(t, "lb.example.test. 60 IN A 10.0.0.1"),
		mustRR(t, "lb.example.test. 60 IN A 10.0.0.2"),
		mustRR(t, "lb.example.test. 60 IN A 10.0.0.3"),
		mustRR(t, "a.example.test. 60 IN CNAME lb.example.test."),
		mustRR(t, "b.example.test. 60 IN CNAME lb.example.test."),
		mustRR(t, "c.example.test. 60 IN CNAME lb.example.test."),
		soa,
	}, "")
	s := NewAXFRSyncer()
	s.MaxRecords = 10

	_, err := s.Sync(context.Background(), axfrZone(addr, db.DNSZoneConfig{}, ""))
	require.ErrorIs(t, err, ErrTooManyRecords)
	assert.Contains(t, err.Error(), "after CNAME expansion")
}

func TestTTL(t *testing.T) {
	assert.Equal(t, 300, ttl(300))
	assert.Equal(t, 2147483647, ttl(2147483647))
	assert.Equal(t, 0, ttl(2147483648), "a TTL with the top bit set reads as 0")
}

func TestRegistry(t *testing.T) {
	r := DefaultRegistry()
	s, err := r.Get(db.DNSZoneProviderAXFR)
	require.NoError(t, err)
	assert.IsType(t, &AXFRSyncer{}, s)

	for _, provider := range []string{db.DNSZoneProviderAzureDNS, db.DNSZoneProviderAzurePrivateDNS} {
		s, err = r.Get(provider)
		require.NoError(t, err)
		assert.IsType(t, &AzureSyncer{}, s)
	}

	_, err = r.Get("unknown")
	assert.ErrorIs(t, err, ErrUnsupportedProvider)
}
