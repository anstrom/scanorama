// Package productrules contains the trusted, weighted recognition catalog.
// Only reviewed, embedded YAML definitions can supply points. Community definitions are
// evaluated independently in products and cannot contribute a second score.
package productrules

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/structured"
)

// Type is a host device type. The set is fixed and mirrored by the CHECK
// constraint in migration 007_virtual_machine.sql.
type Type string

// The device types. Unknown is assigned when no type scores above Threshold.
// Appliance covers household appliances (washers, ovens, fridges, robot
// vacuums), Climate heating, cooling and ventilation, and Energy EV
// chargers, solar inverters, home batteries and energy meters. SmartHome
// keeps hubs, bridges, plugs and voice assistants.
const (
	Router         Type = "router"
	Switch         Type = "switch"
	AccessPoint    Type = "access_point"
	Firewall       Type = "firewall"
	Server         Type = "server"
	Workstation    Type = "workstation"
	Laptop         Type = "laptop"
	VirtualMachine Type = "virtual_machine"
	Hypervisor     Type = "hypervisor"
	NAS            Type = "nas"
	Printer        Type = "printer"
	Camera         Type = "camera"
	Phone          Type = "phone"
	Tablet         Type = "tablet"
	Wearable       Type = "wearable"
	TVMedia        Type = "tv_media"
	Appliance      Type = "appliance"
	Climate        Type = "climate"
	Energy         Type = "energy"
	IoT            Type = "iot"
	SmartHome      Type = "smart_home"
	GameConsole    Type = "game_console"
	VoIP           Type = "voip"
	ClusterAddress Type = "cluster_address"
	ServiceAddress Type = "service_address"
	Unknown        Type = "unknown"
)

// Rule tables for the classifier. Each entry adds points to one or more types
// when its signal is present. Weights are tuned so that one strong signal
// (a printer-only port, a camera vendor, a RouterOS banner) clears Threshold
// alone, while weak or ambiguous signals (Linux, SSH, an Apple MAC) need
// corroboration from another source.

// Weights maps a device type to the points a matching rule adds.
type Weights map[Type]int

// Catalog groups rules by how the device classifier consumes them.
// Slice order is significant for equal-point evidence and first matches.
type Catalog struct {
	Platforms            []PlatformRule
	Version              int
	PhysicalNamePoints   int `yaml:"physical_name_points"`
	ComponentPoints      int `yaml:"component_points"`
	Guest                GuestRules
	PhysicalNames        []string `yaml:"physical_names"`
	MacModelPoints       int      `yaml:"mac_model_points"`
	NodePorts            []string `yaml:"node_ports"`
	NodePoints           int      `yaml:"node_points"`
	LockdownPort         string   `yaml:"lockdown_port"`
	MacOSPattern         string   `yaml:"macos_pattern"`
	MacPoints            int      `yaml:"mac_points"`
	OpenWrt              OpenWrtRules
	Vendor               []KeywordRule
	CertIssuer           []KeywordRule `yaml:"cert_issuer"`
	Text                 []KeywordRule
	Title                []KeywordRule
	Structured           []StructuredRule
	OSFamilyExclude      map[string]string  `yaml:"os_family_exclude"`
	OSFamily             map[string]Weights `yaml:"os_family"`
	OSClass              map[string]Weights `yaml:"os_class"`
	Port                 map[string]Weights
	Category             map[string]Weights
	MDNS                 map[string]Weights
	MDNSHints            map[string]Weights  `yaml:"mdns_hints"`
	MDNSHardwareServices []string            `yaml:"mdns_hardware_services"`
	MDNSModelKeys        map[string][]string `yaml:"mdns_model_keys"`
	OID                  []OIDRule
	MacModels            map[string]Type `yaml:"mac_models"`
	MDNSModel            []PatternRule   `yaml:"mdns_model"`
	Hostname             []PatternRule
}

// StructuredID is a trusted identifier. YAML must supply a string explicitly.
type StructuredID string

func (id *StructuredID) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
		return fmt.Errorf("expected a string structured rule ID")
	}
	*id = StructuredID(node.Value)
	return nil
}

// StructuredRule scores a conjunction of fields from one protocol reply.
type StructuredRule struct {
	ID    StructuredID
	Match structured.Match
	Add   Weights
}

// KeywordRule matches whole words (whole names for certificate issuers), case-insensitively.
type KeywordRule struct {
	Keywords         []string
	Exclude          []string `json:",omitempty"`
	IncludesText     []string `yaml:"includes_text" json:",omitempty"`
	IncludesHostname []string `yaml:"includes_hostname" json:",omitempty"`
	Add              Weights
	Hardware         string `json:",omitempty"`
}

// PatternRule is a case-insensitive expression for a model or hostname.
type PatternRule struct {
	Pattern  string
	Add      Weights
	Hardware string `json:",omitempty"`
}

// OIDRule matches a sysObjectID. Only the longest prefix applies.
type OIDRule struct {
	Prefix string
	Add    Weights
}

// GuestRules describes the signals used to distinguish a guest from a VIP.
type GuestRules struct {
	OSFamilies      []string `yaml:"os_families"`
	OSPoints        int      `yaml:"os_points"`
	Points          int
	SSH             string
	WebPorts        []string `yaml:"web_ports"`
	HostPorts       []string `yaml:"host_ports"`
	HostCategories  []string `yaml:"host_categories"`
	WebBanners      []string `yaml:"web_banners"`
	GuestPrefixes   []string `yaml:"guest_prefixes"`
	VirtualPrefixes []string `yaml:"virtual_prefixes"`
	NICPoints       int      `yaml:"nic_points"`
	ServicePoints   int      `yaml:"service_points"`
}

type OpenWrtRules struct {
	Title       string
	OS          string
	Banner      string
	RouterPorts []string `yaml:"router_ports"`
	Points      int
}

//go:embed device.yaml
var deviceRules []byte

//go:embed services.yaml
var serviceRules []byte

// Builtin returns a fresh catalog. Bad embedded data is a build defect.
func Builtin() Catalog {
	var c Catalog
	if err := decode(deviceRules, &c); err != nil {
		panic(fmt.Errorf("device.yaml: %w", err))
	}
	if err := c.loadMDNSHints(); err != nil {
		panic(fmt.Errorf("device.yaml: %w", err))
	}
	if err := c.validate(); err != nil {
		panic(fmt.Errorf("device.yaml: %w", err))
	}
	return c
}

func decode(data []byte, target any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected one YAML document")
	}
	return nil
}

// typeOrder lists every type in tie-break order: when two types score the same,
// the one listed first wins. More specific kinds come before generic ones
// (a NAS is also a server; a laptop is also a workstation).
var typeOrder = []Type{
	Printer, Camera, NAS, Hypervisor, Firewall, Router, AccessPoint, Switch,
	VoIP, GameConsole, TVMedia, Appliance, Climate, Energy, SmartHome, IoT, Wearable, Phone, Tablet, Laptop,
	Workstation, Server, VirtualMachine, ClusterAddress, ServiceAddress, Unknown,
}

// TypeOrder returns the classifier tie-break order.
func TypeOrder() []Type { return slices.Clone(typeOrder) }

// PlatformRule describes a possible platform at an address. All ports must match.
type PlatformRule struct {
	OSProduct   string `yaml:"os_product"`
	Certificate []string
	Name        string
	Role        string
	OSFamily    string `yaml:"os_family"`
	Ports       []string
}
