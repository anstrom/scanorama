package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func TestCheckWebhookURLAddress(t *testing.T) {
	tests := []struct {
		url     string
		refused bool
	}{
		{"http://169.254.169.254/latest/meta-data", true},
		{"http://169.254.1.1:8080/hook", true},
		{"http://[fe80::1]/hook", true},
		{"http://[fe80::1%25eth0]/hook", true}, // zoned IPv6 link-local
		{"http://[::ffff:169.254.169.254]/hook", true},
		{"http://224.0.0.1/hook", true}, // link-local multicast
		{"http://127.0.0.1:9000/hook", false},
		{"http://[::1]/hook", false},
		{"http://10.0.0.5/hook", false},
		{"http://192.168.1.20/hook", false},
		{"https://hooks.example.com/x", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			err := CheckWebhookURLAddress(tt.url)
			if tt.refused {
				require.ErrorIs(t, err, ErrLinkLocalWebhookAddress)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// The delivery client refuses link-local addresses at connect time. The
// dialer's Control hook runs before connect, so no packet leaves the host.
func TestWebhookClient_RefusesLinkLocalAtDial(t *testing.T) {
	svc := NewWebhookService(&mockWebhookRepo{}, webhookDiscardLogger())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := svc.deliver(ctx, "http://169.254.169.254/latest/meta-data", "", []byte(`{}`))

	require.ErrorIs(t, err, ErrLinkLocalWebhookAddress)
}

func TestRefuseLinkLocalDial_ZonedAddress(t *testing.T) {
	// net.TCPAddr.String keeps the zone, so the hook sees fe80::1%lo0.
	err := refuseLinkLocalDial("tcp6", "[fe80::1%lo0]:8080", nil)
	require.ErrorIs(t, err, ErrLinkLocalWebhookAddress)
	assert.NoError(t, refuseLinkLocalDial("tcp", "127.0.0.1:8080", nil))
}

func TestRefuseLinkLocalProxy(t *testing.T) {
	proxyURL, _ := url.Parse("http://proxy.example:3128")
	proxy := refuseLinkLocalProxy(http.ProxyURL(proxyURL))

	req := httptest.NewRequest(http.MethodPost, "http://169.254.169.254/latest/meta-data", http.NoBody)
	_, err := proxy(req)
	require.ErrorIs(t, err, ErrLinkLocalWebhookAddress)

	req = httptest.NewRequest(http.MethodPost, "http://192.168.1.20/hook", http.NoBody)
	got, err := proxy(req)
	require.NoError(t, err)
	assert.Equal(t, proxyURL, got, "other targets still use the configured proxy")
}

func TestWebhookService_DeliverToEndpoint_DoesNotRetryLinkLocal(t *testing.T) {
	repo, logs := deliveryLogRepo()
	svc := NewWebhookService(repo, webhookDiscardLogger())
	delays := recordBackoff(svc)

	ep := &db.WebhookEndpoint{ID: uuid.New(), URL: "http://169.254.169.254/"}
	svc.deliverToEndpoint(context.Background(), ep, []byte(`{}`), EventScanCompleted)

	require.Len(t, logs(), 1)
	assert.Equal(t, 1, logs()[0].AttemptCount)
	assert.Empty(t, delays())
}

func TestWebhookClient_RefusesRedirectToLinkLocal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusTemporaryRedirect)
	}))
	defer ts.Close()
	svc := NewWebhookService(&mockWebhookRepo{}, webhookDiscardLogger())

	_, err := svc.deliver(context.Background(), ts.URL, "", []byte(`{}`))

	require.ErrorIs(t, err, ErrLinkLocalWebhookAddress)
}

func TestWebhookService_SendTestDelivery_LinkLocalIsDeliveryError(t *testing.T) {
	repo := &mockWebhookRepo{
		getWebhookFn: func(_ context.Context, id uuid.UUID) (*db.WebhookEndpoint, error) {
			// Stored before the URL check existed.
			return &db.WebhookEndpoint{ID: id, URL: "http://169.254.169.254/", Enabled: true}, nil
		},
	}
	svc := NewWebhookService(repo, webhookDiscardLogger())

	err := svc.SendTestDelivery(context.Background(), uuid.New())

	var deliveryErr *WebhookDeliveryError
	require.ErrorAs(t, err, &deliveryErr)
	assert.ErrorIs(t, err, ErrLinkLocalWebhookAddress)
}
