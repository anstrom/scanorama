package db

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestHostIdentificationValidation(t *testing.T) {
	zero, negative := int64(0), int64(-1)
	device := uuid.New()
	valid := HostIdentification{IdentityRevision: &zero,
		NewDeviceName: strings.Repeat("ø", 255), Reason: strings.Repeat("ø", 500)}
	require.NoError(t, valid.Validate())
	for _, change := range []func(*HostIdentification){
		func(h *HostIdentification) { h.IdentityRevision = nil },
		func(h *HostIdentification) { h.IdentityRevision = &negative },
		func(h *HostIdentification) { h.Reason = " " },
		func(h *HostIdentification) { h.Reason += "x" },
		func(h *HostIdentification) { h.NewDeviceName += "x" },
		func(h *HostIdentification) { h.NewDeviceName = " " },
		func(h *HostIdentification) { h.TargetDeviceID = &device },
		func(h *HostIdentification) { h.NewDeviceName = ""; h.TargetDeviceID = &uuid.Nil },
	} {
		bad := valid
		change(&bad)
		require.Error(t, bad.Validate())
	}
	valid.NewDeviceName = ""
	valid.TargetDeviceID = &device
	require.NoError(t, valid.Validate())
}
