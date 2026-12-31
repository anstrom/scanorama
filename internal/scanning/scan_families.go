package scanning

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Ullaakut/nmap/v4"

	"github.com/anstrom/scanorama/internal/logging"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

type familyOutcome struct {
	name string
	run  *nmapexec.Report
	err  error
}

type mixedScanError struct {
	outcomes []familyOutcome
	cause    error
}

func (e *mixedScanError) Error() string {
	parts := make([]string, 0, len(e.outcomes))
	for _, outcome := range e.outcomes {
		if outcome.err != nil {
			parts = append(parts, fmt.Sprintf("%s failed: %s", outcome.name, outcome.err))
		} else {
			count := max(outcome.run.Stats.Hosts.Total, len(outcome.run.Hosts))
			parts = append(parts, fmt.Sprintf("%s finished: %d hosts", outcome.name, count))
		}
	}
	return strings.Join(parts, ". ")
}

func (e *mixedScanError) Unwrap() error { return e.cause }

func familyFailureMessage(message string, err error) string {
	var failed *mixedScanError
	if errors.As(err, &failed) {
		return failed.Error()
	}
	return message
}

// runScanFamilies keeps one deadline and one scan outcome through both nmap
// processes. Hostnames stay with IPv4, as when nmap resolves them without -6.
func runScanFamilies(
	ctx context.Context, config *ScanConfig,
) ([]*nmapexec.Report, nmapexec.Skipped, error) {
	v4, v6 := scanFamily(config, false), scanFamily(config, true)
	batches := []*ScanConfig{&v4, &v6}
	runs := make([]*nmapexec.Report, 0, len(batches))
	skipped := nmapexec.Skipped{Targets: make([]nmapexec.SkippedTarget, 0)}
	outcomes := make([]familyOutcome, 0, len(batches))
	var failure error
	for _, batch := range batches {
		if len(batch.Targets) == 0 {
			continue
		}
		family := "IPv4"
		if nmapexec.IsIPv6Target(batch.Targets[0]) {
			family = "IPv6"
		}
		run, warnings, err := runFamily(ctx, batch, len(outcomes) > 0)
		outcomes = append(outcomes, familyOutcome{name: family, run: run, err: err})
		if err != nil {
			failure = errors.Join(failure, err)
			continue
		}
		runs = append(runs, run)
		skipped.Merge(nmapexec.SkippedTargets(warnings))
	}
	if failure != nil && len(outcomes) > 1 {
		failure = &mixedScanError{outcomes: outcomes, cause: failure}
	}
	return runs, skipped, failure
}

func runFamily(ctx context.Context, config *ScanConfig, following bool) (*nmapexec.Report, []string, error) {
	// Leave a run that has already returned its report intact when its
	// deadline expires between families. In that case the next family fails.
	if following && ctx.Err() != nil {
		return nil, nil, context.Cause(ctx)
	}
	options, cleanup, err := scanOptionsWithExclusions(config)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
	if nmapexec.IsIPv6Target(config.Targets[0]) {
		options = append(options, nmap.WithIPv6Scanning())
	}
	run, warnings, err := nmapexec.Run(ctx, options...)
	if len(warnings) > 0 {
		logging.Warn("nmap reported warnings", "warnings", warnings)
	}
	if err == nil {
		err = nmapexec.CheckTargets(run, warnings)
	}
	return run, warnings, err
}

func scanFamily(config *ScanConfig, ipv6 bool) ScanConfig {
	batch := *config
	batch.Targets = nil
	batch.Exclusions = nil
	for _, target := range config.Targets {
		target = nmapexec.NormalizeTarget(target)
		if nmapexec.IsIPv6Target(target) == ipv6 {
			batch.Targets = append(batch.Targets, target)
		}
	}
	for _, exclusion := range config.Exclusions {
		parts := strings.Split(exclusion, ",")
		for _, part := range parts {
			part = nmapexec.NormalizeTarget(part)
			if part != "" && nmapexec.IsIPv6Target(part) == ipv6 {
				batch.Exclusions = append(batch.Exclusions, part)
			}
		}
	}
	return batch
}

// validateIPv6Size bounds IPv6 CIDRs even for direct callers that do not go
// through the API's aggregate target count check.
func validateIPv6Size(target string) error {
	prefix, ok := nmapexec.IPv6Prefix(target)
	if ok && prefix.Addr().BitLen()-prefix.Bits() > MaxTargetHostBits {
		return fmt.Errorf("IPv6 network %q is too large (largest supported network is /112)", target)
	}
	return nil
}
