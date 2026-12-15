package services

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/db"
)

// Supported event type constants for webhook subscriptions.
const (
	EventHostOnline         = "host.online"
	EventHostOffline        = "host.offline"
	EventScanStarted        = "scan.started"
	EventScanCompleted      = "scan.completed"
	EventDiscoveryCompleted = "discovery.completed"
	eventWebhookTest        = "webhook.test"
)

// AllowedWebhookEvents is the set of event types that endpoints may subscribe to.
var AllowedWebhookEvents = map[string]struct{}{
	EventHostOnline:         {},
	EventHostOffline:        {},
	EventScanStarted:        {},
	EventScanCompleted:      {},
	EventDiscoveryCompleted: {},
}

const (
	webhookSecretBytes   = 32
	webhookMaxRetries    = 3
	webhookFirstAttempt  = 1
	webhookClientTimeout = 10 * time.Second
	// webhookTestTimeout bounds a synchronous test delivery. It must stay below
	// the API server's write timeout (10s by default) so the 502 explaining a
	// hung endpoint can still be written back to the caller.
	webhookTestTimeout = 5 * time.Second
	webhookSigHeader   = "X-Scanorama-Signature"
	webhookSigPrefix   = "sha256="
)

// WebhookEvent represents a fired event to be delivered to subscribers.
type WebhookEvent struct {
	Type    string    `json:"type"`
	Payload any       `json:"payload"`
	FiredAt time.Time `json:"fired_at"`
}

// webhookRepository defines the data-access interface used by WebhookService.
//
//nolint:dupl // interface mirrors mock struct in tests by design
type webhookRepository interface {
	ListWebhooks(ctx context.Context) ([]*db.WebhookEndpoint, error)
	CreateWebhook(ctx context.Context, input db.CreateWebhookInput) (*db.WebhookEndpoint, error)
	GetWebhook(ctx context.Context, id uuid.UUID) (*db.WebhookEndpoint, error)
	UpdateWebhook(ctx context.Context, id uuid.UUID, input db.UpdateWebhookInput) (*db.WebhookEndpoint, error)
	DeleteWebhook(ctx context.Context, id uuid.UUID) error
	ListWebhooksByEvent(ctx context.Context, eventType string) ([]*db.WebhookEndpoint, error)
	CreateDeliveryLog(ctx context.Context, log db.WebhookDeliveryLog) error
	ListDeliveryLogs(ctx context.Context, endpointID uuid.UUID, limit int) ([]*db.WebhookDeliveryLog, error)
}

// WebhookService handles webhook management and event delivery.
type WebhookService struct {
	repo        webhookRepository
	client      *http.Client
	logger      *slog.Logger
	testTimeout time.Duration

	// Event delivery: see webhook_queue.go.
	delivery webhookDelivery
}

// NewWebhookService creates a new WebhookService with a 10-second HTTP timeout.
// Events passed to Publish are delivered once Start has been called.
func NewWebhookService(repo webhookRepository, logger *slog.Logger) *WebhookService {
	s := &WebhookService{
		repo:        repo,
		client:      &http.Client{Timeout: webhookClientTimeout},
		logger:      logger.With("service", "webhook"),
		testTimeout: webhookTestTimeout,
	}
	s.delivery.init()
	return s
}

// ListWebhooks returns all registered webhook endpoints.
func (s *WebhookService) ListWebhooks(ctx context.Context) ([]*db.WebhookEndpoint, error) {
	return s.repo.ListWebhooks(ctx)
}

// CreateWebhook registers a new webhook endpoint. When input.Secret is empty,
// a random 32-byte hex-encoded secret is generated automatically.
func (s *WebhookService) CreateWebhook(
	ctx context.Context, input db.CreateWebhookInput,
) (*db.WebhookEndpoint, error) {
	if input.Secret == "" {
		secret, err := generateSecret()
		if err != nil {
			return nil, fmt.Errorf("generate webhook secret: %w", err)
		}
		input.Secret = secret
	}
	return s.repo.CreateWebhook(ctx, input)
}

// GetWebhook returns a single webhook endpoint by ID.
func (s *WebhookService) GetWebhook(ctx context.Context, id uuid.UUID) (*db.WebhookEndpoint, error) {
	return s.repo.GetWebhook(ctx, id)
}

// UpdateWebhook applies partial updates to a webhook endpoint.
func (s *WebhookService) UpdateWebhook(
	ctx context.Context, id uuid.UUID, input db.UpdateWebhookInput,
) (*db.WebhookEndpoint, error) {
	return s.repo.UpdateWebhook(ctx, id, input)
}

// DeleteWebhook removes a webhook endpoint.
func (s *WebhookService) DeleteWebhook(ctx context.Context, id uuid.UUID) error {
	return s.repo.DeleteWebhook(ctx, id)
}

// WebhookDeliveryError reports that a delivery reached the transport stage and
// failed: the endpoint was unreachable, timed out, failed TLS, or answered with
// a non-2xx status. StatusCode is 0 when no HTTP response was received.
type WebhookDeliveryError struct {
	StatusCode int
	Err        error
}

