package scanning

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Ullaakut/nmap/v4"
)

// Keep the value well below Linux's per-argument limit, including on hosts
// with 4 KiB pages. Small lists retain their existing inline representation.
const maxInlineExclusions = 64 * 1024

func scanOptionsWithExclusions(config *ScanConfig) ([]nmap.Option, func(), error) {
	if len(strings.Join(config.Exclusions, ",")) < maxInlineExclusions {
		return buildScanOptions(config), func() {}, nil
	}

	file, err := os.CreateTemp("", "scanorama-nmap-exclusions-*.txt")
	if err != nil {
		return nil, nil, fmt.Errorf("create nmap exclusion file: %w", err)
	}
	remove := func() { _ = os.Remove(file.Name()) }

	// CreateTemp opens the file with mode 0600. Close it before nmap opens it.
	_, writeErr := file.WriteString(strings.Join(config.Exclusions, "\n") + "\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		remove()
		return nil, nil, fmt.Errorf("write nmap exclusion file: %w", err)
	}

	cfg := *config
	cfg.Exclusions = nil
	return append(buildScanOptions(&cfg), nmap.WithTargetExclusionInput(file.Name())), remove, nil
}
