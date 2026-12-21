package dnszone

import (
	"context"
	"fmt"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func a(name, ip string) Record     { return Record{FQDN: name, Type: TypeA, Value: ip} }
func aaaa(name, ip string) Record  { return Record{FQDN: name, Type: TypeAAAA, Value: ip} }
func cname(name, to string) Record { return Record{FQDN: name, Type: TypeCNAME, Value: to} }

// resolveAll resolves records with no cap.
func resolveAll(t *testing.T, records []Record) []Record {
	t.Helper()
	out, err := ResolveCNAMEs(context.Background(), records, 0)
	require.NoError(t, err)
	return out
}

// resolved maps each CNAME (name → target) of out to its resolved addresses.
func resolved(out []Record) map[string][]string {
	m := make(map[string][]string)
	for _, r := range out {
		if r.Type != TypeCNAME {
			continue
		}
		ip := ""
		if r.ResolvedIP.IsValid() {
			ip = r.ResolvedIP.String()
		}
		m[r.FQDN] = append(m[r.FQDN], ip)
	}
	return m
}

func TestResolveCNAMEs(t *testing.T) {
	tests := []struct {
		name string
		in   []Record
		want map[string][]string
	}{
		{
			name: "direct alias",
			in:   []Record{a("web.z", "10.0.0.1"), cname("www.z", "web.z")},
			want: map[string][]string{"www.z": {"10.0.0.1"}},
		},
		{
			name: "chain",
			in:   []Record{cname("a.z", "b.z"), cname("b.z", "c.z"), a("c.z", "10.0.0.3")},
			want: map[string][]string{"a.z": {"10.0.0.3"}, "b.z": {"10.0.0.3"}},
		},
		{
			name: "round-robin target gives one record per address",
			in: []Record{
				a("lb.z", "10.0.0.20"), a("lb.z", "10.0.0.10"), aaaa("lb.z", "fd00::1"),
				cname("app.z", "lb.z"),
			},
			want: map[string][]string{"app.z": {"10.0.0.10", "10.0.0.20", "fd00::1"}},
		},
		{
			name: "out-of-zone target stays unresolved",
			in:   []Record{cname("cdn.z", "edge.example.net")},
			want: map[string][]string{"cdn.z": {""}},
		},
		{
			name: "cycle stops",
			in:   []Record{cname("x.z", "y.z"), cname("y.z", "x.z")},
			want: map[string][]string{"x.z": {""}, "y.z": {""}},
		},
		{
			name: "self loop stops",
			in:   []Record{cname("x.z", "x.z")},
			want: map[string][]string{"x.z": {""}},
		},
		{
			name: "repeated address records count once",
			in:   []Record{a("lb.z", "10.0.0.1"), a("lb.z", "10.0.0.1"), cname("app.z", "lb.z")},
			want: map[string][]string{"app.z": {"10.0.0.1"}},
		},
		{
			// x.z has two CNAMEs (each its own records); w.z, aliasing x.z,
			// reaches the distinct addresses of both.
			name: "a name with two targets merges their addresses",
			in: []Record{
				cname("w.z", "x.z"), cname("x.z", "b.z"), cname("x.z", "c.z"),
				a("b.z", "10.0.0.2"), a("c.z", "10.0.0.2"), a("c.z", "10.0.0.1"),
			},
			want: map[string][]string{
				"w.z": {"10.0.0.1", "10.0.0.2"},
				"x.z": {"10.0.0.2", "10.0.0.1", "10.0.0.2"},
			},
		},
		{
			name: "loop with an exit resolves through the exit",
			in: []Record{
				cname("w.z", "x.z"), cname("x.z", "y.z"), cname("y.z", "x.z"), cname("y.z", "h.z"),
				a("h.z", "10.0.0.7"),
			},
			want: map[string][]string{"w.z": {"10.0.0.7"}, "x.z": {"10.0.0.7"}, "y.z": {"10.0.0.7", "10.0.0.7"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resolved(resolveAll(t, tt.in)))
		})
	}
}

func TestResolveCNAMEs_MaxDepth(t *testing.T) {
	// c0 → c1 → … → cN, where cN has an address.
	chain := func(n int) []Record {
		recs := make([]Record, 0, n+1)
		for i := range n {
			recs = append(recs, cname(fmt.Sprintf("c%d.z", i), fmt.Sprintf("c%d.z", i+1)))
		}
		return append(recs, a(fmt.Sprintf("c%d.z", n), "10.9.9.9"))
	}

	within := resolved(resolveAll(t, chain(MaxCNAMEDepth)))
	assert.Equal(t, []string{"10.9.9.9"}, within["c0.z"])

	beyond := resolved(resolveAll(t, chain(MaxCNAMEDepth+1)))
	assert.Equal(t, []string{""}, beyond["c0.z"])
	assert.Equal(t, []string{"10.9.9.9"}, beyond["c1.z"])
}

func TestResolveCNAMEs_AddressRecordsAndOrder(t *testing.T) {
	in := []Record{
		{FQDN: "z", Type: TypeTXT, Value: "v=spf1 -all"},
		a("h.z", "10.0.0.1"),
		aaaa("h6.z", "::ffff:10.0.0.2"),
		cname("w.z", "h.z"),
	}
	out := resolveAll(t, in)
	assert.Len(t, out, 4)
	assert.Equal(t, TypeTXT, out[0].Type)
	assert.False(t, out[0].ResolvedIP.IsValid())
	assert.Equal(t, netip.MustParseAddr("10.0.0.1"), out[1].ResolvedIP)
	assert.Equal(t, netip.MustParseAddr("10.0.0.2"), out[2].ResolvedIP, "mapped addresses are unmapped")
	assert.Equal(t, "w.z", out[3].FQDN)
}

// fanIn is n CNAMEs aliasing one name with ips addresses.
func fanIn(n, ips int) []Record {
	recs := make([]Record, 0, n+ips)
	for i := range ips {
		recs = append(recs, a("lb.z", fmt.Sprintf("10.%d.%d.%d", i>>16&0xff, i>>8&0xff, i&0xff)))
	}
	for i := range n {
		recs = append(recs, cname(fmt.Sprintf("c%d.z", i), "lb.z"))
	}
	return recs
}

func TestResolveCNAMEs_ExpansionCap(t *testing.T) {
	// 10,000 aliases of a 1,000-address name expand to 10 million records:
	// resolution stops at the cap instead of building them.
	_, err := ResolveCNAMEs(context.Background(), fanIn(10_000, 1_000), MaxZoneRecords)
	require.ErrorIs(t, err, ErrTooManyRecords)
	assert.Contains(t, err.Error(), "after CNAME expansion")

	t.Run("at the cap", func(t *testing.T) {
		// 3 address records + 2 aliases × 3 addresses = 9.
		out, err := ResolveCNAMEs(context.Background(), fanIn(2, 3), 9)
		require.NoError(t, err)
		assert.Len(t, out, 9)
		_, err = ResolveCNAMEs(context.Background(), fanIn(2, 3), 8)
		assert.ErrorIs(t, err, ErrTooManyRecords)
	})

	t.Run("intermediate multi-target merge deduplicates and honors cap", func(t *testing.T) {
		// hub.z has 50 CNAME targets all pointing to shared lb.z (20 addresses):
		// deduplicating during merge keeps the merged set at 20 instead of 1,000.
		recs := fanIn(0, 20)
		for i := range 50 {
			mid := fmt.Sprintf("m%d.z", i)
			recs = append(recs, cname(mid, "lb.z"), cname("hub.z", mid))
		}
		r := newCNAMEResolver(context.Background(), recs, 20)
		ips, err := r.resolve("hub.z")
		require.NoError(t, err)
		assert.Len(t, ips, 20)

		// Disjoint targets exceeding maxRecords fail inside follow before full expansion.
		disjoint := make([]Record, 0, 31)
		disjoint = append(disjoint, cname("top.z", "hub.z"))
		for i := range 5 {
			tName := fmt.Sprintf("t%d.z", i)
			disjoint = append(disjoint, cname("hub.z", tName))
			for j := range 5 {
				disjoint = append(disjoint, a(tName, fmt.Sprintf("10.0.%d.%d", i, j)))
			}
		}
		_, err = ResolveCNAMEs(context.Background(), disjoint, 10)
		require.ErrorIs(t, err, ErrTooManyRecords)
	})

	t.Run("intermediate merge checks cap on initial target and cancellation directly", func(t *testing.T) {
		// First target already exceeds maxRecords and second target is duplicate:
		// mergeAddrs must reject before copying or sorting.
		oversized := fanIn(0, 15)
		oversized = append(oversized, cname("m1.z", "lb.z"), cname("m2.z", "lb.z"),
			cname("hub.z", "m1.z"), cname("hub.z", "m2.z"))
		rCap := newCNAMEResolver(context.Background(), oversized, 10)
		_, err := rCap.resolve("hub.z")
		require.ErrorIs(t, err, ErrTooManyRecords)

		// Isolate mergeAddrs cancellation via r.resolve directly.
		recs := fanIn(0, ctxCheckInterval)
		recs = append(recs, cname("m1.z", "lb.z"), cname("m2.z", "lb.z"),
			cname("hub.z", "m1.z"), cname("hub.z", "m2.z"))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rCancel := newCNAMEResolver(ctx, recs, 0)
		_, err = rCancel.resolve("hub.z")
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestResolveCNAMEs_FanInResolvesSharedTargetOnce(t *testing.T) {
	recs := append(fanIn(0, 3), cname("mid.z", "lb.z"))
	r := newCNAMEResolver(context.Background(), recs, 0)

	first, err := r.resolve("mid.z")
	require.NoError(t, err)
	require.Len(t, first, 3)
	for range 1000 {
		ips, err := r.resolve("mid.z")
		require.NoError(t, err)
		assert.Same(t, &first[0], &ips[0], "a shared target's addresses are resolved once and shared")
	}
	assert.Len(t, r.memo, 1)

	// Through ResolveCNAMEs: 1,000 aliases of mid.z, three addresses each.
	for i := range 1000 {
		recs = append(recs, cname(fmt.Sprintf("c%d.z", i), "mid.z"))
	}
	out := resolveAll(t, recs)
	assert.Len(t, out, 3+3+1000*3)
	assert.Equal(t, []string{"10.0.0.0", "10.0.0.1", "10.0.0.2"}, resolved(out)["c999.z"])
}

func TestResolveCNAMEs_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ResolveCNAMEs(ctx, fanIn(2*ctxCheckInterval, 1), 0)
	assert.ErrorIs(t, err, context.Canceled)

	// A small zone resolves before its first context check.
	_, err = ResolveCNAMEs(ctx, fanIn(1, 1), 0)
	assert.NoError(t, err)
}

func TestInZone(t *testing.T) {
	assert.True(t, InZone("example.test", "example.test"))
	assert.True(t, InZone("a.b.example.test", "example.test"))
	assert.False(t, InZone("badexample.test", "example.test"))
	assert.False(t, InZone("example.test.evil", "example.test"))
	assert.False(t, InZone("test", "example.test"))
}

func TestNormalizeName(t *testing.T) {
	assert.Equal(t, "www.example.com", NormalizeName(" WWW.Example.COM. "))
	assert.Equal(t, "", NormalizeName("."))
}

func TestValidateZoneName(t *testing.T) {
	for _, ok := range []string{"example.com", "corp.internal", "10.in-addr.arpa", "lab"} {
		assert.NoError(t, ValidateZoneName(ok), ok)
	}
	for _, bad := range []string{"", "has space.com", "a/b", "*.example.com", "a..b"} {
		assert.Error(t, ValidateZoneName(bad), bad)
	}
}
