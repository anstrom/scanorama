package api

import (
	"context"
	"errors"

	"github.com/anstrom/scanorama/internal/nmapexec"
)

// nmapDocsHint points an operator with an old nmap at the upgrade steps.
const nmapDocsHint = "docs/DEPLOYMENT.md#getting-a-current-nmap"

// AdminNmapInfo describes the nmap the server runs. Version is null when
// nmap is missing or its version could not be read; Outdated is true only
// for a version known to be older than RecommendedMinimum.
type AdminNmapInfo struct {
	Found              bool    `json:"found"`
	Path               string  `json:"path,omitempty" example:"/usr/bin/nmap"`
	Version            *string `json:"version" example:"7.94SVN" extensions:"x-nullable"`
	Platform           string  `json:"platform,omitempty" example:"x86_64-pc-linux-gnu"`
	Outdated           bool    `json:"outdated"`
	RecommendedMinimum string  `json:"recommended_minimum" example:"7.95"`
	Error              string  `json:"error,omitempty" example:"nmap not found in PATH"`
}

// nmapMinimum is the configured minimum nmap version.
func (s *Server) nmapMinimum() string {
	if s.config == nil {
		return nmapexec.RecommendedMinVersion
	}
	return s.config.Scanning.NmapMinimum()
}

// nmapInfo runs the server's nmap detection: nmapexec.Detect unless a test
// replaced it.
func (s *Server) nmapInfo(ctx context.Context) (nmapexec.Info, error) {
	if s.detectNmap == nil {
		return nmapexec.Detect(ctx)
	}
	return s.detectNmap(ctx)
}

// adminNmapInfo reports the nmap in PATH and whether it is outdated.
func (s *Server) adminNmapInfo(ctx context.Context) AdminNmapInfo {
	minimum := s.nmapMinimum()
	info, err := s.nmapInfo(ctx)
	out := AdminNmapInfo{
		Found:              info.Path != "",
		Path:               info.Path,
		Platform:           info.Platform,
		RecommendedMinimum: minimum,
	}
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Version = &info.Version
	out.Outdated = nmapexec.Outdated(info.Version, minimum)
	return out
}

// logNmapVersion logs the nmap scans will run, and warns when it is missing
// or older than the configured minimum. Nothing is refused: an old nmap
// still scans, with older service and OS fingerprint databases.
func (s *Server) logNmapVersion(ctx context.Context) {
	minimum := s.nmapMinimum()
	info, err := s.nmapInfo(ctx)
	switch {
	case errors.Is(err, nmapexec.ErrDisabledInTests):
		return
	case errors.Is(err, nmapexec.ErrNmapNotFound):
		s.logger.Warn("nmap not found in PATH: scans and discovery will fail until it is installed")
		return
	case err != nil:
		s.logger.Warn("Cannot read the nmap version", "path", info.Path, "error", err)
		return
	}

	attrs := []any{"path", info.Path, "version", info.Version, "platform", info.Platform,
		"compiled_with", info.CompiledWith}
	if _, ok := nmapexec.ParseVersion(info.Version); !ok {
		s.logger.Info("Using nmap with an unrecognized version; skipping the minimum version check", attrs...)
		return
	}
	if nmapexec.Outdated(info.Version, minimum) {
		s.logger.Warn("nmap is older than the recommended minimum: service and OS identification "+
			"use its older fingerprint databases",
			append(attrs, "recommended_minimum", minimum, "see", nmapDocsHint)...)
		return
	}
	s.logger.Info("Using nmap", attrs...)
}
