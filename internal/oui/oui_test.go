package oui

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixtureTable(t *testing.T) *Table {
	t.Helper()
	tbl, err := LoadDir("testdata")
	require.NoError(t, err)
	return tbl
}

func TestLookup_PrefixLengths(t *testing.T) {
	tbl := fixtureTable(t)
	tests := []struct{ name, mac, want string }{
		{"MA-L colon", "BC:24:11:00:00:01", "Proxmox Server Solutions GmbH"},
		{"MA-L lowercase dashes", "bc-24-11-aa-bb-cc", "Proxmox Server Solutions GmbH"},
		{"MA-L dotted", "bc24.11aa.bbcc", "Proxmox Server Solutions GmbH"},
		{"MA-L bare", "bc2411aabbcc", "Proxmox Server Solutions GmbH"},
		{"MA-M", "C8:5C:E2:7F:12:34", "SYNERGY SYSTEMS AND SOLUTIONS"},
		{"MA-S", "8C:1F:64:AF:A1:23", "DATA ELECTRONIC DEVICES, INC"},
		{"MA-S wins over MA-L", "AA:BB:CC:DD:E1:23", "Narrow Assignment Co"},
		{"MA-L when MA-S misses", "AA:BB:CC:00:00:01", "Acme, Inc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tbl.Lookup(tt.mac)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLookup_Misses(t *testing.T) {
	tbl := fixtureTable(t)
	for _, mac := range []string{"", "garbage", "BC:24:11", "BC:24:11:00:00:01:02", "ZZ:24:11:00:00:01",
		"00:11:22:33:44:55", "FF:FF:FF:FF:FF:FF"} {
		_, ok := tbl.Lookup(mac)
		assert.False(t, ok, mac)
	}
}

func TestIsLocallyAdministered(t *testing.T) {
	assert.True(t, IsLocallyAdministered("86:78:48:01:02:03"))
	assert.True(t, IsLocallyAdministered("02-00-00-00-00-00"))
	assert.False(t, IsLocallyAdministered("BC:24:11:00:00:01"))
	assert.False(t, IsLocallyAdministered("03:00:00:00:00:00"), "multicast is not randomized")
	assert.False(t, IsLocallyAdministered("not a mac"))
	assert.False(t, IsLocallyAdministered(""))
}

func TestVendorFor(t *testing.T) {
	tbl := fixtureTable(t)
	assert.Equal(t, "Proxmox Server Solutions GmbH", tbl.VendorFor("BC:24:11:00:00:01"))
	assert.Equal(t, RandomizedLabel, tbl.VendorFor("86:78:48:01:02:03"))
	assert.Equal(t, "", tbl.VendorFor("00:11:22:33:44:55"), "private assignment has no vendor")
	assert.Equal(t, "", tbl.VendorFor("junk"))
	assert.True(t, IsPlaceholder(RandomizedLabel))
	assert.False(t, IsPlaceholder("Acme"))
}

func TestLoadDir_NoFiles(t *testing.T) {
	_, err := LoadDir(t.TempDir())
	assert.Error(t, err)
}

func TestLoadDir_PartialAndBadCSV(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "oui.csv"),
		[]byte("Registry,Assignment,Organization Name,Organization Address\nMA-L,AABBCC,X Corp,\n"), 0o600))
	tbl, err := LoadDir(dir)
	require.NoError(t, err)
	assert.Equal(t, 1, tbl.Len())
	assert.Equal(t, dir, tbl.Source)
}

func TestSnapshotRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, fixtureTable(t).WriteSnapshot(&buf, "ieee-data test"))
	old := embeddedData
	embeddedData = buf.Bytes()
	defer func() { embeddedData = old }()

	tbl, err := LoadEmbedded()
	require.NoError(t, err)
	assert.Equal(t, "embedded (ieee-data test)", tbl.Source)
	got, ok := tbl.Lookup("C8:5C:E2:7F:00:00")
	require.True(t, ok)
	assert.Equal(t, "SYNERGY SYSTEMS AND SOLUTIONS", got)
}

func TestEmbeddedSnapshot(t *testing.T) {
	tbl, err := LoadEmbedded()
	require.NoError(t, err)
	assert.Greater(t, tbl.Len(), 40000)
	got, ok := tbl.Lookup("BC:24:11:12:34:56")
	require.True(t, ok)
	assert.Contains(t, got, "Proxmox")
}

func TestLookup_ParentBlockIsAMiss(t *testing.T) {
	tbl := fixtureTable(t)
	_, ok := tbl.Lookup("0A:0B:0C:00:00:01")
	assert.False(t, ok, "the IEEE Registration Authority parent row names no vendor")
	_, bits, ok := tbl.LookupBits("0A:0B:0C:21:34:56")
	require.False(t, ok)
	assert.Zero(t, bits)
	got, bits, ok := tbl.LookupBits("0A:0B:0C:1F:00:00")
	require.True(t, ok)
	assert.Equal(t, "Sub Assignee Ltd", got)
	assert.Equal(t, 28, bits)
	_, bits, _ = tbl.LookupBits("BC:24:11:00:00:01")
	assert.Equal(t, 24, bits)
	_, bits, _ = tbl.LookupBits("8C:1F:64:AF:A1:23")
	assert.Equal(t, 36, bits)
}

