// Package capability describes reviewed outputs shared by collection,
// inventory and recognition. Only compiled code can extend the registry.
package capability

import (
	"maps"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// Output describes a reviewed value. ParserRef is an opaque provenance
// reference, never a callable name.
type Output struct {
	ParserRef string
	Signal    string
}

// StoredFact is one value attributed to a capability ID in Source.
type StoredFact struct {
	Source    string
	ParserRef string
	Value     string
	// Interfaces accompanies a console MAC. Only Value is a recognition input.
	Interfaces map[netip.Addr]string `json:",omitempty"`
}

// A source may report multiple named fields in the same reply. Only a
// reviewed host-level source may supply evidence for hardware suggestions.
type source struct {
	hardware    bool
	udpSoftware bool
	fields      map[string]Output
}

var standalone = map[string]Output{
	"http.title": {ParserRef: "enrichment.extractHTTPTitle", Signal: "http_title"},
}

const discoveryV1 = "ubiquiti.discovery.v1"
const roonDiscoveryV1 = "roon.discovery.v1"

const modelField = "model"
const portField = "port"
const firmwareField = "firmware"

const mdnsDeviceV1 = "mdns.device.v1"
const mdnsServiceV1 = "mdns.service.v1"
const hueInfoV1 = "hue.info.http.v1"

const (
	CastInfo    = "cast.info"
	AirPlayInfo = "airplay.info"
	HueInfo     = "hue.info"
)

// ReportsDeviceInformation identifies direct model and firmware sources.
func ReportsDeviceInformation(id string) bool {
	return id == CastInfo || id == AirPlayInfo || id == HueInfo
}

func deviceInformation(parser string) source {
	return source{hardware: true, fields: map[string]Output{
		"name": {ParserRef: parser}, "manufacturer": {ParserRef: parser},
		modelField: {ParserRef: parser}, firmwareField: {ParserRef: parser},
	}}
}

var sources = map[string]source{
	CastInfo:    deviceInformation("cast.info.http.v1"),
	AirPlayInfo: deviceInformation("airplay.info.http.v1"),
	HueInfo: {
		hardware: true,
		fields: map[string]Output{
			modelField:    {ParserRef: hueInfoV1},
			firmwareField: {ParserRef: hueInfoV1},
			"api_version": {ParserRef: hueInfoV1},
		},
	},
	"hp.printer": {
		hardware: true,
		fields: map[string]Output{
			modelField:    {ParserRef: "hp.printer.ipp.v1"},
			firmwareField: {ParserRef: "hp.printer.ipp.v1"},
		},
	},
	"mdns.service": {
		fields: map[string]Output{
			"type":                  {ParserRef: mdnsServiceV1},
			portField:               {ParserRef: mdnsServiceV1},
			modelField:              {ParserRef: mdnsServiceV1},
			airPlayVersionField:     {ParserRef: mdnsServiceV1},
			"ver":                   {ParserRef: mdnsServiceV1},
			applicationVersionField: {ParserRef: mdnsServiceV1},
			devialetVersionField:    {ParserRef: mdnsServiceV1},
			heosVersionField:        {ParserRef: mdnsServiceV1},
		},
	},
	"mdns.device": {
		hardware: true,
		fields: map[string]Output{
			modelField:          {ParserRef: mdnsDeviceV1},
			portField:           {ParserRef: mdnsDeviceV1},
			airPlayVersionField: {ParserRef: mdnsDeviceV1},
			"osxvers":           {ParserRef: mdnsDeviceV1},
		},
	},
	"ubiquiti.discovery": {
		hardware: true,
		fields: map[string]Output{
			"name":               {ParserRef: discoveryV1},
			"mac":                {ParserRef: discoveryV1},
			"platform":           {ParserRef: discoveryV1},
			"model_code":         {ParserRef: discoveryV1},
			"chipset":            {ParserRef: discoveryV1},
			"board":              {ParserRef: discoveryV1},
			"description":        {ParserRef: discoveryV1},
			"component_firmware": {ParserRef: discoveryV1},
			"uptime_seconds":     {ParserRef: discoveryV1},
		},
	},
	"roon.discovery": {
		udpSoftware: true,
		fields: map[string]Output{
			portField:    {ParserRef: roonDiscoveryV1},
			"version":    {ParserRef: roonDiscoveryV1},
			"build":      {ParserRef: roonDiscoveryV1},
			"tcp_port":   {ParserRef: roonDiscoveryV1},
			"http_port":  {ParserRef: roonDiscoveryV1},
			"https_port": {ParserRef: roonDiscoveryV1},
		},
	},
}

// IDs lists public capabilities only, independently of test fixtures.
func IDs() []string {
	ids := slices.Collect(maps.Keys(standalone))
	for id, s := range sources {
		for field := range s.fields {
			ids = append(ids, id+"."+field)
		}
	}
	slices.Sort(ids)
	return ids
}

// Lookup returns provenance metadata for a capability ID.
func Lookup(id string) (Output, bool) {
	if output, ok := standalone[id]; ok {
		return output, true
	}
	sep := strings.LastIndexByte(id, '.')
	if sep <= 0 {
		return Output{}, false
	}
	return Field(id[:sep], id[sep+1:])
}

// Field requires a binding to this specific source. Standalone outputs
// such as HTTP titles are never inputs to structured rules.
func Field(sourceID, field string) (Output, bool) {
	out, ok := lookupSource(sourceID).fields[field]
	return out, ok
}

// ReportsHardware distinguishes device evidence from endpoint-only sources.
func ReportsHardware(sourceID string) bool {
	return lookupSource(sourceID).hardware
}

// ReportsUDPSoftware identifies reviewed sources that answer directly on a UDP listener.
func ReportsUDPSoftware(sourceID string) bool {
	return lookupSource(sourceID).udpSoftware
}

func lookupSource(id string) source {
	if testing.Testing() {
		switch id {
		case "lab.device", "lab.second", "lab.service":
			return source{hardware: id != "lab.service", fields: fixtureFields}
		}
	}
	return sources[id]
}

const fixtureParser = "lab.decode.v1"

var fixtureFields = map[string]Output{
	"platform": {ParserRef: fixtureParser},
	"chipset":  {ParserRef: fixtureParser},
	"board":    {ParserRef: fixtureParser},
}
