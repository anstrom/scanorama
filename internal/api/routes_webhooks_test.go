package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/services"
)

// With a database, New wires one webhook service into the activity
// publisher: a host coming online reaches an endpoint subscribed to
// host.online through the webhook repository.
func TestNew_ActivityEventsReachWebhookSubscribers(t *testing.T) {
	received := make(chan map[string]any, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		assert.NoError(t, json.Unmarshal(raw, &body))
		received <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer endpoint.Close()

	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = mockDB.Close() })
	mock.MatchExpectationsInOrder(false)
	// New's startup queries (stale job recovery and the like) fail against
	// the mock; that is non-fatal and irrelevant here.
	now := time.Now()
	columns := []string{"id", "url", "secret", "events", "enabled", "created_at", "updated_at"}
	mock.ExpectQuery(`FROM webhook_endpoints\s+WHERE enabled = TRUE AND \$1 = ANY\(events\)`).
		WithArgs(services.EventHostOnline).
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(uuid.New(), endpoint.URL, "s3cret", "{host.online}", true, now, now))
	mock.ExpectExec(`INSERT INTO webhook_delivery_log`).WillReturnResult(sqlmock.NewResult(0, 1))

	srv, err := New(createTestConfig(), &db.DB{DB: sqlx.NewDb(mockDB, "sqlmock")})
	require.NoError(t, err)
	require.NotNil(t, srv.webhooks, "a server with a database delivers webhook events")

	srv.webhooks.Start()
	srv.activity.PublishHostStatusChange(db.HostStatusChange{
		HostID: uuid.NewString(), IPAddress: "10.0.0.7", OldStatus: "down", NewStatus: "up", ChangedAt: now,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.webhooks.Close(ctx)

	select {
	case body := <-received:
		assert.Equal(t, services.EventHostOnline, body["type"])
		assert.Equal(t, "10.0.0.7", body["payload"].(map[string]any)["ip_address"])
	default:
		t.Fatal("the subscribed endpoint received nothing")
	}
}

// Without a database there is no webhook delivery, and publishing activity
// events must not reach a nil service.
func TestNew_NoDatabaseLeavesWebhooksOff(t *testing.T) {
	srv, err := New(createTestConfig(), nil)
	require.NoError(t, err)
	assert.Nil(t, srv.webhooks)
	assert.Nil(t, srv.webhookPublisher(), "no typed nil handed to the activity publisher")
	assert.NotPanics(t, func() {
		srv.activity.PublishHostStatusChange(db.HostStatusChange{
			HostID: uuid.NewString(), OldStatus: "down", NewStatus: "up", ChangedAt: time.Now(),
		})
	})
}
