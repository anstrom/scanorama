package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Build information - set via SetBuildInfo, which should be called during server startup.
var (
	buildVersion   = "dev"
	buildCommit    = "none"
	buildTimestamp = "unknown"
)

// SetBuildInfo sets the build information for use in status and version handlers.
func SetBuildInfo(version, commit, buildTime string) {
	buildVersion = version
	buildCommit = commit
	buildTimestamp = buildTime
}

func getVersion() string {
	return buildVersion
}

// System handler constants.
const (
	healthCheckTimeout  = 5 * time.Second
	apiServiceNameFull  = "scanorama-api"
	apiServiceName      = "scanorama"
	apiRespKeyStatus    = "status"
	apiRespKeyTimestamp = "timestamp"
	apiRespKeyService   = "service"
	apiRespKeyVersion   = "version"
)

// livenessHandler provides a simple liveness check endpoint.
// livenessHandler godoc
func (s *Server) livenessHandler(w http.ResponseWriter, r *http.Request) {
	response := map[string]interface{}{
		apiRespKeyStatus:    "alive",
		apiRespKeyTimestamp: time.Now().UTC(),
		"uptime":            time.Since(s.startTime).String(),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response)
}

// healthHandler provides basic health check endpoint.
// healthHandler godoc
func (s *Server) healthHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
	defer cancel()

	status := "healthy"
	checks := make(map[string]string)

	// Check database
	if s.database != nil {
		if err := s.database.Ping(ctx); err != nil {
			status = "unhealthy"
			checks["database"] = "failed: " + err.Error()
		} else {
			checks["database"] = "ok"
		}
	} else {
		checks["database"] = "not configured"
	}

	response := map[string]interface{}{
		apiRespKeyStatus:    status,
		apiRespKeyTimestamp: time.Now().UTC(),
		"checks":            checks,
	}

	statusCode := http.StatusOK
	if status == "unhealthy" {
		statusCode = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(response)
}

// statusHandler provides detailed status information.
// statusHandler godoc
func (s *Server) statusHandler(w http.ResponseWriter, r *http.Request) {
	response := map[string]interface{}{
		apiRespKeyService:   apiServiceNameFull,
		apiRespKeyTimestamp: time.Now().UTC(),
		"uptime":            time.Since(s.startTime).String(),
		apiRespKeyVersion:   getVersion(),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

// versionHandler provides version information.
// versionHandler godoc
func (s *Server) versionHandler(w http.ResponseWriter, r *http.Request) {
	response := map[string]interface{}{
		apiRespKeyVersion:   getVersion(),
		"commit":            buildCommit,
		"build_time":        buildTimestamp,
		apiRespKeyTimestamp: time.Now().UTC(),
		apiRespKeyService:   apiServiceName,
	}

	s.WriteJSON(w, r, http.StatusOK, response)
}

// metricsHandler provides Prometheus-style metrics.
// metricsHandler godoc
func (s *Server) metricsHandler(w http.ResponseWriter, r *http.Request) {
	if s.prom == nil {
		http.Error(w, "metrics unavailable", http.StatusNotFound)
		return
	}
	// Serve Prometheus exposition format
	promhttp.HandlerFor(s.prom.GetRegistry(), promhttp.HandlerOpts{}).ServeHTTP(w, r)
}

// adminStatusHandler provides administrative status information.
// adminStatusHandler godoc
func (s *Server) adminStatusHandler(w http.ResponseWriter, r *http.Request) {
	response := map[string]interface{}{
		"admin_status": "active",
		"timestamp":    time.Now().UTC(),
		"server_info": map[string]interface{}{
			"address":       s.httpServer.Addr,
			"read_timeout":  s.httpServer.ReadTimeout,
			"write_timeout": s.httpServer.WriteTimeout,
		},
	}

	s.WriteJSON(w, r, http.StatusOK, response)
}

// redirectToSwagger redirects to the Swagger UI.
func (s *Server) redirectToSwagger(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
}
