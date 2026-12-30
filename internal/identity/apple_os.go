package identity

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

// Only reviewed Darwin generations. See the device-info table and release
// history in docs/PRODUCT_INVENTORY.md. Never infer a patch level.
var macOSGeneration = map[string]string{
	"16": "10.12", "17": "10.13", "18": "10.14", "19": "10.15",
	"20": "11", "21": "12", "22": "13", "23": "14", "24": "15", "25": "26",
}

// AppleAdvertisement holds the two reviewed TXT fields on a hardware claim.
// Use the Apple family vendor aliases even for models outside the catalog.
type AppleAdvertisement struct {
	Version, Generation string
}

func (r *DeviceRecognition) AppleAdvertisement(reply structured.Reply, vendor string) *AppleAdvertisement {
	if reply.Source != mdnsDeviceSource || !r.AcceptsVendor("apple-mac", vendor) {
		return nil
	}
	version := reply.Fields["osvers"]
	if capability.MDNSVersionKey("_airplay._tcp", version) == "" {
		version = ""
	}
	return &AppleAdvertisement{Version: version, Generation: reply.Fields["osxvers"]}
}

// Only phase E knows which hardware survived decisions and competing
// claims. Never transfer a version to a different model, even of the same OS.
func (v *view) addAppleSystems(systems *knowledge) bool {
	if !v.host.PhysicalCandidate() || v.applicability == "" {
		return false
	}
	before := len(systems.reports)
	devices := v.known(subject{kind: productcatalog.Hardware, scope: HostScope()})
	for _, r := range devices.reports {
		if r.Apple == nil || !v.matchesAppleModel(r) {
			continue
		}
		id, version := v.appleRelease(r)
		target := Target{ProductID: id}
		p := v.Products.product(productcatalog.OS, target)
		if id == "" || p.Name == "" || p.Private || p.Overridden {
			continue
		}
		report := &Report{Kind: productcatalog.OS, Target: target, Strength: StrengthObserved,
			Release: Release{Version: version}, Endpoint: r.Endpoint, Source: r.Source, Service: r.Service,
			Period: r.Period, ObservedAt: r.ObservedAt, ID: r.ID}
		if p.OSPlatform != productcatalog.Firmware {
			report.Release.Family = p.OSPlatform
		}
		if version == "" {
			report.Strength = StrengthHint
		}
		systems.reports = append(systems.reports, report)
	}
	if len(systems.reports) == before {
		return false
	}
	slices.SortFunc(systems.reports, compareReports)
	return true
}

func (v *view) matchesAppleModel(r *Report) bool {
	h := v.hardware
	if r.ReportedFamily != "" && slices.ContainsFunc(h.Rejected, func(rejection Rejection) bool {
		return rejection.ProductID != nil && *rejection.ProductID == r.ReportedFamily
	}) {
		return false
	}
	switch h.State {
	case AnswerAccepted:
		return h.ProductID != nil && (*h.ProductID == r.Target.ProductID || *h.ProductID == r.ReportedFamily)
	case AnswerReported:
		return h.Label != nil && strings.EqualFold(*h.Label, r.Target.Label)
	default:
		return false
	}
}

func (v *view) appleRelease(r *Report) (id, version string) {
	version = r.Apple.Version
	product := v.Products.product(productcatalog.Hardware, r.Target)
	switch {
	case r.ReportedFamily == "apple-mac":
		return "apple-macos", cmp.Or(version, macOSGeneration[r.Apple.Generation])
	case version == "":
		return "", ""
	case product.OSProduct == "apple-tvos":
		return "apple-tvos", version
	case product.Parent == "apple-iphone":
		return "apple-ios", version
	case r.ReportedFamily == "apple-ipad":
		// https://support.apple.com/en-gb/103821
		const firstIPadOS = 13
		major, _, _ := strings.Cut(version, ".")
		if n, _ := strconv.Atoi(major); n >= firstIPadOS {
			return "apple-ipados", version
		}
		return "apple-ios", version
	}
	// https://github.com/postlund/pyatv/blob/master/pyatv/support/device_info.py
	switch r.Target.Label {
	case "AudioAccessory1,1", "AudioAccessory1,2", "AudioAccessory5,1",
		"AudioAccessory6,1", "AudioAccessorySingle5,1":
		return "apple-homepod-software", version
	}
	return "", ""
}
