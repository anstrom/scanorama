package scanning

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

type fakeDeviceTypeRefresher struct {
	called []uuid.UUID
	failOn uuid.UUID
}

func (f *fakeDeviceTypeRefresher) RefreshDeviceType(_ context.Context, id uuid.UUID) error {
	f.called = append(f.called, id)
	if id == f.failOn {
		return errors.New("db down")
	}
	return nil
}

func TestRefreshDeviceTypes_ContinuesPastFailures(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	repo := &fakeDeviceTypeRefresher{failOn: b}

	refreshDeviceTypes(context.Background(), repo, a, b, c)

	assert.Equal(t, []uuid.UUID{a, b, c}, repo.called, "one failure must not stop the rest")
}

func TestRefreshDeviceTypes_NoHosts(t *testing.T) {
	repo := &fakeDeviceTypeRefresher{}
	refreshDeviceTypes(context.Background(), repo)
	assert.Empty(t, repo.called)
}

func TestRefreshDeviceTypes_StopsWhenContextDone(t *testing.T) {
	repo := &fakeDeviceTypeRefresher{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	refreshDeviceTypes(ctx, repo, uuid.New(), uuid.New())

	assert.Empty(t, repo.called, "no host is classified after the deadline")
}
