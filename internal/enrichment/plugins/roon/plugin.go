// Package roon collects Roon Server releases from unicast SOOD replies.
package roon

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

const (
	source          = "roon.discovery"
	discoveryPort   = 9003
	serverPort      = 9330
	refreshInterval = 7 * 24 * time.Hour
	refreshMaxAge   = 90 * 24 * time.Hour
	productID       = "roon-server"
)

// Plugin describes one read-only Roon Server discovery exchange.
func Plugin() probe.Plugin {
	return probe.Plugin{
		Name:        "Roon Server",
		Description: "Asks UDP port 9003 for the Roon Server version and build.",
		ID:          source, UDPPort: discoveryPort, AllowOpenFiltered: true,
		Reason:       "check the Roon Server version",
		HintTCPPorts: []uint16{serverPort},
		Capabilities: []string{
			source + ".port", source + ".version", source + ".build",
			source + ".tcp_port", source + ".http_port", source + ".https_port",
		},
		Trigger: trigger, Request: request, Decode: decode, SkipReason: skipReason, ReplySummary: replySummary,
	}
}

func trigger(e probe.Evidence) bool {
	if skipReason(e) != "" {
		return false
	}
	if age, replied := e.ReplyAge[source]; replied && age <= refreshMaxAge {
		return e.IgnoreReplyWait || age >= refreshInterval
	}
	return e.State == probe.Open || e.State == probe.OpenOrFiltered ||
		slices.Contains(e.Ports, probe.Endpoint{Protocol: "tcp", Port: serverPort})
}

func skipReason(e probe.Evidence) string {
	endpoint := probe.Endpoint{Protocol: "udp", Port: discoveryPort}
	for _, d := range e.SoftwareDecisions[endpoint] {
		if d.Rejected && d.ProductID == productID ||
			!d.Rejected && (d.ProductID != productID || d.HasVersion) {
			return "You already made a choice about the software on this port."
		}
	}
	return ""
}

func replySummary(values []probe.Value) string {
	for _, v := range values {
		if v.Capability == source+".version" {
			return "version " + v.Text
		}
	}
	return ""
}

func request(ctx context.Context, _ probe.Target) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A server ignores a transaction ID it saw in the last few seconds, and
	// treats all questions without one as the same transaction.
	return []byte(question + uuid.NewString()), nil
}

func decode(ctx context.Context, _ probe.Target, packet []byte) ([]probe.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fields, ok := decodeReply(packet)
	if !ok {
		return nil, nil
	}
	// Even without a parseable release the reply confirms the discovery listener.
	values := []probe.Value{{Capability: source + ".port", Text: strconv.Itoa(discoveryPort)}}
	if release := displayVersion.FindStringSubmatch(fields["display_version"]); release != nil {
		values = append(values, probe.Value{Capability: source + ".version", Text: release[1]},
			probe.Value{Capability: source + ".build", Text: release[2]})
	}
	for _, field := range []string{"tcp_port", "http_port", "https_port"} {
		text := fields[field]
		if port, err := strconv.ParseUint(text, 10, 16); err == nil && port > 0 {
			values = append(values, probe.Value{Capability: source + "." + field, Text: strconv.FormatUint(port, 10)})
		}
	}
	return values, nil
}
