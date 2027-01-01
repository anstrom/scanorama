// Package media reads device details from Cast and AirPlay receivers and Hue bridges.
package media

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

const (
	castSetupPort   = 8008
	castControlPort = 8009
	castPort        = 8443
	airPlayPort     = 7000
	refreshInterval = 7 * 24 * time.Hour
)

func Cast() probe.Plugin {
	return probe.Plugin{
		ID: capability.CastInfo, Name: "Cast device information", Reason: "check the Cast device information",
		Description: "Asks TCP port 8443 over HTTPS for the Cast device's name, " +
			"manufacturer, model and firmware version.",
		HTTP: probe.HTTPRequest{Port: castPort, TLS: true,
			Path: "/setup/eureka_info?params=name,build_info,device_info"},
		HintTCPPorts: []uint16{castSetupPort, castControlPort, castPort},
		Capabilities: fields(capability.CastInfo),
		Trigger:      castTrigger, Decode: decodeCast, SkipReason: skipReason, ReplySummary: replySummary,
	}
}

func AirPlay() probe.Plugin {
	return probe.Plugin{
		ID: capability.AirPlayInfo, Name: "AirPlay device information", Reason: "check the AirPlay device information",
		Description:  "Asks TCP port 7000 for the AirPlay device's name, manufacturer, model and firmware version.",
		HTTP:         probe.HTTPRequest{Port: airPlayPort, Path: "/info"},
		HintTCPPorts: []uint16{airPlayPort},
		Capabilities: fields(capability.AirPlayInfo),
		Trigger:      airPlayTrigger, Decode: decodeAirPlay, SkipReason: skipReason, ReplySummary: replySummary,
	}
}

func fields(source string) []string {
	return []string{source + ".name", source + ".manufacturer", source + ".model", source + ".firmware"}
}

func tcp(port uint16) probe.Endpoint { return probe.Endpoint{Protocol: "tcp", Port: port} }

func castTrigger(e probe.Evidence) bool {
	names := []string{"chromecast", "googlecast", "google cast", "google chromecast", "castv2"}
	return due(e, capability.CastInfo, castPort) &&
		(slices.Contains(e.Services, "_googlecast._tcp") ||
			slices.Contains(e.Ports, tcp(castSetupPort)) && slices.Contains(e.Ports, tcp(castControlPort)) ||
			serviceMatches(e, castPort, names...) ||
			serviceMatches(e, castControlPort, names...))
}

func airPlayTrigger(e probe.Evidence) bool {
	return due(e, capability.AirPlayInfo, airPlayPort) &&
		(slices.Contains(e.Services, "_airplay._tcp") || slices.Contains(e.Services, "_raop._tcp") ||
			serviceMatches(e, airPlayPort, "airplay", "airtunes", "raop", "apple airplay", "apple airtunes",
				"unknown airplay service?", "sonos speaker rtspd"))
}

func serviceMatches(e probe.Evidence, port uint16, names ...string) bool {
	return slices.ContainsFunc(e.ServiceNames[tcp(port)], func(s string) bool {
		s = strings.ToLower(strings.TrimSpace(s))
		return slices.ContainsFunc(names, func(name string) bool {
			return s == name || strings.HasPrefix(s, name+"/") || strings.HasPrefix(s, name+" ")
		})
	})
}

func due(e probe.Evidence, source string, port uint16) bool {
	if e.ModelUserDecided || e.State != probe.Open && !slices.Contains(e.Ports, tcp(port)) {
		return false
	}
	// An unusable reply stays quiet even when Smart Scan asks for a fresh answer.
	if age, ok := e.DeclinedAge[source]; ok && age < refreshInterval {
		return false
	}
	age, answered := e.ReplyAge[source]
	return !answered || e.IgnoreReplyWait || age >= refreshInterval
}

func skipReason(e probe.Evidence) string {
	if e.ModelUserDecided {
		return "You already made a choice about this device's model."
	}
	return ""
}

// replySummary names the model and firmware for the scan report.
func replySummary(values []probe.Value) string {
	var model, firmware string
	for _, v := range values {
		switch {
		case strings.HasSuffix(v.Capability, ".model"):
			model = v.Text
		case strings.HasSuffix(v.Capability, ".firmware"):
			firmware = ", firmware " + v.Text
		}
	}
	return model + firmware
}

type details struct {
	name, manufacturer, model, firmware string
}

func (d details) values(source string) []probe.Value {
	d.model, d.manufacturer = clean(d.model), clean(d.manufacturer)
	d.name, d.firmware = clean(d.name), clean(d.firmware)
	if !identity.ValidReportedModel(d.model) || d.manufacturer == "" || d.name == "" && d.firmware == "" {
		return nil
	}
	var values []probe.Value
	for i, text := range []string{d.name, d.manufacturer, d.model, d.firmware} {
		if text != "" {
			values = append(values, probe.Value{Capability: fields(source)[i], Text: text})
		}
	}
	return values
}

func clean(s string) string {
	const maxField = 120
	s = strings.TrimSpace(s)
	if len(s) > maxField || !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}

func decodeCast(ctx context.Context, _ probe.Target, data []byte) ([]probe.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var reply struct {
		Name         string
		BuildVersion string `json:"build_version"`
		Device       struct {
			Manufacturer string
			Model        string `json:"model_name"`
			Product      string `json:"product_name"`
			Name         string `json:"device_name"`
		} `json:"device_info"`
		Build struct {
			System string `json:"system_build_number"`
		} `json:"build_info"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, nil
	}
	return (details{
		name: cmp.Or(reply.Name, reply.Device.Name), manufacturer: reply.Device.Manufacturer,
		model:    cmp.Or(reply.Device.Model, reply.Device.Product),
		firmware: cmp.Or(reply.Build.System, reply.BuildVersion),
	}).values(capability.CastInfo), nil
}

func decodeAirPlay(ctx context.Context, _ probe.Target, data []byte) ([]probe.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, ok := parsePlist(data)
	if !ok {
		return nil, nil
	}
	return d.values(capability.AirPlayInfo), nil
}
