//go:build integration

package db

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestCreateAlertRuleMissingTarget(t *testing.T) {
	repo := NewAlertRepository(connectTestDB(t))
	id := uuid.New()
	for target, input := range map[string]CreateAlertRuleInput{"host": {HostID: &id}, "group": {GroupID: &id}} {
		t.Run(target, func(t *testing.T) {
			input.Trigger = "online"
			input.ChannelURL = "https://example.com/hook"
			_, err := repo.CreateAlertRule(t.Context(), input)
			require.True(t, errors.IsNotFound(err), "%v", err)
			require.EqualError(t, err, "[NOT_FOUND] "+target+" not found")
		})
	}
}
