package products

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"

	"github.com/anstrom/scanorama/internal/devicetype"
)

type compiledBrandHint struct {
	productID string
	pattern   *regexp.Regexp
}

func brandLabelPattern(pattern string) string {
	return `\A(?i:` + pattern + `)\z`
}

func validateBrandHints(hints []BrandHint) error {
	for i, hint := range hints {
		if !devicetype.Valid(hint.DeviceType) || hint.DeviceType == string(devicetype.Unknown) {
			return fmt.Errorf("brand_hints[%d].device_type: expected a known device type", i)
		}
		// Validate the input on its own so it cannot escape the enclosing group.
		if _, err := syntax.Parse(hint.Pattern, syntax.Perl); err != nil {
			return fmt.Errorf("brand_hints[%d].pattern: %w", i, err)
		}
		if _, err := syntax.Parse(brandLabelPattern(hint.Pattern), syntax.Perl); err != nil {
			return fmt.Errorf("brand_hints[%d].pattern: %w", i, err)
		}
	}
	return nil
}

func indexBrandHints(definitions []Definition) map[string][]compiledBrandHint {
	index := make(map[string][]compiledBrandHint)
	for i := range definitions {
		definition := &definitions[i]
		for _, hint := range definition.BrandHints {
			index[hint.DeviceType] = append(index[hint.DeviceType], compiledBrandHint{
				productID: definition.ID,
				pattern:   regexp.MustCompile(brandLabelPattern(hint.Pattern)),
			})
		}
	}
	return index
}

// MatchBrandName returns the unique product ID matching the known device type
// and the leftmost label of the name. No match or conflicting IDs return empty.
func (c *Catalog) MatchBrandName(deviceType, name string) string {
	label, _, _ := strings.Cut(strings.TrimSpace(name), ".")
	if label == "" {
		return ""
	}
	var productID string
	for _, hint := range c.brandHints[deviceType] {
		if !hint.pattern.MatchString(label) {
			continue
		}
		if productID != "" && productID != hint.productID {
			return ""
		}
		productID = hint.productID
	}
	return productID
}
