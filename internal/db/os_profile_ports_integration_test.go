//go:build integration

package db

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// portSet expands an nmap "T:...,U:..." list into entries such as "T22".
func portSet(t *testing.T, spec string) map[string]bool {
	t.Helper()
	set := make(map[string]bool)
	proto := "T"
	for _, tok := range strings.Split(spec, ",") {
		if p, rest, found := strings.Cut(tok, ":"); found {
			proto, tok = p, rest
		}
		first, last, isRange := strings.Cut(tok, "-")
		if !isRange {
			last = first
		}
		from, err := strconv.Atoi(first)
		require.NoError(t, err)
		to, err := strconv.Atoi(last)
		require.NoError(t, err)
		for n := from; n <= to; n++ {
			key := proto + strconv.Itoa(n)
			assert.False(t, set[key], "port %s is listed twice", key)
			set[key] = true
		}
	}
	return set
}

// An OS profile replaces Generic for a host once its family is known, so it
// must never probe less than Generic does.
func TestOSProfilesCoverGeneric(t *testing.T) {
	database := connectTestDB(t)
	repo := NewProfileRepository(database)
	ports := func(id string) map[string]bool {
		p, err := repo.GetProfile(context.Background(), id)
		require.NoError(t, err)
		return portSet(t, p.Ports)
	}
	generic := ports("generic")

	for _, id := range []string{
		"linux-server", "linux-workstation", "windows-server", "windows-workstation", "macos",
	} {
		t.Run(id, func(t *testing.T) {
			got := ports(id)
			missing := []string{}
			for port := range generic {
				if !got[port] {
					missing = append(missing, port)
				}
			}
			slices.Sort(missing)
			assert.Empty(t, missing)
		})
	}

	server := ports("linux-server")
	for _, port := range []string{"T6443", "T8006", "T9000", "T10250"} {
		assert.True(t, server[port], port)
	}
}

// Hosts store "Linux" or "macOS"; profiles may spell the family differently.
func TestOSFamilyLookupsIgnoreSpelling(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	catalog := NewProfileCatalog(database)
	ids := func(family string) []string {
		profiles, err := catalog.ListForOSFamily(ctx, family)
		require.NoError(t, err)
		got := make([]string, 0, len(profiles))
		for _, p := range profiles {
			got = append(got, p.ID)
		}
		return got
	}

	assert.Contains(t, ids("Linux"), "linux-server")
	assert.Contains(t, ids("Windows"), "windows-server")
	assert.Contains(t, ids("Mac OS X"), "macos")
	assert.NotContains(t, ids("Embedded"), "linux-server")

	ports, err := NewPortRepository(database).OSFamilyPorts(ctx, "Linux", 10)
	require.NoError(t, err)
	assert.NotEmpty(t, ports)
}

// Generic scans the hosts no OS profile matches, so it probes every TCP port
// the device type classifier has a rule for.
func TestGenericProfileCoversClassifierPorts(t *testing.T) {
	database := connectTestDB(t)
	p, err := NewProfileRepository(database).GetProfile(context.Background(), "generic")
	require.NoError(t, err)
	got := portSet(t, p.Ports)

	want := []string{
		"T21", "T110", "T111", "T143", "T3000", "T3128", "T9000",
		"U53", "U123", "U161", "U500", "U1900", "U5353", "U10001",
	}
	for port := range portSet(t, devicetype.IdentificationPortSpec()) {
		if strings.HasPrefix(port, "T") {
			want = append(want, port)
		}
	}
	missing := []string{}
	for _, port := range want {
		if !got[port] {
			missing = append(missing, port)
		}
	}
	slices.Sort(missing)
	assert.Empty(t, missing)
}
