// Package enrichment — pure unit tests for zgrab2 banner/TLS response parsing
// and storage. These do not open zgrab2 network connections and run under -race.
package enrichment

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"net/http"
	"net/url"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	zcrypto_tls "github.com/zmap/zcrypto/tls"
	zgrabhttp_lib "github.com/zmap/zgrab2/lib/http"
	zgrabhttp "github.com/zmap/zgrab2/modules/http"

	"github.com/anstrom/scanorama/internal/db"
)

// TestStoreZGrabHTTPBanner_NilResponse verifies that storeZGrabHTTPBanner
// returns immediately without a DB call when the response is nil.
func TestStoreZGrabHTTPBanner_NilResponse(t *testing.T) {
	t.Parallel()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	results := &zgrabhttp.Results{Response: nil}
	g.storeZGrabHTTPBanner(context.Background(), BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}, 443, results)

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreZGrabHTTPBanner_HTTP200 verifies that a plain-HTTP 200 response
// stores service="http" and http_status_code=200.
func TestStoreZGrabHTTPBanner_HTTP200(t *testing.T) {
	t.Parallel()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	svc := "http"
	sc := int16(200)
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			sqlmock.AnyArg(), 80, "tcp", sqlmock.AnyArg(), &svc, false, (*string)(nil),
			&sc, (*string)(nil), sqlmock.AnyArg(), sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).WillReturnResult(sqlmock.NewResult(1, 1))

	resp := &zgrabhttp_lib.Response{
		StatusCode: 200,
		Header:     zgrabhttp_lib.Header{},
	}
	results := &zgrabhttp.Results{Response: resp}
	g.storeZGrabHTTPBanner(context.Background(), BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}, 80, results)

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreZGrabHTTPBanner_UnfollowedRedirect verifies that when the stored
// response is a redirect that wasn't followed, http_redirect holds where the
// Location header points, not the URL that sent the redirect.
func TestStoreZGrabHTTPBanner_UnfollowedRedirect(t *testing.T) {
	t.Parallel()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	svc := "http"
	sc := int16(http.StatusFound)
	redirect := "https://router.local/login"
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			sqlmock.AnyArg(), 80, "tcp", sqlmock.AnyArg(), &svc, false, (*string)(nil),
			&sc, &redirect, sqlmock.AnyArg(), sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).WillReturnResult(sqlmock.NewResult(1, 1))

	reqURL, err := url.Parse("http://10.0.0.5:80/")
	require.NoError(t, err)
	resp := &zgrabhttp_lib.Response{
		StatusCode: http.StatusFound,
		Header:     zgrabhttp_lib.Header{"Location": []string{"https://router.local/login"}},
		Request:    &zgrabhttp_lib.Request{URL: reqURL},
	}
	results := &zgrabhttp.Results{RedirectResponseChain: []*zgrabhttp_lib.Response{resp}}
	keepLastRedirectResponse(results)
	g.storeZGrabHTTPBanner(context.Background(), BannerTarget{HostID: uuid.New(), IP: "10.0.0.5"}, 80, results)

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestRedirectTarget_RelativeLocation verifies a relative Location header is
// resolved against the request URL.
func TestRedirectTarget_RelativeLocation(t *testing.T) {
	t.Parallel()
	reqURL, err := url.Parse("http://10.0.0.5:8080/admin/")
	require.NoError(t, err)
	resp := &zgrabhttp_lib.Response{
		StatusCode: http.StatusMovedPermanently,
		Header:     zgrabhttp_lib.Header{"Location": []string{"login"}},
		Request:    &zgrabhttp_lib.Request{URL: reqURL},
	}
	require.Equal(t, "http://10.0.0.5:8080/admin/login", redirectTarget(resp))
}

// TestRedirectTarget_FinalResponse verifies a non-redirect response yields the
// URL of its own request, ignoring any Location header.
func TestRedirectTarget_FinalResponse(t *testing.T) {
	t.Parallel()
	reqURL, err := url.Parse("https://10.0.0.5/home")
	require.NoError(t, err)
	resp := &zgrabhttp_lib.Response{
		StatusCode: http.StatusOK,
		Header:     zgrabhttp_lib.Header{"Location": []string{"/elsewhere"}},
		Request:    &zgrabhttp_lib.Request{URL: reqURL},
	}
	require.Equal(t, "https://10.0.0.5/home", redirectTarget(resp))
}

// TestStoreZGrabHTTPBanner_HTTPS verifies that service="https" is stored when
// resp.TLS is non-nil (HTTPS connection detected).
func TestStoreZGrabHTTPBanner_HTTPS(t *testing.T) {
	t.Parallel()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	svc := "https"
	sc := int16(200)
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			sqlmock.AnyArg(), 443, "tcp", sqlmock.AnyArg(), &svc, false, (*string)(nil),
			&sc, (*string)(nil), sqlmock.AnyArg(), sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).WillReturnResult(sqlmock.NewResult(1, 1))

	resp := &zgrabhttp_lib.Response{
		StatusCode: 200,
		Header:     zgrabhttp_lib.Header{},
		TLS:        &zcrypto_tls.ConnectionState{},
	}
	results := &zgrabhttp.Results{Response: resp}

	target := BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}
	g.storeZGrabHTTPBanner(context.Background(), target, 443, results)

	require.NoError(t, mock.ExpectationsWereMet())
}

