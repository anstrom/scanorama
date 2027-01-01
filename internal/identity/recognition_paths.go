package identity

import (
	"maps"
	"slices"
	"strconv"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

// RecognitionPath describes one way to reach a catalog product. All the
// conditions apply together, including fields from the same protocol reply.
// An answer still requires current, eligible evidence and no stronger choice.
type RecognitionPath struct {
	Source         string                 `json:"source" validate:"required"`
	Signal         string                 `json:"signal,omitempty"`
	Scope          string                 `json:"scope,omitempty"`
	Conditions     []RecognitionCondition `json:"conditions" validate:"required"`
	SuggestionOnly bool                   `json:"suggestion_only" validate:"required"`
	// ModelTable describes the list behind a model_code condition.
	ModelTable *RecognitionTable `json:"model_table,omitempty"`
}

// RecognitionTable says where a list of model codes comes from and what a code
// outside it gives.
type RecognitionTable struct {
	// Fallback is the product family for a code that is not in the list.
	Fallback string `json:"fallback" validate:"required"`
	Source   string `json:"source" validate:"required" format:"uri"`
	License  string `json:"license" validate:"required"`
	// Example carries the first code of this path. It is absent when the
	// pattern does not say what such a value looks like.
	Example string `json:"example,omitempty"`
}

// RecognitionCondition accepts any one of its values.
type RecognitionCondition struct {
	Field    string   `json:"field" validate:"required"`
	Operator string   `json:"operator" validate:"required"`
	Values   []string `json:"values" validate:"required"`
}

const (
	exactMatch        = "exact"
	modelField        = "model"
	networkName       = "network_name"
	certificateName   = "certificate_name"
	adapterMaker      = "adapter_vendor"
	certificateIssuer = "cert_issuer"
	deviceRole        = "device_type"
	reportedModel     = "reported_model"
)

func condition(field, operator string, values ...string) RecognitionCondition {
	return RecognitionCondition{Field: field, Operator: operator, Values: slices.Clone(values)}
}

func path(source string, weak bool, conditions ...RecognitionCondition) RecognitionPath {
	return RecognitionPath{Source: source, SuggestionOnly: weak, Conditions: conditions}
}

// RecognitionPaths expands reviewed names through the same fallback lookups
// used by ObservedReports, SNMP descriptions and device replies.
func (c *Catalog) RecognitionPaths(id string, rules []ProductRule) []RecognitionPath {
	paths := make([]RecognitionPath, 0)
	p := c.byID[id]
	if p == nil {
		return paths
	}
	names := make(map[string]bool)
	for i := range rules {
		rule := &rules[i]
		names[rule.Exact] = true
		match := condition(rule.Field, exactMatch, rule.Exact)
		report := path("report", false, match)
		report.Scope, report.Signal = rule.Scope, rule.Signal
		if rule.Signal == signalMDNSService {
			// An announcement is eligible only on an independently confirmed listener.
			report.Conditions = append(report.Conditions, condition("port_state", exactMatch, "open"))
		} else if capability.ReportsUDPSoftware(rule.Signal) {
			report.Source = rule.Signal
			report.Conditions = []RecognitionCondition{condition("udp_reply_port", exactMatch, rule.Exact)}
		}
		paths = append(paths, report)
		if rule.Signal == hardwareSignal && p.Model != "" {
			paths = append(paths, path("snmp", false, condition("description", exactMatch, rule.Exact)),
				path(reportedModel, false, condition(modelField, exactMatch, rule.Exact)))
		}
		if rule.Signal == signalService {
			paths = append(paths, path("banner", false, condition("product", exactMatch, rule.Exact)))
		}
	}
	if p.Kind == productcatalog.OS {
		for _, rule := range devicetype.OSCertificates() {
			if rule.Product != id {
				continue
			}
			cert := path("certificate", false, condition("open_tcp_port", exactMatch, strconv.Itoa(rule.Port)))
			for _, name := range rule.Names {
				cert.Conditions = append(cert.Conditions, condition("dns_san", exactMatch, name))
			}
			paths = append(paths, cert)
		}
		for _, name := range append([]string{p.Name}, p.Aliases...) {
			if !names[name] && c.OSTarget(name).ProductID == id {
				paths = append(paths, path("os_name", false, condition("name", exactMatch, name)))
			}
		}
	}
	return paths
}

// ModelCodes lists the reviewed codes that stand for exactly this product.
func (r *DeviceRecognition) ModelCodes(id string) []string {
	var codes []string
	for i := range r.families {
		for _, model := range r.families[i].models {
			if r.HardwareID(model.ModelMatch) == id {
				codes = append(codes, model.code)
			}
		}
	}
	for i := range r.modelCodes {
		codes = append(codes, r.modelCodes[i].codes(id)...)
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}

// RecognitionPaths reads the actual hint indexes. Picker choices include
// manual-only models and must never be used as a recognition index.
func (r *DeviceRecognition) RecognitionPaths(id string) []RecognitionPath {
	paths := make([]RecognitionPath, 0)
	for _, rule := range r.structured {
		if r.HardwareID(rule.model) != id {
			continue
		}
		m := rule.match
		reply := RecognitionPath{Source: "reply", Signal: m.Source}
		for _, field := range slices.Sorted(maps.Keys(m.Fields)) {
			reply.Conditions = append(reply.Conditions, condition(field, exactMatch, m.Fields[field]))
		}
		paths = append(paths, reply)
	}
	paths = append(paths, r.identifierPaths(id)...)
	paths = append(paths, r.modelPaths(id)...)
	for i := range r.names {
		h := &r.names[i]
		if h.Product == id {
			paths = append(paths, h.paths()...)
		}
	}
	for i := range r.modelCodes {
		paths = append(paths, r.modelCodes[i].paths(id)...)
	}
	paths = append(paths, r.brandPaths(id, networkName, r.brands)...)
	paths = append(paths, r.brandPaths(id, certificateIssuer, r.issuers)...)
	paths = append(paths, r.brandPaths(id, adapterMaker, r.adapters)...)
	for _, issuer := range slices.Sorted(maps.Keys(r.corporations)) {
		c := r.corporations[issuer]
		if c.Suggest != "" && r.HardwareID(ModelMatch{DeviceID: c.Suggest}) == id {
			paths = append(paths, path("corporation", true, condition(certificateIssuer, exactMatch, issuer),
				condition(deviceRole, exactMatch, c.DeviceType)))
		}
	}
	return paths
}

func (r *DeviceRecognition) identifierPaths(id string) []RecognitionPath {
	var paths []RecognitionPath
	for _, family := range r.families {
		if family.matchCode != nil {
			continue // the table supplies the recognition path
		}
		// ReportedFamily suggests the family alongside an unmapped code.
		// Exact codes below identify individual models instead.
		if family.deviceID == id {
			hint := path("identifier", true, condition(family.field, "regex", family.pattern.String()))
			hint.Signal = family.source
			paths = append(paths, hint)
		}
		var codes []string
		for _, model := range family.models {
			if r.HardwareID(model.ModelMatch) == id {
				codes = append(codes, model.code)
			}
		}
		if len(codes) > 0 {
			slices.Sort(codes)
			code := path("identifier", false, condition(family.field, exactMatch, codes...))
			code.Signal = family.source
			paths = append(paths, code)
		}
	}
	return paths
}

func (r *DeviceRecognition) modelPaths(id string) []RecognitionPath {
	var paths []RecognitionPath
	for _, key := range slices.Sorted(maps.Keys(r.models)) {
		matches := r.models[key]
		for _, m := range matches {
			if r.HardwareID(m) != id {
				continue
			}
			name := m.Model
			if modelKey(name) != key {
				name = r.Vendor(m.DeviceID) + " " + name
			}
			if len(matches) == 1 {
				paths = append(paths, path(reportedModel, false, condition(modelField, "normalized", name)))
			}
			label := condition(networkName, "normalized", name)
			maker := condition(adapterMaker, "brand", r.Vendor(m.DeviceID))
			if !r.ambiguous[id] {
				paths = append(paths, path("model", false, label, maker))
			}
			// Suffixes and spelling corrections never confirm hardware.
			hint := path("model", true, condition(networkName, "similar", name))
			cert := path("model", true, condition(certificateName, "similar", name))
			if len(matches) > 1 {
				hint.Conditions = append(hint.Conditions, maker)
				cert.Conditions = append(cert.Conditions, maker)
			}
			paths = append(paths, hint, cert)
		}
	}
	return paths
}

func labelCondition(field, name, pattern string) RecognitionCondition {
	if name != "" {
		return condition(field, exactMatch, name)
	}
	return condition(field, "regex", pattern)
}

func (h *nameHint) paths() []RecognitionPath {
	label := labelCondition(networkName, h.Name, h.Pattern)
	if h.RequiredOpenPort != "" {
		return []RecognitionPath{path("name", false, label,
			condition("open_port", exactMatch, h.RequiredOpenPort),
			condition(adapterMaker, "if_known_brand", append([]string{h.brand}, h.AdapterVendors...)...))}
	}
	base := path("name", !h.ConfirmFamily, label)
	if len(h.AdapterVendors) > 0 {
		base.Conditions = append(base.Conditions, condition(adapterMaker, exactMatch, h.AdapterVendors...))
	}
	if h.macGroup > 0 {
		base.Conditions = append(base.Conditions, condition("mac", "suffix_capture", "mac"))
	}
	if len(h.MACPrefixes) > 0 {
		base.Conditions = append(base.Conditions, condition("mac", "prefix", h.MACPrefixes...))
	}
	paths := []RecognitionPath{base}
	if h.OrIssuer != "" {
		alt := base
		alt.Conditions = slices.Clone(base.Conditions)
		alt.Conditions[len(alt.Conditions)-1] = condition(certificateIssuer, exactMatch, h.OrIssuer)
		paths = append(paths, alt)
	}
	if h.SuggestWithoutVendor {
		paths = append(paths, path("name", true, label))
	}
	return paths
}

func (r *DeviceRecognition) brandPaths(id, field string, index map[string][]brandHint) []RecognitionPath {
	var paths []RecognitionPath
	for _, role := range slices.Sorted(maps.Keys(index)) {
		for _, hint := range index[role] {
			if r.HardwareID(ModelMatch{DeviceID: hint.deviceID}) != id {
				continue
			}
			source := "brand"
			if field != networkName {
				source = field
			}
			makePath := func(field string) RecognitionPath {
				match := path(source, true, labelCondition(field, hint.name, hint.pattern.String()),
					condition(deviceRole, exactMatch, role))
				if len(hint.adapterVendors) > 0 {
					match.Conditions = append(match.Conditions,
						condition(adapterMaker, exactMatch, hint.adapterVendors...))
				}
				return match
			}
			match := makePath(field)
			if field == networkName {
				if hint.confirmFamily {
					if len(hint.adapterVendors) == 0 {
						paths = append(paths, makePath(field))
						match.Conditions = append(match.Conditions,
							condition(adapterMaker, "brand", r.Vendor(hint.deviceID)))
					}
					match.SuggestionOnly = false
				}
				paths = append(paths, makePath(certificateName))
			}
			paths = append(paths, match)
		}
	}
	return paths
}
