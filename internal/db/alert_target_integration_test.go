//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestCreateAlertRuleMissingHost(t *testing.T) {
	repo := NewAlertRepository(connectTestDB(t))
	id := uuid.New()
	_, err := repo.CreateAlertRule(t.Context(), CreateAlertRuleInput{
		HostID: &id, Trigger: "online", ChannelURL: "https://example.com/hook",
	})
	require.True(t, errors.IsNotFound(err), "%v", err)
	require.EqualError(t, err, "[NOT_FOUND] host not found")
}
