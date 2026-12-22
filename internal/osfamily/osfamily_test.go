package osfamily

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromNmap(t *testing.T) {
	tests := []struct {
		name                           string
		vendor, family, osType, osName string
		want                           string
	}{
		{"linux", "Linux", "Linux", "general purpose", "Linux 5.3 - 5.4", Linux},
		{"windows", "Microsoft", "Windows", "general purpose", "Microsoft Windows 10", Windows},
		{"mac os x", "Apple", "Mac OS X", "general purpose", "Apple macOS 12", MacOS},
		{"apple ios", "Apple", "iOS", "phone", "Apple iOS 15", IOS},
		{"ipados", "Apple", "iPadOS", "tablet", "Apple iPadOS 17", IOS},
		{"cisco ios is not apple", "Cisco", "IOS", "router", "Cisco IOS 15.2", Embedded},
		{"android", "Google", "Android", "phone", "Android 11", Android},
		{"freebsd", "FreeBSD", "FreeBSD", "general purpose", "FreeBSD 13.1", BSD},
		{"lower-case embedded", "Garmin", "embedded", "specialized", "Garmin Virb Elite action camera", Embedded},
		// Product lines seen on the live test instance (#1384).
		{"crestron 2-series", "Crestron", "2-Series", "specialized", "Crestron XPanel control system", Embedded},
		{"xbox 360", "Microsoft", "Xbox 360", "game console", "Microsoft Xbox 360 Dashboard", Embedded},
		{"oracle vm server runs linux", "Oracle", "VM Server", "general purpose",
			"Oracle VM Server 3.4.2 (Linux 4.1)", Linux},
		{"solaris", "Oracle", "Solaris", "general purpose", "Oracle Solaris 11", Other},
		{"aix even if not general purpose", "IBM", "AIX", "", "IBM AIX 7.1", Other},
		{"chrome os is not linux here", "Google", "Chrome OS", "general purpose", "Google Chrome OS (Linux 5.4)",
			Other},
		{"unknown general purpose os", "Acme", "AcmeOS", "general purpose", "AcmeOS 2", Other},
		{"nothing known", "", "", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, FromNmap(tt.vendor, tt.family, tt.osType, tt.osName))
		})
	}
}

func TestCanonical(t *testing.T) {
	tests := map[string]string{
		"FreeBSD":   BSD,
		"Mac OS X":  MacOS,
		"linux":     Linux,
		" Windows ": Windows,
		"embedded":  Embedded,
		"Solaris":   Other,
		"Xbox 360":  "Xbox 360", // unknown names pass through
		"":          "",
	}
	for in, want := range tests {
		assert.Equal(t, want, Canonical(in), in)
	}
}

func TestEqual(t *testing.T) {
	assert.True(t, Equal("FreeBSD", "BSD"))
	assert.True(t, Equal("mac os x", "macOS"))
	assert.True(t, Equal("LINUX", "Linux"))
	assert.False(t, Equal("Linux", "Windows"))
}

// migrationFile is the migration that applies this package's mapping to
// rows stored before normalization, relative to this package's directory.
const migrationFile = "../db/052_normalize_os_family.sql"

var (
	// whenFamily matches one "WHEN lower(os_family) = 'x' | IN ('x', ...)
	// [AND ...] THEN 'Y'" arm of the migration's CASE.
	whenFamily = regexp.MustCompile(
		`(?s)WHEN lower\(os_family\)\s+(?:=\s*'[^']*'|IN\s*\([^)]*\))(\s+AND\s[^\n]*\n)?\s*THEN\s+'([^']+)'`)
	quoted = regexp.MustCompile(`'([^']*)'`)
)

// migrationAliases extracts the unconditional family-name arms of the
// migration's CASE as alias → family. Arms with an extra AND condition
// (Cisco IOS) are exceptions, not aliases, and are skipped.
func migrationAliases(t *testing.T) map[string]string {
	t.Helper()
	sql, err := os.ReadFile(migrationFile)
	require.NoError(t, err)
	out := map[string]string{}
	for _, m := range whenFamily.FindAllStringSubmatch(string(sql), -1) {
		if m[1] != "" {
			continue
		}
		target := m[2]
		head, _, _ := strings.Cut(m[0], "THEN")
		for _, q := range quoted.FindAllStringSubmatch(head, -1) {
			alias := q[1]
			if prev, dup := out[alias]; dup && prev != target {
				t.Fatalf("migration maps %q to both %q and %q", alias, prev, target)
			}
			out[alias] = target
		}
	}
	require.NotEmpty(t, out, "no CASE arms found in %s", migrationFile)
	return out
}

// TestMigrationMatchesFromNmap keeps internal/db/052_normalize_os_family.sql
// and this package in step: every family the migration maps by name maps the
// same way here, and every alias here appears in the migration.
func TestMigrationMatchesFromNmap(t *testing.T) {
	sqlAliases := migrationAliases(t)
	for alias, want := range sqlAliases {
		assert.Equal(t, want, FromNmap("", alias, "", ""), "migration maps %q to %q", alias, want)
	}
	for alias, want := range aliases {
		got, ok := sqlAliases[alias]
		if assert.True(t, ok, "alias %q is missing from %s", alias, migrationFile) {
			assert.Equal(t, want, got, alias)
		}
	}
}

func TestMigrationAliases_SkipsConditionalArms(t *testing.T) {
	got := migrationAliases(t)
	assert.Equal(t, IOS, got["ios"], "the Cisco arm (with AND) must not count as an alias")
	assert.Equal(t, BSD, got["dragonfly bsd"], "an arm whose THEN is on the next line")
	assert.Equal(t, Other, got["haiku"], "an IN list spanning two lines")
}

func TestKnown(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"Linux", Linux, true},
		{" freebsd ", BSD, true},
		{"Mac OS X", MacOS, true},
		{"ipados", IOS, true},
		{"Plan 9", "Plan 9", false},
		{"", "", false},
	} {
		got, ok := Known(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Known(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestFamilies_EveryFamilyIsKnown(t *testing.T) {
	fams := Families()
	if len(fams) == 0 {
		t.Fatal("no families")
	}
	for _, f := range fams {
		if got, ok := Known(f); !ok || got != f {
			t.Errorf("Known(%q) = %q, %v", f, got, ok)
		}
	}
	fams[0] = "mutated"
	if Families()[0] == "mutated" {
		t.Error("Families must return a copy")
	}
}

func TestSpellings(t *testing.T) {
	cases := map[string][]string{
		"Linux":   {"linux"},
		"macOS":   {"mac os x", "macos", "os x"},
		"FreeBSD": {"bsd", "dragonfly bsd", "freebsd", "netbsd", "openbsd"},
		"Plan 9":  {"plan 9"},
	}
	for name, want := range cases {
		if got := Spellings(name); !slices.Equal(got, want) {
			t.Errorf("Spellings(%q) = %q, want %q", name, got, want)
		}
	}
}
