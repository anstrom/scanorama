package enrichment

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

type fakeCertNameStore struct {
	certs   []*db.Certificate
	listErr error
	setErr  error
	set     map[int][]string
}

func (f *fakeCertNameStore) ListCertificates(context.Context, uuid.UUID) ([]*db.Certificate, error) {
	return f.certs, f.listErr
}

func (f *fakeCertNameStore) SetCertificateDNSNames(
	_ context.Context, _ string, c *db.Certificate, names []string,
) (bool, error) {
	if f.set == nil {
		f.set = map[int][]string{}
	}
	f.set[c.Port] = names
	return f.setErr == nil, f.setErr
}

// fakeHostLookup answers from a map; a name missing from it does not exist.
type fakeHostLookup struct {
	addrs   map[string][]string
	errs    map[string]error
	queried []string
}

func (f *fakeHostLookup) LookupHost(_ context.Context, host string) ([]string, error) {
	f.queried = append(f.queried, host)
	if err, ok := f.errs[host]; ok {
		return nil, err
	}
	if a, ok := f.addrs[host]; ok {
		return a, nil
	}
	return nil, fmt.Errorf("dns: forward lookup for %q: %w", host, &net.DNSError{Err: "no such host", IsNotFound: true})
}

type fakeCNAMELookup map[string]string

func (f fakeCNAMELookup) LookupCNAME(_ context.Context, host string) (string, error) {
	if c, ok := f[host]; ok {
		return c, nil
	}
	return host + ".", nil
}

func certWith(port int, cn string, sans ...string) *db.Certificate {
	return &db.Certificate{Port: port, SubjectCN: &cn, SANs: sans}
}

func TestCertNameVerifier_VerifyHost(t *testing.T) {
	const hostIP = "10.0.0.60"
	// scanorama.s6.example.com has an A record for the host;
	// scanorama.example.com is a CNAME for it.
	lookups := func() *fakeHostLookup {
		return &fakeHostLookup{addrs: map[string][]string{
			"scanorama.s6.example.com": {hostIP},
			"scanorama.example.com":    {hostIP},
			"other.example.com":        {"203.0.113.7"},
			"dual.example.com":         {"2001:db8::1", hostIP},
		}}
	}
	cnames := fakeCNAMELookup{"scanorama.example.com": "scanorama.s6.example.com."}

	tests := map[string]struct {
		certs []*db.Certificate
		want  map[int][]string
	}{
		"direct names before aliases, the CN once": {
			certs: []*db.Certificate{
				certWith(443, "scanorama.example.com", "scanorama.example.com", "scanorama.s6.example.com"),
			},
			want: map[int][]string{443: {"scanorama.s6.example.com", "scanorama.example.com"}},
		},
		"a name resolving elsewhere or nowhere is left out": {
			certs: []*db.Certificate{certWith(443, "other.example.com", "missing.example.com")},
			want:  map[int][]string{443: {}},
		},
		"one of several addresses is enough": {
			certs: []*db.Certificate{certWith(8443, "dual.example.com")},
			want:  map[int][]string{8443: {"dual.example.com"}},
		},
		"case and trailing dot are normalized": {
			certs: []*db.Certificate{certWith(443, "Scanorama.S6.Example.COM.")},
			want:  map[int][]string{443: {"scanorama.s6.example.com"}},
		},
		"each certificate is recorded on its own port": {
			certs: []*db.Certificate{
				certWith(443, "scanorama.s6.example.com"),
				certWith(9443, "other.example.com"),
			},
			want: map[int][]string{443: {"scanorama.s6.example.com"}, 9443: {}},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			store := &fakeCertNameStore{certs: tc.certs}
			v := NewCertNameVerifier(store).WithLookups(lookups(), cnames)

			require.NoError(t, v.VerifyHost(context.Background(), uuid.New(), hostIP))

			assert.Equal(t, tc.want, store.set)
		})
	}
}

func TestCertNameVerifier_SkipsNamesThatAreNotHostNames(t *testing.T) {
	store := &fakeCertNameStore{certs: []*db.Certificate{
		certWith(443, "Plex Media Server", "*.example.com", "10.0.0.60", "", "a..b", "printer.local",
			"web.example.com"),
	}}
	hosts := &fakeHostLookup{addrs: map[string][]string{"web.example.com": {"10.0.0.60"}}}

	require.NoError(t, NewCertNameVerifier(store).WithLookups(hosts, fakeCNAMELookup{}).
		VerifyHost(context.Background(), uuid.New(), "10.0.0.60"))

	assert.Equal(t, []string{"web.example.com"}, hosts.queried, "only DNS host names are looked up")
	assert.Equal(t, map[int][]string{443: {"web.example.com"}}, store.set)
}

