package identity

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

// Explicit links, never a vendor join, connect a picker to another device's
// models. Build the manual choices after recognition so an entry without a
// name rule cannot become a hostname match. Keep rule order, then catalog ID.
func (r *DeviceRecognition) indexChoices() error {
	if err := r.validateHintFamilies(); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(r.byID)) {
		p := r.byID[id]
		if p.Kind != productcatalog.Hardware {
			continue
		}
		r.vendors[id] = p.Vendor
		r.targets[ModelMatch{DeviceID: id}] = id
		if p.Model == "" {
			continue
		}
		if err := r.addChoice(id, p); err != nil {
			return err
		}
		if parent := p.Relations.Parent; parent != "" {
			if err := r.addChoice(parent, p); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *DeviceRecognition) addChoice(device string, p *productcatalog.Product) error {
	m := ModelMatch{DeviceID: device, Model: p.Model}
	if prior := r.targets[m]; prior != "" {
		if prior != p.ID {
			return fmt.Errorf("ambiguous model %q for %q", m.Model, device)
		}
		return nil
	}
	r.targets[m] = p.ID
	r.choices[device] = append(r.choices[device], p.Model)
	return nil
}

// Selection resolves an operator's exact choice in this catalog only. An
// unlisted model keeps its label and never borrows the family ID. A brand
// without a catalog entry (such as Devialet) retains just its vendor label.
// Unknown, non-hardware and out-of-catalog keys return false.
func (r *DeviceRecognition) Selection(m ModelMatch) (Hardware, bool) {
	m.Model = strings.TrimSpace(m.Model)
	// A bare picker key like "lg" does not carry the webOS TV evidence
	// required by the name rule. Only an explicit family ID selects it.
	if m.Model == "" && r.byID[m.DeviceID] == nil {
		vendor := r.Vendor(m.DeviceID)
		return Hardware{Vendor: vendor}, vendor != ""
	}
	if h, err := r.Resolve(m); err == nil {
		return h, true
	}
	vendor := r.Vendor(m.DeviceID)
	if vendor == "" {
		return Hardware{}, false
	}
	return Hardware{Vendor: vendor, Model: m.Model}, true
}

// A matching vendor is necessary but cannot authorize a join across families.
func (r *DeviceRecognition) validateHintFamilies() error {
	for match, id := range r.targets {
		p := r.byID[id]
		device := match.DeviceID
		if base := r.byID[device]; base != nil {
			if base.Kind != productcatalog.Hardware || base.Vendor != p.Vendor ||
				(base.Model != "" || p.Model == "") && id != device {
				return fmt.Errorf("incompatible device %q for %q", device, id)
			}
		}
		family := r.targets[ModelMatch{DeviceID: device}]
		parent := p.Relations.Parent
		if p.Model != "" && parent != "" && parent != device && parent != family && parent != r.brandIDs[device] {
			return fmt.Errorf("unrelated model %q for %q", id, device)
		}
	}
	return nil
}
