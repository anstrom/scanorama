// Package oui maps MAC addresses to the vendor that holds the IEEE
// assignment covering them (MA-L 24-bit, MA-M 28-bit, MA-S/IAB 36-bit).
//
// Two sources exist: a snapshot embedded in the binary and, when installed,
// the system's ieee-data directory. Distros differ in how current the latter
// is (LTS releases lag), so the newer of the two is primary and the other
// only fills prefixes the primary lacks. See Init.
package oui

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed" // embedded fallback snapshot
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultDataDir is where Debian's ieee-data package installs the registries.
const DefaultDataDir = "/usr/share/ieee-data"

// DefaultChangelog is the ieee-data package changelog; its first line names
// the package version, which starts with the registry date.
const DefaultChangelog = "/usr/share/doc/ieee-data/changelog.Debian.gz"

// parentAssignee is the holder of the MA-L blocks that IEEE subdivides into
// MA-M and MA-S assignments; a parent row names no real vendor.
const parentAssignee = "IEEE Registration Authority"

// DataDirEnv overrides DefaultDataDir.
const DataDirEnv = "SCANORAMA_IEEE_DATA_DIR"

// RandomizedLabel is stored as the vendor of locally administered MACs that
// no registry covers; phones and laptops generate these.
const RandomizedLabel = "Randomized MAC"

// Prefix lengths in hex digits for the three assignment sizes.
const (
	hexMAS = 9 // 36-bit
	hexMAM = 7 // 28-bit
	hexMAL = 6 // 24-bit
	macHex = 12

	bitsPerHex = 4

	// First-octet flag bits of a MAC address.
	macMulticastBit = 0x01
	macLocalBit     = 0x02
)

//go:embed oui.tsv.gz
var embeddedData []byte

// Table is a prefix-to-vendor lookup table.
type Table struct {
	byLen  map[int]map[string]string
	count  int
	Source string // where the data came from, for logging
	// Version is the registry date (YYYYMMDD) of the data, "" when unknown.
	Version string
}

func newTable() *Table {
	return &Table{byLen: map[int]map[string]string{hexMAS: {}, hexMAM: {}, hexMAL: {}}}
}

func (t *Table) add(prefix, vendor string) {
	m, ok := t.byLen[len(prefix)]
	if !ok || strings.EqualFold(vendor, parentAssignee) {
		return
	}
	if _, dup := m[prefix]; !dup {
		t.count++
	}
	m[prefix] = vendor
}

// Len returns the number of assignments in the table.
func (t *Table) Len() int { return t.count }

// Lookup returns the vendor for mac, trying the 36-bit, 28-bit and 24-bit
// assignments in that order.
func (t *Table) Lookup(mac string) (string, bool) {
	v, _, ok := t.LookupBits(mac)
	return v, ok
}

// LookupBits is Lookup that also returns the length of the matching
// assignment in bits (24, 28 or 36).
func (t *Table) LookupBits(mac string) (vendor string, bits int, ok bool) {
	hex, valid := normalize(mac)
	if !valid {
		return "", 0, false
	}
	for _, n := range []int{hexMAS, hexMAM, hexMAL} {
		if v, found := t.byLen[n][hex[:n]]; found {
			return v, n * bitsPerHex, true
		}
	}
	return "", 0, false
}

// normalize returns the 12 upper-case hex digits of a MAC written with
// colons, dashes, dots or no separator.
func normalize(mac string) (string, bool) {
	var b strings.Builder
	for _, r := range strings.TrimSpace(mac) {
		switch {
		case r == ':' || r == '-' || r == '.':
		case r >= '0' && r <= '9', r >= 'A' && r <= 'F':
			b.WriteRune(r)
		case r >= 'a' && r <= 'f':
			b.WriteRune(r - 'a' + 'A')
		default:
			return "", false
		}
	}
	if b.Len() != macHex {
		return "", false
	}
	return b.String(), true
}

