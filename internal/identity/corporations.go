package identity

import (
	"fmt"
	"slices"
	"strings"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// Corporation relates a device issuer to a portfolio. A platform provider's
// own brand is a fallback only, never a constraint on other manufacturers.
type Corporation struct {
	Name       string
	Issuers    []string
	DeviceType string `yaml:"device_type"`
	Brands     []string
	Suggest    string
}

func (r *DeviceRecognition) indexCorporations(entries []Corporation) error {
	r.corporations = make(map[string]Corporation)
	for _, c := range entries {
		if strings.TrimSpace(c.Name) == "" || len(c.Brands) == 0 || len(c.Issuers) == 0 ||
			!devicetype.Valid(c.DeviceType) || c.DeviceType == "unknown" {
			return fmt.Errorf("incomplete corporation %q", c.Name)
		}
		if c.Suggest != "" {
			if !slices.Contains(c.Brands, r.Vendor(c.Suggest)) || r.HardwareID(ModelMatch{DeviceID: c.Suggest}) == "" {
				return fmt.Errorf("invalid suggested brand %q", c.Suggest)
			}
		}
		for _, issuer := range c.Issuers {
			key := strings.ToLower(strings.TrimSpace(issuer))
			if key == "" || r.corporations[key].Name != "" {
				return fmt.Errorf("invalid or duplicate issuer %q", issuer)
			}
			r.corporations[key] = c
		}
	}
	return nil
}

// CorporationFor withholds ambiguous associations across endpoint certificates.
func (r *DeviceRecognition) CorporationFor(role string, issuers []string) Corporation {
	var found Corporation
	for _, issuer := range issuers {
		c, ok := r.corporations[strings.ToLower(strings.TrimSpace(issuer))]
		if !ok || c.DeviceType != role {
			continue
		}
		if found.Name != "" && found.Name != c.Name {
			return Corporation{}
		}
		found = c
	}
	return found
}
