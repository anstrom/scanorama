// Package cli provides command-line interface commands for the Scanorama network scanner.
package cli

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureOutput redirects os.Stdout to a pipe for the duration of fn, then
// returns everything written to it as a string. This is a local helper for
// display_test.go to avoid conflicting with the captureStdout declaration in
// command_execution_test.go.
func captureOutput(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	fn()
	w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, err = buf.ReadFrom(r)
	require.NoError(t, err)
	return buf.String()
}

// ---------------------------------------------------------------------------
// buildHostsFilters
// ---------------------------------------------------------------------------

func TestBuildHostsFilters_Defaults(t *testing.T) {
	// Save and restore all package-level vars read by buildHostsFilters.
	origStatus, origOS, origLastSeen, origIgnored :=
		hostsStatus, hostsOSFamily, hostsLastSeen, hostsShowIgnored
	defer func() {
		hostsStatus = origStatus
		hostsOSFamily = origOS
		hostsLastSeen = origLastSeen
		hostsShowIgnored = origIgnored
	}()

	hostsStatus = ""
	hostsOSFamily = ""
	hostsLastSeen = ""
	hostsShowIgnored = false

	f := buildHostsFilters()

	assert.Equal(t, "", f.Status)
	assert.Equal(t, "", f.OSFamily)
	assert.Equal(t, false, f.ShowIgnored)
	assert.Equal(t, time.Duration(0), f.LastSeenDur)
}

func TestBuildHostsFilters_Status(t *testing.T) {
	orig := hostsStatus
	defer func() { hostsStatus = orig }()

	hostsStatus = "up"
	f := buildHostsFilters()
	assert.Equal(t, "up", f.Status)
}

func TestBuildHostsFilters_OSFamily(t *testing.T) {
	orig := hostsOSFamily
	defer func() { hostsOSFamily = orig }()

	hostsOSFamily = "linux"
	f := buildHostsFilters()
	assert.Equal(t, "linux", f.OSFamily)
}

func TestBuildHostsFilters_ShowIgnored(t *testing.T) {
	orig := hostsShowIgnored
	defer func() { hostsShowIgnored = orig }()

	hostsShowIgnored = true
	f := buildHostsFilters()
	assert.True(t, f.ShowIgnored)
}

func TestBuildHostsFilters_LastSeen_Hours(t *testing.T) {
	orig := hostsLastSeen
	defer func() { hostsLastSeen = orig }()

	hostsLastSeen = "24h"
	f := buildHostsFilters()
	assert.Equal(t, 24*time.Hour, f.LastSeenDur)
}

func TestBuildHostsFilters_LastSeen_Days(t *testing.T) {
	orig := hostsLastSeen
	defer func() { hostsLastSeen = orig }()

	hostsLastSeen = "7d"
	f := buildHostsFilters()
	assert.Equal(t, 7*24*time.Hour, f.LastSeenDur)
}

// ---------------------------------------------------------------------------
// displayHosts
// ---------------------------------------------------------------------------

func TestDisplayHosts_Empty(t *testing.T) {
	out := captureOutput(t, func() {
		displayHosts([]Host{})
	})
	assert.Contains(t, out, "No hosts found")
}

func TestDisplayHosts_SingleUpHost(t *testing.T) {
	hosts := []Host{
		{
			IP:        "192.168.1.1",
			Status:    "up",
			OSFamily:  "linux",
			OSName:    "Ubuntu 22.04",
			LastSeen:  time.Now().Add(-30 * time.Minute),
			FirstSeen: time.Now().Add(-24 * time.Hour),
		},
	}

	out := captureOutput(t, func() {
		displayHosts(hosts)
	})

	assert.Contains(t, out, "192.168.1.1")
	assert.Contains(t, out, "up")
	assert.Contains(t, out, "linux")
	assert.Contains(t, out, "Summary: 1 up, 0 down")
}

func TestDisplayHosts_IgnoredHost(t *testing.T) {
	hosts := []Host{
		{
			IP:        "10.0.0.1",
			Status:    "up",
			OSFamily:  "windows",
			OSName:    "Windows Server 2019",
			LastSeen:  time.Now().Add(-1 * time.Hour),
			FirstSeen: time.Now().Add(-48 * time.Hour),
			IsIgnored: true,
		},
	}

	out := captureOutput(t, func() {
		displayHosts(hosts)
	})

	assert.Contains(t, out, "YES")
}

func TestDisplayHosts_SummaryCounts(t *testing.T) {
	hosts := []Host{
		{
			IP:       "192.168.1.1",
			Status:   "up",
			OSFamily: "linux",
			OSName:   "Debian 11",
			LastSeen: time.Now().Add(-10 * time.Minute),
		},
		{
			IP:       "192.168.1.2",
			Status:   "up",
			OSFamily: "linux",
			OSName:   "Ubuntu 20.04",
			LastSeen: time.Now().Add(-20 * time.Minute),
		},
		{
			IP:       "192.168.1.3",
			Status:   "down",
			OSFamily: "unknown",
			OSName:   "Unknown",
			LastSeen: time.Now().Add(-2 * time.Hour),
		},
	}

	out := captureOutput(t, func() {
		displayHosts(hosts)
	})

	assert.Contains(t, out, "Summary: 2 up, 1 down")
}

func TestDisplayHosts_LongOSNameTruncated(t *testing.T) {
	// OSName longer than maxOSNameLength (18) must be truncated with "...".
	longName := "Ubuntu 22.04 LTS Extended Support Edition"
	require.Greater(t, len(longName), maxOSNameLength,
		"test precondition: longName must exceed maxOSNameLength")

	hosts := []Host{
		{
			IP:       "192.168.1.10",
			Status:   "up",
			OSFamily: "linux",
			OSName:   longName,
			LastSeen: time.Now().Add(-5 * time.Minute),
		},
	}

	out := captureOutput(t, func() {
		displayHosts(hosts)
	})

	// The full name must NOT appear verbatim in the output.
	assert.NotContains(t, out, longName)

	// The truncated form must be present.
	truncated := longName[:maxOSNameLength-3] + "..."
	assert.Contains(t, out, truncated)
}
