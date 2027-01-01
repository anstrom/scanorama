// Package hp decodes the printer's own IPP attributes.
package hp

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

const (
	source          = "hp.printer"
	ippPort         = 631
	directPrintPort = 9100
)

// Plugin requests only the two printer attributes missing from ordinary
// system MIB, HTTP title and DNS-SD collection.
func Plugin() probe.Plugin {
	return probe.Plugin{
		Name:        "HP printer",
		Description: "Asks TCP port 631 for printer attributes that report the model and firmware.",
		ID:          source, IPPPort: ippPort, Reason: "check the printer model",
		Capabilities: []string{source + ".model", source + ".firmware"},
		Trigger:      trigger, Decode: decode,
		SkipReason: modelSkipReason,
	}
}

var (
	defaultName   = regexp.MustCompile(`(?i)^HPI[0-9a-f]{6}(?:\.|$)`)
	maker         = regexp.MustCompile(`(?i)^(?:HP(?: Inc\.?)?|Hewlett[ -]Packard(?: Company)?)$`)
	printerBanner = regexp.MustCompile(
		`(?i)\b(?:HP|Hewlett[ -]Packard) (?:Color )?` +
			`(?:LaserJet(?:MFP|Pro)?|DeskJet|OfficeJet|PageWide|ENVY|Smart Tank|Photosmart|DesignJet|printer)\b`)
	hpModel = regexp.MustCompile(`(?i)^(?:HP|Hewlett[ -]Packard) .+`)
)

// A print server can advertise IPP and repeat a downstream printer's
// banner. Never let the queue override a known non-printer role.
func trigger(e probe.Evidence) bool {
	if e.State != probe.Open && !slices.Contains(e.Ports, probe.Endpoint{Protocol: "tcp", Port: ippPort}) {
		return false
	}
	role := devicetype.Type(e.Role)
	printer := role == devicetype.Printer
	if e.ModelAnswered || !printer && role != "" && role != devicetype.Unknown {
		return false
	}
	return printerSignal(e, printer)
}

func printerSignal(e probe.Evidence, printer bool) bool {
	direct := slices.Contains(e.Ports, probe.Endpoint{Protocol: "tcp", Port: directPrintPort})
	banner := slices.ContainsFunc(e.Banners, printerBanner.MatchString)
	if maker.MatchString(strings.TrimSpace(e.Vendor)) {
		return printer || direct || banner || slices.Contains(e.Services, "_pdl-datastream._tcp") ||
			slices.ContainsFunc(e.Names, defaultName.MatchString)
	}
	if identity.KnownVendor(e.Vendor) {
		return banner && (printer || direct)
	}
	return banner || slices.ContainsFunc(e.Names, defaultName.MatchString)
}

func decode(ctx context.Context, _ probe.Target, data []byte) ([]probe.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	attrs, ok := parseReply(data)
	if !ok || !hpModel.MatchString(attrs.model) || !identity.ValidReportedModel(attrs.model) {
		return nil, nil
	}
	values := []probe.Value{{Capability: source + ".model", Text: attrs.model}}
	if len(attrs.versions) > 0 {
		values = append(values, probe.Value{Capability: source + ".firmware", Text: strings.Join(attrs.versions, ", ")})
	}
	return values, nil
}

func modelSkipReason(e probe.Evidence) string {
	if e.ModelAnswered {
		return "The model is already known or was set by a user."
	}
	return ""
}
