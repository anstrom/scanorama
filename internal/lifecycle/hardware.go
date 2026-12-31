package lifecycle

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed hardware.yaml
var hardwareYAML []byte

type hardwareMapping struct {
	product string
	cycle   string
}

var hardware = func() map[string]hardwareMapping {
	mappings, err := decodeHardware(hardwareYAML)
	if err != nil {
		panic(err) // Invalid embedded data is a build error.
	}
	return mappings
}()

func decodeHardware(data []byte) (map[string]hardwareMapping, error) {
	var entries map[string]string
	d := yaml.NewDecoder(bytes.NewReader(data))
	if err := d.Decode(&entries); err != nil {
		return nil, err
	}
	if len(entries) == 0 || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected one nonempty hardware mapping table")
	}
	idPattern := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	mappings := make(map[string]hardwareMapping, len(entries))
	for id, key := range entries {
		product, cycle, ok := strings.Cut(key, "/")
		if !ok || !idPattern.MatchString(id) || id == gitlab || product == gitlab ||
			labels[product] == "" || !cycleName.MatchString(cycle) {
			return nil, fmt.Errorf("invalid hardware lifecycle mapping %q: %q", id, key)
		}
		mappings[id] = hardwareMapping{product, cycle}
	}
	return mappings, nil
}