// TestStoreZGrabHTTPBanner_ServerHeader verifies that the Server response
// header is stored as the banner Version field.
func TestStoreZGrabHTTPBanner_ServerHeader(t *testing.T) {
	t.Parallel()
	database, mock := newBannerMockDB(t)
	repo := db.NewBannerRepository(database)
	g := NewBannerGrabber(repo, newTestLogger(), "")

	svc := "http"
	sc := int16(200)
	ver := "nginx/1.24.0"
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			sqlmock.AnyArg(), 80, "tcp", sqlmock.AnyArg(), &svc, false, &ver,
			&sc, (*string)(nil), sqlmock.AnyArg(), sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).WillReturnResult(sqlmock.NewResult(1, 1))

	hdr := zgrabhttp_lib.Header{}
	hdr.Set("Server", "nginx/1.24.0")
	resp := &zgrabhttp_lib.Response{
		StatusCode: 200,
		Header:     hdr,
	}
	results := &zgrabhttp.Results{Response: resp}

	target := BannerTarget{HostID: uuid.New(), IP: "127.0.0.1"}
	g.storeZGrabHTTPBanner(context.Background(), target, 80, results)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestZgrabTLSVersion(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "", zgrabTLSVersion(nil))
	assert.Equal(t, "", zgrabTLSVersion(&zcrypto_tls.ServerHello{}))
	hello := func(v uint16) *zcrypto_tls.ServerHello {
		return &zcrypto_tls.ServerHello{Version: zcrypto_tls.TLSVersion(v)}
	}
	assert.Equal(t, "TLS 1.2", zgrabTLSVersion(hello(tls.VersionTLS12)))
	// TLS 1.3 ServerHello: legacy version 1.2, real version in supported_versions.
	assert.Equal(t, "TLS 1.3", zgrabTLSVersion(&zcrypto_tls.ServerHello{
		Version: zcrypto_tls.TLSVersion(tls.VersionTLS12),
		SupportedVersions: &zcrypto_tls.SupportedVersionsExt{
			SelectedVersion: zcrypto_tls.TLSVersion(tls.VersionTLS13),
		},
	}))
	assert.Equal(t, "TLS 1.0", zgrabTLSVersion(hello(tls.VersionTLS10)))
}

func TestKeyTypeFromPublicKey_Formats(t *testing.T) {
	t.Parallel()
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p521, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	require.NoError(t, err)
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	assert.Equal(t, "RSA-2048", keyTypeFromPublicKey(&rsa2048.PublicKey))
	assert.Equal(t, "ECDSA P-521", keyTypeFromPublicKey(&p521.PublicKey))
	assert.Equal(t, "Ed25519", keyTypeFromPublicKey(edPub))
	assert.Equal(t, "ECDSA", keyTypeFromPublicKey(&ecdsa.PublicKey{}))
	assert.Equal(t, "", keyTypeFromPublicKey(nil))
}

// Evidence of an endpoint ends where a redirect leaves it, even if a later one
// comes back.
func TestOwnResponses(t *testing.T) {
	results := func(urls ...string) *zgrabhttp.Results {
		out := &zgrabhttp.Results{}
		for _, raw := range urls {
			u, err := url.Parse(raw)
			require.NoError(t, err)
			out.Response = &zgrabhttp_lib.Response{Request: &zgrabhttp_lib.Request{URL: u}}
			out.RedirectResponseChain = append(out.RedirectResponseChain, out.Response)
		}
		out.RedirectResponseChain = out.RedirectResponseChain[:len(urls)-1]
		return out
	}
	for name, tc := range map[string]struct {
		ip   string
		port int
		urls []string
		want string
	}{
		"no redirect": {"192.0.2.1", 80, []string{"http://192.0.2.1/"}, "http://192.0.2.1/"},
		"same endpoint": {"192.0.2.1", 80,
			[]string{"http://192.0.2.1/", "http://192.0.2.1:80/a"}, "http://192.0.2.1:80/a"},
		"IPv6": {"2001:db8::1", 443,
			[]string{"https://[2001:db8::1]/", "https://[2001:db8:0::1]:443/a"}, "https://[2001:db8:0::1]:443/a"},
		"default port":     {"192.0.2.1", 80, []string{"http://192.0.2.1/", "https://192.0.2.1/"}, "http://192.0.2.1/"},
		"another address":  {"192.0.2.1", 80, []string{"http://192.0.2.1/", "http://192.0.2.2/"}, "http://192.0.2.1/"},
		"another hostname": {"192.0.2.1", 80, []string{"http://192.0.2.1/", "http://nas.test/"}, "http://192.0.2.1/"},
		"later in the chain": {"192.0.2.1", 80,
			[]string{"http://192.0.2.1/", "http://192.0.2.1/a", "http://192.0.2.1:81/b"}, "http://192.0.2.1/a"},
		"away and back": {"192.0.2.1", 80,
			[]string{"http://192.0.2.1/", "http://192.0.2.1:81/", "http://192.0.2.1/b"}, "http://192.0.2.1/"},
	} {
		t.Run(name, func(t *testing.T) {
			got := ownResponses(results(tc.urls...), tc.ip, tc.port)
			assert.Equal(t, tc.want, got.Response.Request.URL.String())
			for _, resp := range got.RedirectResponseChain {
				assert.True(t, sentBy(resp, tc.ip, tc.port))
			}
		})
	}
}
