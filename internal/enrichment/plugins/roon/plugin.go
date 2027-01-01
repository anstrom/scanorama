// Package roon collects Roon Server releases from unicast SOOD replies.
package roon

import (
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"time"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

const (
	source          = "roon.discovery"
	discoveryPort   = 9003
	serverPort      = 9330
	refreshInterval = 7 * 24 * time.Hour
	refreshMaxAge   = 90 * 24 * time.Hour
	productID       = "roon-server"
	queryKey        = "query_service_id"
)

// Plugin describes one read-only Roon Server discovery exchange.
func Plugin() probe.Plugin {
	return probe.Plugin{
		ID: source, UDPPort: discoveryPort, AllowOpenFiltered: true,
		Reason:       "check the Roon Server version",
		HintTCPPorts: []uint16{serverPort},
		Capabilities: []string{
			source + ".port", source + ".version", source + ".build",
			source + ".tcp_port", source + ".http_port", source + ".https_port",
		},
		Trigger: trigger, Request: request, Decode: decode,
	}
}

func trigger(e probe.Evidence) bool {
	endpoint := probe.Endpoint{Protocol: "udp", Port: discoveryPort}
	for _, d := range e.SoftwareDecisions[endpoint] {
		if d.Rejected && d.ProductID == productID ||
			!d.Rejected && (d.ProductID != productID || d.HasVersion) {
			return false
		}
	}
	if age, replied := e.ReplyAge[source]; replied && age <= refreshMaxAge {
		return age >= refreshInterval
	}
	return e.State == probe.Open || e.State == probe.OpenOrFiltered ||
		slices.Contains(e.Ports, probe.Endpoint{Protocol: "tcp", Port: serverPort})
}

func request(ctx context.Context, _ probe.Target) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	packet := append([]byte(queryHeader), byte(len(queryKey)))
	packet = append(packet, queryKey...)
	packet = binary.BigEndian.AppendUint16(packet, uint16(len(serverServiceID)))
	return append(packet, serverServiceID...), nil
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
