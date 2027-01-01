package ubiquiti

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/enrichment/probe"
	"github.com/anstrom/scanorama/internal/identity"
)

const source = "ubiquiti.discovery"
const discoveryPort = 10001
const interfaceRefreshInterval = 7 * 24 * time.Hour
const interfaceRefreshMaxAge = 90 * 24 * time.Hour

// Plugin describes a single v1 discovery exchange. Scan scope, port state,
// socket policy and all I/O belong to the probe engine.
func Plugin() probe.Plugin {
	return probe.Plugin{
		Name:        "UniFi device",
		Description: "Asks UDP port 10001 for a discovery reply with the model and network interfaces.",
		ID:          source, UDPPort: discoveryPort, Reason: "check the UniFi model and interfaces",
		AllowOpenFiltered: true,
		Capabilities: []string{
			source + ".name", source + ".mac", source + ".platform", source + ".chipset",
			source + ".board", source + ".description", source + ".component_firmware", source + ".uptime_seconds",
			source + ".model_code",
		},
		Trigger:    trigger,
		Request:    request,
		Decode:     decode,
		SkipReason: modelSkipReason,
	}
}

// Even a known console needs current interface pairs for address links.
func trigger(e probe.Evidence) bool {
	age, participated := e.ReplyAge[source]
	participated = participated && age <= interfaceRefreshMaxAge
	if e.ModelAnswered {
		return participated && (e.IgnoreReplyWait || age >= interfaceRefreshInterval)
	}
	// A local scan has already checked the endpoint. For a new scan,
	// require a past reply or a router with a compatible adapter.
	return e.State == probe.Open || e.State == probe.OpenOrFiltered || participated ||
		e.Role == string(devicetype.Router) &&
			(!identity.KnownVendor(e.Vendor) || identity.VendorMatchesBrand(e.Vendor, "Ubiquiti"))
}

func request(ctx context.Context, _ probe.Target) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []byte{1, 0, 0, 0}, nil
}

func decode(ctx context.Context, target probe.Target, packet []byte) ([]probe.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, ok := decodeV1(packet, target.Endpoint.Addr())
	if !ok || (target.MAC != "" && !strings.EqualFold(target.MAC, d.mac)) {
		return nil, nil
	}
	var values []probe.Value
	add := func(field, value string) {
		if strings.TrimSpace(value) != "" {
			values = append(values, probe.Value{Capability: source + "." + field, Text: value})
		}
	}
	add("name", d.name)
	values = append(values, probe.Value{
		Capability: source + ".mac", Text: d.mac, Interfaces: d.consoleInterfaces(target.ConfiguredAddress),
	})
	// Platform is the common key for exact rules, including replies
	// saved before we kept the explicit model code.
	add("platform", cmp.Or(d.platform, d.model))
	add("model_code", d.model)
	add("chipset", d.chipset())
	add("board", d.board)
	add("description", d.description)
	add("component_firmware", d.firmware)
	if d.uptime != nil {
		add("uptime_seconds", strconv.FormatUint(uint64(*d.uptime), 10))
	}
	return values, nil
}

func modelSkipReason(e probe.Evidence) string {
	if e.ModelAnswered {
		return "The model is already known or was set by a user."
	}
	return ""
}