func TestCertNameVerifier_NoRecordsIsAnAnswer(t *testing.T) {
	store := &fakeCertNameStore{certs: []*db.Certificate{certWith(443, "gone.example.com")}}
	hosts := &fakeHostLookup{errs: map[string]error{
		"gone.example.com": &net.DNSError{Err: "no such host", Name: "gone.example.com", IsNotFound: true},
	}}

	require.NoError(t, NewCertNameVerifier(store).WithLookups(hosts, fakeCNAMELookup{}).
		VerifyHost(context.Background(), uuid.New(), "10.0.0.60"))

	assert.Equal(t, map[int][]string{443: {}}, store.set)
}

// /etc/hosts answers the scanner's own name with 127.0.1.1 before DNS is
// asked; that says nothing about the name in DNS, so the result is kept.
func TestCertNameVerifier_LoopbackOnlyAnswerKeepsEarlierResult(t *testing.T) {
	store := &fakeCertNameStore{certs: []*db.Certificate{
		certWith(443, "scanorama.s6.example.com"),
		certWith(8443, "web.example.com"),
	}}
	hosts := &fakeHostLookup{addrs: map[string][]string{
		"scanorama.s6.example.com": {"127.0.1.1"},
		"web.example.com":          {"127.0.0.1", "10.0.0.60"},
	}}

	require.NoError(t, NewCertNameVerifier(store).WithLookups(hosts, fakeCNAMELookup{}).
		VerifyHost(context.Background(), uuid.New(), "10.0.0.60"))

	assert.Equal(t, map[int][]string{8443: {"web.example.com"}}, store.set)
}

func TestCertNameIsLookupable(t *testing.T) {
	for name, want := range map[string]bool{
		"web.example.com": true, "Web.Example.COM.": true, "scanorama": true,
		"*.example.com": false, "10.0.0.60": false, "Plex Media Server": false, "printer.local": false,
		"host.corp.local": true, "": false,
	} {
		assert.Equal(t, want, CertNameIsLookupable(name), name)
	}
}

// A lookup that times out leaves the certificate's earlier result alone.
func TestCertNameVerifier_FailedLookupKeepsEarlierResult(t *testing.T) {
	store := &fakeCertNameStore{certs: []*db.Certificate{
		certWith(443, "web.example.com", "slow.example.com"),
		certWith(8443, "web.example.com"),
	}}
	hosts := &fakeHostLookup{
		addrs: map[string][]string{"web.example.com": {"10.0.0.60"}},
		errs:  map[string]error{"slow.example.com": &net.DNSError{Err: "i/o timeout", IsTimeout: true}},
	}

	require.NoError(t, NewCertNameVerifier(store).WithLookups(hosts, fakeCNAMELookup{}).
		VerifyHost(context.Background(), uuid.New(), "10.0.0.60"))

	assert.Equal(t, map[int][]string{8443: {"web.example.com"}}, store.set)
}

func TestCertNameVerifier_Errors(t *testing.T) {
	t.Run("invalid address", func(t *testing.T) {
		err := NewCertNameVerifier(&fakeCertNameStore{}).WithLookups(&fakeHostLookup{}, fakeCNAMELookup{}).
			VerifyHost(context.Background(), uuid.New(), "not-an-ip")
		require.Error(t, err)
	})
	t.Run("list error", func(t *testing.T) {
		boom := errors.New("boom")
		err := NewCertNameVerifier(&fakeCertNameStore{listErr: boom}).WithLookups(&fakeHostLookup{}, fakeCNAMELookup{}).
			VerifyHost(context.Background(), uuid.New(), "10.0.0.60")
		require.ErrorIs(t, err, boom)
	})
	t.Run("store error", func(t *testing.T) {
		boom := errors.New("boom")
		store := &fakeCertNameStore{certs: []*db.Certificate{certWith(443, "x.example.com")}, setErr: boom}
		err := NewCertNameVerifier(store).WithLookups(&fakeHostLookup{}, fakeCNAMELookup{}).
			VerifyHost(context.Background(), uuid.New(), "10.0.0.60")
		require.ErrorIs(t, err, boom)
	})
	t.Run("canceled context stores nothing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		store := &fakeCertNameStore{certs: []*db.Certificate{certWith(443, "x.example.com")}}
		err := NewCertNameVerifier(store).WithLookups(&fakeHostLookup{}, fakeCNAMELookup{}).
			VerifyHost(ctx, uuid.New(), "10.0.0.60")
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, store.set)
	})
}

func TestCertNamesSANFirst(t *testing.T) {
	cert := certWith(443, "legacy.example.com", "Node.Example.com.", "node.example.com")
	assert.Equal(t, []string{"node.example.com", "legacy.example.com"}, certNames(cert))
	cert.SubjectCN = nil
	assert.Equal(t, []string{"node.example.com"}, certNames(cert))
}
