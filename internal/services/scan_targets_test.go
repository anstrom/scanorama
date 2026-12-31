package services

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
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
		{"octet range below the limit", []string{"192.0.2.10-20"}, ""},
		{"octet range at the limit", []string{"10.0.0-255.0-255"}, ""},
		{"octet range just above the limit", []string{"10.0-1.0-255.0-255"}, "too large"},
		{"octet range like a /8", []string{"10.0-255.0-255.0-255"}, "too large"},
		{"octet range like the whole internet", []string{"0-255.0-255.0-255.0-255"}, "too large"},
		{"octet ranges add up", []string{"10.0.0-255.0-255", "192.0.2.1-1"}, "in total"},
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

func TestOctetRangeSize(t *testing.T) {
	tests := []struct {
		target string
		size   int
		ok     bool
	}{
		{"192.0.2.10-20", 11, true},
		{"192.0.2.7-7", 1, true},
		{"10.0-3.0.1-254", 4 * 254, true},
		{"0-255.0-255.0-255.0-255", 1 << 32, true},
		{"192.0.2.20-10", 0, false},
		{"192.0.2.0-256", 0, false},
		{"192.0.2.01-10", 10, true},
		{"192.0.2.010", 1, true}, // decimal, not octal
		{"192.0.2.001-0300", 0, false},
		{"192.0.2.+1-10", 0, false},
		{"192.0.2.1-", 0, false},
		{"192.0.2.-9", 0, false},
		{"192.0.2.1-2-3", 0, false},
		{"192.0.1-2", 0, false},
		{"192.0.2.1-2.3", 0, false},
		{"host.example", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			size := db.OctetRangeSize(tt.target)
			assert.Equal(t, tt.ok, size > 0)
			assert.Equal(t, tt.size, size)
		})
	}
}

func TestIsValidScanTarget_NumericLabels(t *testing.T) {
	tests := []struct {
		target string
		want   bool
	}{
		{"192.0.2.10-20", true},
		{"192.0.2.01-10", true},
		{"192.000.002.001", true},
		{"10-20.lan", true},
		{"1.2.3.example", true},
		{"192-0-2-1.example", true},
		{"192.0.2.0-300", false},
		{"192.0.2.20-10", false},
		{"192.0.2.256", false},
		{"10.0-255.0-255.0-255.", false},
		{"10.0-255.0-255", false},
		{"1234", false},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			assert.Equal(t, tt.want, IsValidScanTarget(tt.target))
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
	for _, target := range []string{"0.0.0.0/0", "10.0.0.0/8", "10.0-255.0-255.0-255"} {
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

func TestScanService_UpdateScan_Validation(t *testing.T) {
	str := func(s string) *string { return &s }
	tests := []struct {
		name    string
		input   db.UpdateScanInput
		wantErr string
	}{
		{"oversized IPv6", db.UpdateScanInput{Targets: []string{"192.0.2.1", "2001:db8::/64"}},
			"too large"},
		{"ports with nmap flag", db.UpdateScanInput{Ports: str("22 --script=x")}, "whitespace"},
		{"ports out of range", db.UpdateScanInput{Ports: str("0-99999")}, "between 1 and 65535"},
		{"unknown scan type", db.UpdateScanInput{ScanType: str("stealth")}, "invalid scan type"},
		{"empty name", db.UpdateScanInput{Name: str("")}, "name is required"},
		{"name too long", db.UpdateScanInput{Name: str(strings.Repeat("a", MaxScanNameLength+1))}, "too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &mockScanRepo{
				updateScan: func(context.Context, uuid.UUID, db.UpdateScanInput) (*db.Scan, error) {
					t.Fatal("repository must not be called with invalid input")
					return nil, nil
				},
			}
			_, err := newTestScanService(repo).UpdateScan(context.Background(), uuid.New(), tt.input)
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation))
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestScanService_UpdateScan_ValidInputReachesRepo(t *testing.T) {
	ports, scanType := "T:22,U:53", "syn"
	want := &db.Scan{ID: uuid.New()}
	called := false
	repo := &mockScanRepo{
		updateScan: func(_ context.Context, _ uuid.UUID, in db.UpdateScanInput) (*db.Scan, error) {
			called = true
			assert.Equal(t, ports, *in.Ports)
			return want, nil
		},
	}
	got, err := newTestScanService(repo).UpdateScan(context.Background(), want.ID,
		db.UpdateScanInput{Ports: &ports, ScanType: &scanType})
	require.NoError(t, err)
	assert.True(t, called)
	assert.Equal(t, want, got)
}

func TestCanonicalTargets(t *testing.T) {
	targets := []string{
		"192.0.2.001", "192.000.002.01-010", "192.0.2.000-255", "192.0.2.100", "10.0-3.0.1-254",
		"host-007.example", "192.0.2.0/24", "2001:db8::01",
	}
	want := []string{
		"192.0.2.1", "192.0.2.1-10", "192.0.2.0-255", "192.0.2.100", "10.0-3.0.1-254",
		"host-007.example", "192.0.2.0/24", "2001:db8::01",
	}
	assert.Equal(t, want, CanonicalTargets(targets))
	assert.Equal(t, "192.0.2.001", targets[0], "the caller's list stays as it is")
}

// The slow-host lookup, the exclusions and the stored scan must all see the
// address, not a name.
func TestScanService_CreateScan_PaddedTarget(t *testing.T) {
	var stored, looked, excluded []string
	repo := &mockScanRepo{
		createScan: func(_ context.Context, input db.CreateScanInput) (*db.Scan, error) {
			stored = input.Targets
			return &db.Scan{}, nil
		},
	}
	svc := newTestScanService(repo)
	svc.slowTargetIPs = func(_ context.Context, targets []string) ([]string, error) {
		looked = targets
		return nil, nil
	}
	svc.exclusionsFn = func(_ context.Context, targets []string) (db.ExclusionList, error) {
		excluded = targets
		return db.ParseExclusionList([]string{"192.0.2.1/32"}), nil
	}
	input := db.CreateScanInput{Name: "n", ScanType: "connect", Ports: "22", ExcludeSlow: true}

	input.Targets = []string{"192.0.2.001"}
	_, err := svc.CreateScan(context.Background(), input)
	require.ErrorContains(t, err, "every target is covered by a network exclusion")

	input.Targets = []string{"192.0.2.01-10"}
	_, err = svc.CreateScan(context.Background(), input)
	require.NoError(t, err)
	want := []string{"192.0.2.1-10"}
	assert.Equal(t, want, stored)
	assert.Equal(t, want, looked)
	assert.Equal(t, want, excluded)
}

func TestUpdateScanRejectsMergedUDPOnlyConnect(t *testing.T) {
	connect, udp := "connect", "U:161"
	for _, input := range []db.UpdateScanInput{{ScanType: &connect}, {Ports: &udp}, {ScanType: &connect, Ports: &udp}} {
		repo := &mockScanRepo{
			getScan: func(context.Context, uuid.UUID) (*db.Scan, error) {
				return &db.Scan{ScanType: connect, Ports: udp}, nil
			},
			updateScan: func(context.Context, uuid.UUID, db.UpdateScanInput) (*db.Scan, error) {
				return &db.Scan{}, nil
			},
		}
		_, err := newTestScanService(repo).UpdateScan(t.Context(), uuid.New(), input)
		require.ErrorContains(t, err, "requires at least one TCP port")
	}
}
