package identity

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/productrules"
)

// These products need evidence beyond what a current observation can distinguish.
// Remove a reason when adding a recognition path.
var withoutRecognition = map[string]string{
	"amazon-echo":                "Alexa is also built into third-party speakers and TVs.",
	"belkin-wemo":                "The adapter maker also sells other lines. No Wemo UPnP device type is stored.",
	"brother-mfc":                "SNMP names a shared adapter. A print server can advertise a remote MFC queue.",
	"dell-xps":                   "A Dell adapter and desktop OS are shared with other computer lines.",
	"devialet-phantom":           "Devialet services span speaker lines. Exact models have their own IDs.",
	"ecovacs-deebot":             "The maker also sells window cleaners. There is no verified local model field.",
	"go-echarger":                "A shared maker cannot distinguish a charger from a controller.",
	"google-pixel":               "Android and Google services do not distinguish Pixel hardware.",
	"lenovo-thinkpad":            "Lenovo adapters and desktop services are shared across PC lines.",
	"microsoft-surface":          "Windows and Microsoft adapters do not identify the Surface line.",
	"mill-heaters":               "The maker also sells air purifiers. No heater-specific reply is stored.",
	"panasonic-air-conditioners": "Panasonic makes several appliance types. No climate model is reported.",
	"sma-sunny-boy":              "No recorded page title distinguishes this inverter from the Storage line.",
	"ubiquiti-unifi":             "Controllers run on other hardware. Exact models have their own IDs.",
	"xiaomi-redmi":               "Mi and Redmi devices share vendors and Android services.",
	"apc-powerchute":             "Only a host SNMP description was verified. No endpoint title was confirmed.",
	"broadcom-fastpath":          "Shared switch services and host SNMP data cannot locate a FASTPATH endpoint.",
	"deconz":                     "The Phoscon UI can reach remote gateways. No deCONZ API identity is stored.",
	"microsoft-hyper-v":          "Windows management services also run on systems without the Hyper-V role.",
	"roon-server":                "Audio endpoints can be playback clients. Server discovery is not stored.",
	"samsung-syncthru":           "No recorded SyncThru service title was verified for a printer endpoint.",
	"toshiba-topaccess":          "The management product name is documented, but no recorded HTML title was verified.",
	"xiongmai-netsurveillance":   "OEM recorders share this web UI. No verified Xiongmai banner is available.",
}

func TestCatalogRecognitionPaths(t *testing.T) {
	c, err := DefaultCatalog()
	require.NoError(t, err)
	hints := bundledHintIDs(t)
	text := bundledTextTargets(t)
	seen := make(map[string]bool)
	total := make(map[productcatalog.Kind]int)
	covered := make(map[productcatalog.Kind]int)
	for i := range c.products {
		p := &c.products[i]
		total[p.Kind]++
		seen[p.ID] = true
		path := slices.Contains(hints, p.ID) || slices.Contains(text, p.ID) || c.hasStructuredPath(p)
		reason, listed := withoutRecognition[p.ID]
		if path {
			covered[p.Kind]++
			if listed {
				t.Errorf("%s has a path, remove its exception", p.ID)
			}
		} else if strings.TrimSpace(reason) == "" {
			t.Errorf("%s %s needs a recognition path or a reason", p.Kind, p.ID)
		}
	}
	for id := range withoutRecognition {
		if !seen[id] {
			t.Errorf("unknown catalog exception %s", id)
		}
	}
	for kind, count := range total {
		t.Logf("%s: %d/%d", kind, covered[kind], count)
	}
}

func (c *Catalog) hasStructuredPath(p *productcatalog.Product) bool {
	// Detected OS names also go through the unambiguous name/alias fallback.
	if p.Kind == productcatalog.OS {
		for _, name := range append([]string{p.Name}, p.Aliases...) {
			if c.OSTarget(name).ProductID == p.ID {
				return true
			}
		}
	}
	// Software is resolved per endpoint. A host-only claim is discarded.
	return slices.ContainsFunc(c.ProductRules(p.ID), func(rule ProductRule) bool {
		if rule.Signal == "mdns-service" {
			_, browsed := productrules.Builtin().MDNS[rule.Exact]
			return browsed
		}
		return p.Kind != productcatalog.Software || rule.Scope != scopeHost
	})
}
