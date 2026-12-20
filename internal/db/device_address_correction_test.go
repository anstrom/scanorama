package db

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
)

func TestDeviceAddressCorrectionInput(t *testing.T) {
	source, target, assignment := uuid.New(), uuid.New(), uuid.New()
	input := DeviceAddressCorrection{IdentityRevision: new(int64),
		AssignmentID: assignment, NewDeviceName: "  Laptop ", Reason: "  Mixed up  "}
	normalized, err := input.normalize(source)
	require.NoError(t, err)
	assert.Equal(t, "Laptop", normalized.NewDeviceName)
	assert.Equal(t, "Mixed up", normalized.Reason)
	for name, edit := range map[string]func(*DeviceAddressCorrection){
		"no revision":    func(c *DeviceAddressCorrection) { c.IdentityRevision = nil },
		"no assignment":  func(c *DeviceAddressCorrection) { c.AssignmentID = uuid.Nil },
		"blank reason":   func(c *DeviceAddressCorrection) { c.Reason = " \t " },
		"long reason":    func(c *DeviceAddressCorrection) { c.Reason = strings.Repeat("a", 501) },
		"long name":      func(c *DeviceAddressCorrection) { c.NewDeviceName = strings.Repeat("a", 256) },
		"no destination": func(c *DeviceAddressCorrection) { c.NewDeviceName = " " },
		"both":           func(c *DeviceAddressCorrection) { c.TargetDeviceID = &target },
		"same":           func(c *DeviceAddressCorrection) { c.NewDeviceName = ""; c.TargetDeviceID = &source },
		"nil target":     func(c *DeviceAddressCorrection) { c.NewDeviceName = ""; c.TargetDeviceID = &uuid.Nil },
	} {
		t.Run(name, func(t *testing.T) {
			bad := input
			edit(&bad)
			_, err := bad.normalize(source)
			assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), "%v", err)
		})
	}
}