func (e *WebhookDeliveryError) Error() string { return e.Err.Error() }

func (e *WebhookDeliveryError) Unwrap() error { return e.Err }

// SendTestDelivery fires a synchronous test event to the given endpoint.
// A failed delivery is returned as *WebhookDeliveryError; any other error
// (endpoint lookup, marshaling) is returned as-is.
func (s *WebhookService) SendTestDelivery(ctx context.Context, id uuid.UUID) error {
	ep, err := s.repo.GetWebhook(ctx, id)
	if err != nil {
		return fmt.Errorf("get webhook for test: %w", err)
	}

	event := WebhookEvent{
		Type:    eventWebhookTest,
		Payload: map[string]string{"message": "This is a test delivery from Scanorama."},
		FiredAt: time.Now().UTC(),
	}

	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal test event: %w", err)
	}

	deliverCtx, cancel := context.WithTimeout(ctx, s.testTimeout)
	code, deliveryErr := s.deliver(deliverCtx, ep.URL, ep.Secret, payload)
	cancel()
	now := time.Now().UTC()

	log := db.WebhookDeliveryLog{
		EndpointID:   id,
		EventType:    eventWebhookTest,
		Payload:      payload,
		AttemptCount: webhookFirstAttempt,
		CreatedAt:    now,
	}
	if code != 0 {
		log.StatusCode = &code // also kept for non-2xx answers
	}
	if deliveryErr != nil {
		errMsg := deliveryErr.Error()
		log.LastError = &errMsg
	} else {
		log.DeliveredAt = &now
	}
	_ = s.repo.CreateDeliveryLog(ctx, log)

	if deliveryErr != nil {
		return &WebhookDeliveryError{StatusCode: code, Err: deliveryErr}
	}
	return nil
}

// ListDeliveryLogs returns delivery logs for a webhook endpoint.
func (s *WebhookService) ListDeliveryLogs(
	ctx context.Context, endpointID uuid.UUID, limit int,
) ([]*db.WebhookDeliveryLog, error) {
	return s.repo.ListDeliveryLogs(ctx, endpointID, limit)
}

// DeliverToURL delivers a webhook event directly to a single URL, bypassing
// the subscriber registry. Used for targeted alert rule delivery where the
// destination is specified on the rule itself rather than the endpoint list.
// The POST is signed with an empty secret (no HMAC validation on the receiver
// side). DeliverToURL is synchronous; callers are responsible for goroutine
// dispatch if needed.
func (s *WebhookService) DeliverToURL(ctx context.Context, url string, event WebhookEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal alert event: %w", err)
	}
	_, err = s.deliver(ctx, url, "", payload)
	return err
}

// deliverToEndpoint delivers a payload to one endpoint with retry logic and
// records the result in the delivery log. All attempts share one
// webhookClientTimeout and stop early when ctx ends.
func (s *WebhookService) deliverToEndpoint(
	ctx context.Context, ep *db.WebhookEndpoint, payload []byte, eventType string,
) {
	ctx, cancel := context.WithTimeout(ctx, webhookClientTimeout)
	defer cancel()

	var (
		lastCode  *int
		lastErr   *string
		delivered *time.Time
		attempts  int
	)

	for {
		attempts++
		code, err := s.deliver(ctx, ep.URL, ep.Secret, payload)
		if code != 0 {
			lastCode = &code
		}
		if err == nil {
			now := time.Now().UTC()
			delivered = &now
			lastErr = nil
			break
		}
		msg := err.Error()
		lastErr = &msg
		s.logger.Warn("webhook delivery attempt failed",
			"endpoint_id", ep.ID,
			"url", ep.URL,
			"attempt", attempts,
			"error", err,
		)
		if attempts >= webhookMaxRetries || ctx.Err() != nil {
			break
		}
	}

	log := db.WebhookDeliveryLog{
		EndpointID:   ep.ID,
		EventType:    eventType,
		Payload:      payload,
		StatusCode:   lastCode,
		AttemptCount: attempts,
		LastError:    lastErr,
		DeliveredAt:  delivered,
	}

	logCtx, logCancel := context.WithTimeout(context.Background(), webhookClientTimeout)
	defer logCancel()
	if err := s.repo.CreateDeliveryLog(logCtx, log); err != nil {
		s.logger.Error("failed to record webhook delivery log",
			"endpoint_id", ep.ID,
			"error", err,
		)
	}
}

// deliver sends a single HTTP POST with HMAC-SHA256 signature to url.
// Returns the status code and an error when the status is non-2xx.
func (s *WebhookService) deliver(ctx context.Context, url, secret string, payload []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(webhookSigHeader, webhookSigPrefix+computeHMAC(secret, payload))

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("http post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return resp.StatusCode, fmt.Errorf("non-2xx response: %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// computeHMAC returns the hex-encoded HMAC-SHA256 of payload using secret.
func computeHMAC(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// generateSecret returns a random 32-byte hex-encoded secret string.
func generateSecret() (string, error) {
	b := make([]byte, webhookSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
