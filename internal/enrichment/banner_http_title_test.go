//go:build !race

package enrichment

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// ── HTTP title ───────────────────────────────────────────────────────────────

// grabHTTPBanner runs grabZGrabHTTP against addr and returns the raw_banner and
// http_title values passed to the port_banners upsert.
func grabHTTPBanner(t *testing.T, addr string) (raw, title *argRecorder) {
	t.Helper()
	host, port := splitAddr(t, addr)
	database, mock := newBannerMockDB(t)
	g := NewBannerGrabber(db.NewBannerRepository(database), newTestLogger(), "")

	raw, title = &argRecorder{}, &argRecorder{}
	anyArg := sqlmock.AnyArg()
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			anyArg, anyArg, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			anyArg, anyArg, anyArg, raw, anyArg, false, anyArg,
			anyArg, anyArg, anyArg, title, nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	target := BannerTarget{HostID: uuid.New(), IP: host, Ports: []PortInfo{{Number: port, Service: "http"}}}
	require.NoError(t, g.grabZGrabHTTP(context.Background(), target, port))
	require.NoError(t, mock.ExpectationsWereMet())
	return raw, title
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

func TestGrabZGrabHTTP_StoresTitle(t *testing.T) {
	addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title> RouterOS\n v7 </title></head><body>hi</body></html>"))
	})
	raw, title := grabHTTPBanner(t, addr)
	assert.Equal(t, "RouterOS v7", title.String())
	assert.Equal(t, "HTTP 200 http - RouterOS v7", raw.String())
}

// zgrab2 can discard the output of Go's global logger, which the scheduler and
// every slog.Default() component write through. A grab must not do that.
func TestGrabZGrabHTTP_KeepsGlobalLogger(t *testing.T) {
	buf := captureGlobalLog(t)
	addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<title>any</title>"))
	})

	grabHTTPBanner(t, addr)

	assert.Same(t, buf, log.Writer())
	slog.Default().Warn("logged after the grab")
	assert.Contains(t, buf.String(), "logged after the grab")
}

func TestGrabZGrabHTTP_NoTitle(t *testing.T) {
	addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body>no title here</body></html>"))
	})
	raw, title := grabHTTPBanner(t, addr)
	assert.True(t, title.IsNull())
	assert.Equal(t, "HTTP 200 http", raw.String())
}

func TestGrabZGrabHTTP_ErrorPageTitleIgnored(t *testing.T) {
	addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<title>404 Not Found</title>"))
	})
	raw, title := grabHTTPBanner(t, addr)
	assert.True(t, title.IsNull())
	assert.Equal(t, "HTTP 404 http", raw.String())
}

func TestGrabZGrabHTTP_AuthPageTitleKept(t *testing.T) {
	addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("<title>Printer Admin</title>"))
	})
	_, title := grabHTTPBanner(t, addr)
	assert.Equal(t, "Printer Admin", title.String())
}

func TestGrabZGrabHTTP_TitleAfterSameHostRedirect(t *testing.T) {
	addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("<title>Login - Hue Bridge</title>"))
	})
	raw, title := grabHTTPBanner(t, addr)
	assert.Equal(t, "Login - Hue Bridge", title.String())
	assert.Equal(t, "HTTP 200 http - Login - Hue Bridge", raw.String())
}

func TestGrabZGrabHTTP_RedirectOffHostNotFollowedNoTitle(t *testing.T) {
	var offHostHits int
	var mu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		offHostHits++
		mu.Unlock()
		_, _ = w.Write([]byte("<title>Elsewhere</title>"))
	}))
	t.Cleanup(other.Close)
	// 127.0.0.2 is a different IP from the scanned 127.0.0.1.
	otherURL := strings.Replace(other.URL, "127.0.0.1", "127.0.0.2", 1)

	addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Location", otherURL)
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("<title>Redirecting</title>"))
	})
	raw, title := grabHTTPBanner(t, addr)
	assert.True(t, title.IsNull(), "a 302 body is not a page title")
	assert.Equal(t, "HTTP 302 http", raw.String())
	mu.Lock()
	defer mu.Unlock()
	assert.Zero(t, offHostHits, "the off-host redirect target must not be contacted")
}

func TestGrabZGrabHTTP_LargeBody(t *testing.T) {
	const bodySize = 5 << 20
	pad := strings.Repeat("a", 1024)
	t.Run("title first", func(t *testing.T) {
		addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<title>Big page</title>"))
			for i := 0; i < bodySize/len(pad); i++ {
				if _, err := w.Write([]byte(pad)); err != nil {
					return
				}
			}
		})
		start := time.Now()
		_, title := grabHTTPBanner(t, addr)
		assert.Equal(t, "Big page", title.String())
		assert.Less(t, time.Since(start), 5*time.Second)
	})
	t.Run("title beyond the scan bound", func(t *testing.T) {
		addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			for i := 0; i < 2*httpTitleScanBytes/len(pad); i++ {
				if _, err := w.Write([]byte(pad)); err != nil {
					return
				}
			}
			_, _ = w.Write([]byte("<title>Too late</title>"))
		})
		_, title := grabHTTPBanner(t, addr)
		assert.True(t, title.IsNull())
	})
}

func TestGrabZGrabHTTP_TitleCharsets(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        []byte
		want        string
	}{
		{"header latin-1", "text/html; charset=iso-8859-1", []byte("<title>Caf\xe9 Router</title>"), "Café Router"},
		{"header utf-8", "text/html; charset=utf-8", []byte("<title>Café Router</title>"), "Café Router"},
		{"meta windows-1252", "text/html",
			[]byte(`<meta charset="windows-1252"><title>Caf` + "\xe9" + `</title>`), "Café"},
		{"header shift_jis", "text/html; charset=shift_jis",
			[]byte("<title>\x83\x65\x83\x58\x83\x67</title>"), "テスト"},
		{"header utf-16le", "text/html; charset=utf-16le",
			utf16le("<title>Wide</title>"), "Wide"},
		{"declared utf-8 but invalid bytes", "text/html; charset=utf-8",
			[]byte("<title>bad \xff bytes</title>"), "bad bytes"},
		{"nul bytes", "text/html", []byte("<title>a\x00b</title>"), "ab"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				_, _ = w.Write(tt.body)
			})
			_, title := grabHTTPBanner(t, addr)
			assert.Equal(t, tt.want, title.String())
		})
	}
}

func utf16le(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func TestGrabZGrabHTTPS_StoresTitle(t *testing.T) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	addr := startTLSServerWith(t, selfSignedCert(t, &k.PublicKey, k), tls.VersionTLS12, tls.VersionTLS13)
	host, port := splitAddr(t, addr)

	database, mock := newBannerMockDB(t)
	g := NewBannerGrabber(db.NewBannerRepository(database), newTestLogger(), "")
	raw, title := &argRecorder{}, &argRecorder{}
	anyArg := sqlmock.AnyArg()
	mock.ExpectExec("INSERT INTO certificates").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO port_banners").
		WithArgs(
			anyArg, anyArg, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), // the read
			anyArg, anyArg, anyArg, raw, anyArg, false, anyArg,
			anyArg, anyArg, anyArg, title, nil, sqlmock.AnyArg(), sqlmock.AnyArg(), false,
		).
		WillReturnResult(sqlmock.NewResult(1, 1))

	target := BannerTarget{HostID: uuid.New(), IP: host, Ports: []PortInfo{{Number: port}}}
	require.NoError(t, g.grabZGrabHTTPS(context.Background(), target, port))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, "TLS page", title.String())
	assert.Equal(t, fmt.Sprintf("HTTP 200 https - %s", "TLS page"), raw.String())
}