// IsLocallyAdministered reports whether a unicast MAC has the locally
// administered bit of its first octet set, as randomized MACs do. Multicast
// addresses and invalid input are false.
func IsLocallyAdministered(mac string) bool {
	hex, ok := normalize(mac)
	if !ok {
		return false
	}
	var first byte
	if _, err := fmt.Sscanf(hex[:2], "%02X", &first); err != nil {
		return false
	}
	return first&(macMulticastBit|macLocalBit) == macLocalBit
}

// VendorFor returns the vendor to store for mac: the registry vendor, else
// RandomizedLabel for a locally administered MAC, else "".
func (t *Table) VendorFor(mac string) string {
	if v, ok := t.Lookup(mac); ok {
		return v
	}
	if IsLocallyAdministered(mac) {
		return RandomizedLabel
	}
	return ""
}

// RegistryVendor returns the registry vendor for mac, or "" when no
// assignment covers it. Unlike VendorFor it never returns the randomized label.
func (t *Table) RegistryVendor(mac string) string {
	v, _ := t.Lookup(mac)
	return v
}

// IsPlaceholder reports whether a stored vendor is the randomized label
// rather than a real manufacturer.
func IsPlaceholder(vendor string) bool { return vendor == RandomizedLabel }

// registryFiles are the ieee-data CSVs, in the order they are loaded.
var registryFiles = []string{"oui.csv", "mam.csv", "oui36.csv", "iab.csv"}

// ParseCSV adds the rows of one IEEE registry CSV
// (Registry,Assignment,Organization Name,Organization Address) to the table.
// Private assignments carry no vendor and are skipped.
func (t *Table) ParseCSV(r io.Reader) error {
	rows, err := readCSV(r)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if len(row) < 3 || row[0] == "Registry" {
			continue
		}
		prefix := strings.ToUpper(strings.TrimSpace(row[1]))
		vendor := strings.Join(strings.Fields(row[2]), " ")
		if vendor == "" || strings.EqualFold(vendor, "Private") {
			continue
		}
		t.add(prefix, vendor)
	}
	return nil
}

// LoadDir reads the registry CSVs found in dir. It fails when none exist.
func LoadDir(dir string) (*Table, error) {
	t := newTable()
	found := 0
	var newest time.Time
	for _, name := range registryFiles {
		f, err := os.Open(filepath.Join(dir, name)) // #nosec G304 -- configured data dir
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("open %s: %w", name, err)
		}
		if fi, statErr := f.Stat(); statErr == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
		err = t.ParseCSV(f)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		found++
	}
	if found == 0 {
		return nil, fmt.Errorf("no IEEE registry CSVs in %s", dir)
	}
	t.Source = dir
	t.Version = newest.UTC().Format(dateLayout)
	return t, nil
}

// LoadEmbedded reads the snapshot compiled into the binary.
func LoadEmbedded() (*Table, error) {
	zr, err := gzip.NewReader(bytes.NewReader(embeddedData))
	if err != nil {
		return nil, fmt.Errorf("open embedded OUI data: %w", err)
	}
	defer func() { _ = zr.Close() }()
	data, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("read embedded OUI data: %w", err)
	}
	t := newTable()
	t.Source = "embedded"
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if v, ok := strings.CutPrefix(line, "# source: "); ok {
				t.Source = "embedded (" + v + ")"
				t.Version = versionDate(v)
			}
			continue
		}
		prefix, vendor, ok := strings.Cut(line, "\t")
		if ok {
			t.add(prefix, vendor)
		}
	}
	return t, nil
}

// WriteSnapshot serializes the table in the embedded format: a header line
// naming source, then sorted "PREFIX<TAB>vendor" lines, gzipped.
func (t *Table) WriteSnapshot(w io.Writer, source string) error {
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return fmt.Errorf("gzip: %w", err)
	}
	if _, err := fmt.Fprintf(zw, "# source: %s\n", source); err != nil {
		return fmt.Errorf("write header: %w", err)
	}
	for _, n := range []int{hexMAL, hexMAM, hexMAS} {
		for _, p := range sortedKeys(t.byLen[n]) {
			if _, err := fmt.Fprintf(zw, "%s\t%s\n", p, t.byLen[n][p]); err != nil {
				return fmt.Errorf("write entry: %w", err)
			}
		}
	}
	return zw.Close()
}

