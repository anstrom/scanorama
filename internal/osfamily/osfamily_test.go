package osfamily

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFromNmap(t *testing.T) {
	tests := []struct {
		name                           string
		vendor, family, osType, osName string
		want                           string
	}{
		{"linux", "Linux", "Linux", "general purpose", "Linux 5.3 - 5.4", Linux},
		{"windows", "Microsoft", "Windows", "general purpose", "Microsoft Windows 10", Windows},
		{"windows ce", "Microsoft", "Windows", "general purpose", "Microsoft Windows CE 5.0", Embedded},
		{"xp embedded", "Microsoft", "Windows", "media device", "Windows XP Embedded SP3", Embedded},
		{"windows embedded", "Microsoft", "Windows", "specialized", "Windows Embedded Compact 7", Embedded},
		{"windows iot enterprise", "Microsoft", "Windows", "general purpose", "Windows 10 IoT Enterprise 17763",
			Windows},
		{"set-top box", "Microsoft", "Windows", "media device", "AT&T U-Verse set-top box (Windows CE 5.0)", Embedded},
		{"Telekom box", "Microsoft", "Windows", "media device", "Telekom set top box (Windows CE 5.0)", Embedded},
		{"alternative boxes", "Microsoft", "Windows", "media device",
			"Motorola VIP1200-series or Swisscom Bluewin TV digital set top box (Windows CE 5.0)", Embedded},
		{"windows first in tie", "Microsoft", "Windows", "general purpose",
			"Microsoft Windows 10 1607 or Telekom set top box (Windows CE 5.0)", Windows},
		{"windows last in tie", "Microsoft", "Windows", "general purpose",
			"Telekom set top box (Windows CE 5.0) or Microsoft Windows 10 1607", Windows},
		{"control system", "Microsoft", "Windows", "specialized",
			"Phoenix Contact ILC 350 PN control system (Windows CE 4.2)", Embedded},
		{"thin client", "Microsoft", "Windows", "specialized", "NCD Thinstar 200 thin client (Windows CE)", Embedded},
		{"mobile computer", "Microsoft", "Windows", "specialized",
			"Motorola WT4090 mobile computer (Windows CE 5)", Embedded},
		{"handheld", "Microsoft", "Windows", "specialized",
			"Symbol Technologies handheld scanner (Windows CE 5.0)", Embedded},
		{"stored vxworks", "Hirschmann", "Other", "general purpose", "Hirschmann RS20 switch (VxWorks)", Embedded},
		{"conflicting name", "Microsoft", "Windows", "general purpose",
			"Device (Windows CE 5.0 or Windows 10)", Windows},
		{"android tv kernel", "Google", "Linux", "general purpose", "Android TV OS 11 (Linux 4.19)", Android},
		{"vxworks", "Wind River", "VxWorks", "general purpose", "VxWorks 6.9", Embedded},
		{"qnx", "QNX", "QNX", "general purpose", "QNX Neutrino 6.5", Embedded},
		{"lwip", "lwIP", "lwIP", "general purpose", "lwIP 2.1", Embedded},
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
