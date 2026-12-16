package services

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestValidateTargetAddressCount(t *testing.T) {
	tests := []struct {
		name    string
		targets []string
		wantErr string
	}{
		{"IPv4 below the limit", []string{"10.0.0.0/17"}, ""},
		{"IPv4 at the limit", []string{"10.0.0.0/16"}, ""},
		{"IPv4 above the limit", []string{"10.0.0.0/15"}, "too large"},
		{"IPv4 whole internet", []string{"0.0.0.0/0"}, "too large"},
		{"IPv4 /8", []string{"10.0.0.0/8"}, "too large"},
		{"IPv6 below the limit", []string{"fd00::/113"}, ""},
		{"IPv6 at the limit", []string{"fd00::/112"}, ""},
		{"IPv6 above the limit", []string{"fd00::/111"}, "too large"},
		{"IPv6 /64", []string{"fd00::/64"}, "too large"},
		{"plain addresses and hostnames count one each", []string{"10.0.0.1", "fd00::1", "host.example"}, ""},
		{"two halves of a /16 fit", []string{"10.0.0.0/17", "10.0.128.0/17"}, ""},
		{"a /16 plus one address is too many", []string{"10.0.0.0/16", "10.1.0.1"}, "in total"},
		{"two /16s are too many", []string{"10.0.0.0/16", "10.1.0.0/16"}, "in total"},
		{"IPv4 and IPv6 ranges add up", []string{"10.0.0.0/17", "fd00::/113", "fd00:1::/113"}, "in total"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateTargetAddressCount(tt.targets)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestValidateTargetAddressCount_NamesTheTarget(t *testing.T) {
	err := ValidateTargetAddressCount([]string{"10.0.0.1", "0.0.0.0/0"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `target 2: "0.0.0.0/0"`)
	assert.Contains(t, err.Error(), fmt.Sprintf("max %d addresses", MaxScanAddresses))
}

func TestValidateTargetAddressCount_ManySmallTargets(t *testing.T) {
	// MaxTargetCount /24s cover 25,600 addresses: within the limit.
	targets := make([]string, 0, MaxTargetCount)
	for i := range MaxTargetCount {
		targets = append(targets, fmt.Sprintf("10.%d.0.0/24", i))
	}
	assert.NoError(t, ValidateTargetAddressCount(targets))
}

func TestValidateScanInput_RejectsOversizedTarget(t *testing.T) {
	for _, target := range []string{"0.0.0.0/0", "10.0.0.0/8", "fd00::/64"} {
		t.Run(target, func(t *testing.T) {
			in := validCreateInput()
			in.Targets = []string{target}
			err := validateScanInput(in)
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation))
			assert.Contains(t, err.Error(), "too large")
		})
	}
}

func TestValidateScanInput_RejectsTargetsOverTotal(t *testing.T) {
	in := validCreateInput()
	in.Targets = []string{"10.0.0.0/16", "10.1.0.0/16"}
	err := validateScanInput(in)
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
	assert.Contains(t, err.Error(), "in total")
}