const dateLayout = "20060102"

var dateRe = regexp.MustCompile(`\b(\d{8})\b`)

// versionDate extracts the YYYYMMDD registry date from a package version such
// as "ieee-data 20220827.1", or "" when there is none.
func versionDate(v string) string {
	if m := dateRe.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	return ""
}

// changelogVersion reads the package version from the first line of a
// gzipped Debian changelog ("ieee-data (20220827.1) ...").
func changelogVersion(path string) string {
	f, err := os.Open(path) // #nosec G304 -- fixed system path
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return ""
	}
	defer func() { _ = zr.Close() }()
	line, _ := bufio.NewReader(zr).ReadString('\n')
	return versionDate(line)
}

// merge returns primary with every prefix only secondary has added.
func merge(primary, secondary *Table) *Table {
	out := newTable()
	out.Source, out.Version = primary.Source, primary.Version
	for _, src := range []*Table{primary, secondary} {
		for n, m := range src.byLen {
			for prefix, vendor := range m {
				if _, dup := out.byLen[n][prefix]; !dup {
					out.byLen[n][prefix] = vendor
					out.count++
				}
			}
		}
	}
	return out
}

// load builds the table: the embedded snapshot always, combined with the
// system registries in dir when those exist. The newer of the two is
// primary (the embedded one on a tie or when the system date is unknown);
// the other fills prefixes the primary lacks, so a partial or stale system
// directory never shrinks coverage. changelog locates the package version.
func load(dir, changelog string) *Table {
	embedded, err := LoadEmbedded()
	if err != nil {
		slog.Error("OUI: embedded data unreadable", "error", err)
		embedded = newTable()
		embedded.Source = "none"
	}
	system, err := LoadDir(dir)
	if err != nil {
		slog.Info("OUI: system registry unavailable", "dir", dir, "reason", err.Error())
		slog.Info("OUI vendor table loaded", "primary", embedded.Source, "entries", embedded.Len())
		return embedded
	}
	if v := changelogVersion(changelog); v != "" {
		system.Version = v
	}
	primary, secondary := embedded, system
	if system.Version > embedded.Version {
		primary, secondary = system, embedded
	}
	out := merge(primary, secondary)
	slog.Info("OUI vendor table loaded",
		"primary", primary.Source, "primary_version", primary.Version, "primary_entries", primary.Len(),
		"secondary", secondary.Source, "secondary_version", secondary.Version, "secondary_entries", secondary.Len(),
		"entries", out.Len())
	return out
}

// DataDir resolves the system registry directory: dir, else the
// DataDirEnv environment variable, else DefaultDataDir.
func DataDir(dir string) string {
	if dir == "" {
		dir = os.Getenv(DataDirEnv)
	}
	if dir == "" {
		dir = DefaultDataDir
	}
	return dir
}

var (
	defaultOnce  sync.Once
	defaultTable *Table
)

// Init loads the default table (see load) and logs the sources used. Call it
// at startup so the log shows them up front; later calls return the same
// table. dir "" means DataDirEnv, then DefaultDataDir.
func Init(dir string) *Table {
	defaultOnce.Do(func() {
		dir = DataDir(dir)
		changelog := ""
		if dir == DefaultDataDir {
			changelog = DefaultChangelog
		}
		defaultTable = load(dir, changelog)
	})
	return defaultTable
}

// Lookup returns the vendor for mac from the default table.
func Lookup(mac string) (string, bool) { return Init("").Lookup(mac) }

// VendorFor is Table.VendorFor on the default table.
func VendorFor(mac string) string { return Init("").VendorFor(mac) }

// RegistryVendor is Table.RegistryVendor on the default table.
func RegistryVendor(mac string) string { return Init("").RegistryVendor(mac) }