func TestParseCSV_MalformedRowsAreIgnored(t *testing.T) {
	tbl := newTable()
	require.NoError(t, tbl.ParseCSV(strings.NewReader("short\nMA-L,XYZ,Bad Prefix Co,\nMA-L,AABBCC,Good Co,\n")))
	assert.Equal(t, 1, tbl.Len(), "rows with a bad prefix length or too few fields are ignored")
}

// --- Init / load ---------------------------------------------------------

func writeChangelog(t *testing.T, line string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "changelog.Debian.gz")
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, err := zw.Write([]byte(line + "\n\n  * stuff\n"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
	return path
}

func writeRegistry(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name),
			[]byte("Registry,Assignment,Organization Name,Organization Address\n"+body), 0o600))
	}
	return dir
}

func TestLoad(t *testing.T) {
	embedded, err := LoadEmbedded()
	require.NoError(t, err)
	require.NotEmpty(t, embedded.Version)
	// A prefix unassigned in the embedded snapshot, and BC:24:11 which it has.
	const novel = "F8F8F8"
	_, has := embedded.Lookup(novel + "000001")
	require.False(t, has)

	t.Run("none: embedded only", func(t *testing.T) {
		tbl := load(filepath.Join(t.TempDir(), "missing"), "")
		assert.Equal(t, embedded.Len(), tbl.Len())
		assert.Equal(t, embedded.Source, tbl.Source)
	})
	t.Run("newer system dir is primary and wins conflicts", func(t *testing.T) {
		dir := writeRegistry(t, map[string]string{
			"oui.csv": "MA-L,BC2411,Renamed By Newer Data,x\nMA-L," + novel + ",Novel Vendor,x\n"})
		tbl := load(dir, writeChangelog(t, "ieee-data (29990101) unstable; urgency=low"))
		assert.Equal(t, dir, tbl.Source)
		assert.Equal(t, "Renamed By Newer Data", tbl.RegistryVendor("BC:24:11:00:00:01"))
		assert.Equal(t, "Novel Vendor", tbl.RegistryVendor(novel+"000001"))
		assert.Equal(t, embedded.Len()+1, tbl.Len(), "embedded entries still fill the gaps")
	})
	t.Run("older system dir fills only what embedded lacks", func(t *testing.T) {
		dir := writeRegistry(t, map[string]string{
			"oui.csv": "MA-L,BC2411,Stale Name,x\nMA-L," + novel + ",Novel Vendor,x\n"})
		tbl := load(dir, writeChangelog(t, "ieee-data (20220827.1) unstable; urgency=low"))
		assert.Equal(t, embedded.Source, tbl.Source)
		assert.Contains(t, tbl.RegistryVendor("BC:24:11:00:00:01"), "Proxmox")
		assert.Equal(t, "Novel Vendor", tbl.RegistryVendor(novel+"000001"))
	})
	t.Run("partial newer system dir never shrinks coverage", func(t *testing.T) {
		dir := writeRegistry(t, map[string]string{"oui.csv": "MA-L,AABBCC,Only One,x\n"})
		tbl := load(dir, writeChangelog(t, "ieee-data (29990101) unstable; urgency=low"))
		assert.GreaterOrEqual(t, tbl.Len(), embedded.Len())
		assert.Equal(t, "Only One", tbl.RegistryVendor("AA:BB:CC:00:00:01"))
		_, ok := tbl.Lookup("8C:1F:64:AF:A1:23")
		assert.True(t, ok, "36-bit entries from the embedded data survive")
	})
	t.Run("no changelog falls back to file mtime", func(t *testing.T) {
		dir := writeRegistry(t, map[string]string{"oui.csv": "MA-L," + novel + ",Novel Vendor,x\n"})
		tbl := load(dir, filepath.Join(t.TempDir(), "absent.gz"))
		assert.Equal(t, dir, tbl.Source, "a registry written today is newer than the snapshot")
	})
}

func TestDataDir(t *testing.T) {
	t.Setenv(DataDirEnv, "")
	assert.Equal(t, DefaultDataDir, DataDir(""))
	t.Setenv(DataDirEnv, "/from/env")
	assert.Equal(t, "/from/env", DataDir(""))
	assert.Equal(t, "/explicit", DataDir("/explicit"))
}

func TestVersionDate(t *testing.T) {
	assert.Equal(t, "20220827", versionDate("ieee-data (20220827.1) unstable"))
	assert.Equal(t, "20260625", versionDate("ieee-data 20260625"))
	assert.Equal(t, "", versionDate("no date here"))
	assert.Equal(t, "", changelogVersion("/nonexistent/changelog.gz"))
}
