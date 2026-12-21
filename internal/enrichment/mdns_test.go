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

// startFakeMDNSServer opens a random UDP port, serves one PTR response, then closes.
// It returns the port it is listening on.
func startFakeMDNSServer(t *testing.T, responseName string) int {
	t.Helper()

	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { pc.Close() })

	port := pc.LocalAddr().(*net.UDPAddr).Port

	go func() {
		buf := make([]byte, 512)
		n, remote, readErr := pc.ReadFrom(buf)
		if readErr != nil {
			return
		}
		req := new(dns.Msg)
		if parseErr := req.Unpack(buf[:n]); parseErr != nil || len(req.Question) == 0 {
			return
		}
		resp := new(dns.Msg)
		resp.SetReply(req)
		resp.Answer = append(resp.Answer, &dns.PTR{
			Hdr: dns.RR_Header{
				Name:   req.Question[0].Name,
				Rrtype: dns.TypePTR,
				Class:  dns.ClassINET,
				Ttl:    120,
			},
			Ptr: responseName + ".",
		})
		b, packErr := resp.Pack()
		if packErr != nil {
			return
		}
		_, _ = pc.WriteTo(b, remote)
	}()

	return port
}

func TestMDNSEnricher_Enrich_Success(t *testing.T) {
	port := startFakeMDNSServer(t, "mydevice.local")

	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(2*time.Second),
		enrichment.WithMDNSPort(port),
	)

	name, err := e.Enrich(context.Background(), "127.0.0.1")
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(name, ".local"),
		"expected .local suffix, got %q", name)
}

func TestMDNSEnricher_Enrich_NoResponse(t *testing.T) {
	// Use port 1 — unreachable, should time out immediately and return ("", nil).
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(100*time.Millisecond),
		enrichment.WithMDNSPort(1),
	)

	name, err := e.Enrich(context.Background(), "127.0.0.1")
	assert.NoError(t, err, "timeout must not be returned as an error")
	assert.Empty(t, name)
}

func TestMDNSEnricher_Enrich_ContextDeadlineRespected(t *testing.T) {
	e := enrichment.NewMDNSEnricher(
		enrichment.WithMDNSTimeout(5*time.Second),
		enrichment.WithMDNSPort(1),
	)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	name, err := e.Enrich(ctx, "127.0.0.1")
	elapsed := time.Since(start)

	assert.NoError(t, err)
	assert.Empty(t, name)
	// Should have returned in under 1s, not waited the full 5s enricher timeout.
	assert.Less(t, elapsed, time.Second, "should respect context deadline")
}

type fakeMDNSWriter struct {
	mu      sync.Mutex
	written map[uuid.UUID]string
	err     error
}

func (w *fakeMDNSWriter) UpdateMDNSName(_ context.Context, hostID uuid.UUID, name string) error {
	if w.err != nil {
		return w.err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.written == nil {
		w.written = make(map[uuid.UUID]string)
	}
	w.written[hostID] = name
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
	assert.Equal(t, "printer.local", writer.written[hostID])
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

	name, err := e.Enrich(context.Background(), "127.0.0.1")
	require.NoError(t, err)
	assert.Empty(t, name, "non-.local PTR responses must be ignored")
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
