package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestDiscoveryInventoryValidation(t *testing.T) {
	valid := DiscoveryInventoryReport{NetworkID: uuid.New(), RunID: uuid.New(), ObserverID: uuid.New(),
		ObserverName: "Office", ObservedAt: time.Now(), ObservedIP: "2001:db8::a"}
	for name, change := range map[string]func(*DiscoveryInventoryReport){
		"network":      func(r *DiscoveryInventoryReport) { r.NetworkID = uuid.Nil },
		"run":          func(r *DiscoveryInventoryReport) { r.RunID = uuid.Nil },
		"observer":     func(r *DiscoveryInventoryReport) { r.ObserverID = uuid.Nil },
		"missing name": func(r *DiscoveryInventoryReport) { r.ObserverName = " " },
		"bad name":     func(r *DiscoveryInventoryReport) { r.ObserverName = "A\x00B" },
		"time":         func(r *DiscoveryInventoryReport) { r.ObservedAt = time.Time{} },
		"address":      func(r *DiscoveryInventoryReport) { r.ObservedIP = "192.0.2.1/24" },
		"invalid MAC":  func(r *DiscoveryInventoryReport) { r.MAC = " " },
		"group MAC":    func(r *DiscoveryInventoryReport) { r.MAC = "01:02:03:04:05:06" },
	} {
		t.Run(name, func(t *testing.T) {
			r := valid
			change(&r)
			result, err := new(HostRepository).RecordDiscoveryInventory(t.Context(), r)
			require.True(t, apierrors.IsCode(err, apierrors.CodeValidation))
			require.Zero(t, result)
		})
	}
	valid.ObserverID = uuid.MustParse(serverObserverID)
	normalized, err := valid.observation()
	require.NoError(t, err)
	require.Equal(t, serverObserverName, normalized.ObserverName)
}
