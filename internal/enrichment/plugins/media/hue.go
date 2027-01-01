package media

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

const (
	huePort       = 80
	hueModel      = capability.HueInfo + ".model"
	hueFirmware   = capability.HueInfo + ".firmware"
	hueAPIVersion = capability.HueInfo + ".api_version"
)

func Hue() probe.Plugin {
	return probe.Plugin{
		ID: capability.HueInfo, Name: "Hue bridge information", Reason: "check the Hue bridge information",
		Description: "Asks TCP port 80 over HTTP for the bridge's model, software version and API version. " +
			"It reads /api/config once without signing in.",
		HTTP:         probe.HTTPRequest{Port: huePort, Path: "/api/config"},
		HintTCPPorts: []uint16{huePort},
		Capabilities: []string{hueModel, hueFirmware, hueAPIVersion},
		Trigger:      hueTrigger,
		Decode:       decodeHue,
		SkipReason:   skipReason,
		ReplySummary: func(values []probe.Value) string {
			return values[0].Text + ", software version " + values[1].Text
		},
	}
}

func hueTrigger(e probe.Evidence) bool {
	return due(e, capability.HueInfo, huePort) &&
		(slices.Contains(e.Services, "_hue._tcp") ||
			serviceMatches(e, huePort, "philips hue wireless lighting bridge") ||
			slices.ContainsFunc(e.HTTPTitles[tcp(huePort)], func(title string) bool {
				// This title is part of nmap's Hue bridge HTTP fingerprint.
				return strings.EqualFold(strings.TrimSpace(title), "hue personal wireless lighting")
			}))
}

var hueBuildNumber = regexp.MustCompile(`^\d+$`)
var hueVersionNumber = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func decodeHue(ctx context.Context, _ probe.Target, data []byte) ([]probe.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Unmarshal only the three fields used by the inventory.
	var reply struct {
		Model   string `json:"modelid"`
		Build   string `json:"swversion"`
		Version string `json:"apiversion"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, nil
	}
	model, build, api := clean(reply.Model), clean(reply.Build), clean(reply.Version)
	if !identity.ValidReportedModel(model) || !hueBuildNumber.MatchString(build) ||
		!hueVersionNumber.MatchString(api) {
		return nil, nil
	}
	return []probe.Value{
		{Capability: hueModel, Text: model},
		{Capability: hueFirmware, Text: build},
		{Capability: hueAPIVersion, Text: api},
	}, nil
}
