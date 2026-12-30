package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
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
	healthCheckTimeout = 5 * time.Second
	adminDBPingTimeout = 2 * time.Second
	apiServiceNameFull = "scanorama-api"
	apiServiceName     = "scanorama"
)

// livenessHandler provides a simple liveness check endpoint.
// livenessHandler godoc
//
//	@Summary	Liveness check
//	@Description	Returns simple liveness status without dependency checks
//	@Tags	System
//	@Produce	json
//	@Success	200 {object} LivenessResponse
//	@Failure	500 {object} apihandlers.ErrorResponse
//	@Router	/liveness [get]
//	@ID	getLiveness
func (s *Server) livenessHandler(w http.ResponseWriter, r *http.Request) {
	response := LivenessResponse{
		Status:    "alive",
		Timestamp: time.Now().UTC(),
		Uptime:    time.Since(s.startTime).String(),
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(response)
}

// healthHandler provides basic health check endpoint.
// healthHandler godoc
//
//	@Summary	Health check
//	@Description	Checks database connectivity. A connection tracking warning in checks.conntrack is advisory.
//	@Tags	System
//	@Produce	json
//	@Success	200 {object} HealthResponse
//	@Success	503 {object} HealthResponse
//	@Failure	429 {object} apihandlers.ErrorResponse
//	@Failure	500 {object} apihandlers.ErrorResponse
//	@Router	/health [get]
//	@ID	getHealth
func (s *Server) healthHandler(w http.ResponseWriter, r *http.Request) {
	// A client that leaves early must not decide the result, so the check runs
	// to its own timeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), healthCheckTimeout)
	defer cancel()

	database := s.checkDatabase(ctx)
	status := "healthy"
	if database == databaseCheckFailed {
		status = "unhealthy"
	}

	response := HealthResponse{
		Status:    status,
		Timestamp: time.Now().UTC(),
		Checks:    map[string]string{"database": database},
	}
	if warning := s.conntrackWarning(); warning != "" {
		response.Checks["conntrack"] = warning
	}

	statusCode := http.StatusOK
	if status == "unhealthy" {
		statusCode = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(response)
}

// databaseCheckFailed is what the health check reports for a database it cannot
// reach. The reason is only logged.
const databaseCheckFailed = "failed"

// checkDatabase pings the database for the health check. A failure is logged
// when it starts, not for every request.
func (s *Server) checkDatabase(ctx context.Context) string {
	if s.database == nil {
		return "not configured"
	}
	err := s.database.Ping(ctx)
	if err == nil {
		s.databaseDown.Store(false)
		return "ok"
	}
	if !s.databaseDown.Swap(true) {
		s.logger.Warn("Health check could not reach the database", "error", err)
	}
	return databaseCheckFailed
}

// statusHandler provides detailed status information.
// statusHandler godoc
//
//	@Summary	System status
//	@Description	Returns detailed system status information
//	@Tags	System
//	@Produce	json
//	@Success	200 {object} StatusResponse
//	@Failure	401 {object} apihandlers.ErrorResponse
//	@Failure	429 {object} apihandlers.ErrorResponse
//	@Failure	500 {object} apihandlers.ErrorResponse
//	@Router	/status [get]
//	@ID	getStatus
func (s *Server) statusHandler(w http.ResponseWriter, r *http.Request) {
	response := StatusResponse{
		Service:   apiServiceNameFull,
		Timestamp: time.Now().UTC(),
		Uptime:    time.Since(s.startTime).String(),
		Version:   getVersion(),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

// versionHandler provides version information.
// versionHandler godoc
//
//	@Summary	Version information
//	@Description	Returns version and build information
//	@Tags	System
//	@Produce	json
//	@Success	200 {object} api.VersionResponse
//	@Failure	429 {object} apihandlers.ErrorResponse
//	@Failure	500 {object} apihandlers.ErrorResponse
//	@Router	/version [get]
//	@ID	getVersion
func (s *Server) versionHandler(w http.ResponseWriter, r *http.Request) {
	response := VersionResponse{
		Version:   getVersion(),
		Commit:    buildCommit,
		BuildTime: buildTimestamp,
		Timestamp: time.Now().UTC(),
		Service:   apiServiceName,
	}

	s.WriteJSON(w, r, http.StatusOK, response)
}

// metricsHandler provides Prometheus-style metrics.
// metricsHandler godoc
//
//	@Summary	Application metrics
//	@Description	Returns Prometheus metrics for monitoring
//	@Tags	System
//	@Produce	text/plain
//	@Success	200 {string} string
//	@Failure	401 {object} apihandlers.ErrorResponse
//	@Failure	404 {object} apihandlers.ErrorResponse
//	@Failure	500 {object} apihandlers.ErrorResponse
//	@Router	/metrics [get]
//	@ID	getMetrics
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
//
//	@Summary	Admin status
//	@Description	Returns administrative status information, including database connectivity and the nmap version
//	@Tags	Admin
//	@Produce	json
//	@Security	ApiKeyAuth
//	@Success	200 {object} api.AdminStatusResponse
//	@Failure	401 {object} apihandlers.ErrorResponse
//	@Failure	500 {object} apihandlers.ErrorResponse
//	@Router	/admin/status [get]
//	@ID	getAdminStatus
func (s *Server) adminStatusHandler(w http.ResponseWriter, r *http.Request) {
	response := AdminStatusResponse{
		AdminStatus: "active",
		Timestamp:   time.Now().UTC(),
		ServerInfo: AdminServerInfo{
			Address:      s.httpServer.Addr,
			ReadTimeout:  s.httpServer.ReadTimeout,
			WriteTimeout: s.httpServer.WriteTimeout,
		},
		Database: s.adminDatabaseInfo(r.Context()),
		Nmap:     s.adminNmapInfo(r.Context()),
	}

	s.WriteJSON(w, r, http.StatusOK, response)
}

// adminDatabaseInfo pings the database with a short timeout and reports
// whether it answered, plus the connection pool's current numbers.
func (s *Server) adminDatabaseInfo(ctx context.Context) AdminDatabaseInfo {
	if s.database == nil {
		return AdminDatabaseInfo{}
	}

	stats := s.database.Stats()
	info := AdminDatabaseInfo{
		Configured:         true,
		OpenConnections:    stats.OpenConnections,
		InUse:              stats.InUse,
		Idle:               stats.Idle,
		MaxOpenConnections: stats.MaxOpenConnections,
	}

	ctx, cancel := context.WithTimeout(ctx, adminDBPingTimeout)
	defer cancel()
	if err := s.database.Ping(ctx); err != nil {
		info.Error = err.Error()
		return info
	}
	info.Connected = true
	return info
}

// redirectToSwagger redirects to the Swagger UI.
func (s *Server) redirectToSwagger(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/swagger/index.html", http.StatusMovedPermanently)
}

// The API annotations in this file name the handlers package's error body.
var _ apihandlers.ErrorResponse

// LivenessResponse is the body of GET /liveness.
type LivenessResponse struct {
	Status    string    `json:"status" example:"alive"`
	Timestamp time.Time `json:"timestamp"`
	Uptime    string    `json:"uptime" example:"2h30m45s"`
}

// HealthResponse reports database readiness and any connection tracking warning.
type HealthResponse struct {
	Status    string            `json:"status" example:"healthy" enums:"healthy,unhealthy"`
	Timestamp time.Time         `json:"timestamp"`
	Checks    map[string]string `json:"checks"`
}

// StatusResponse is the body of GET /status.
type StatusResponse struct {
	Service   string    `json:"service" example:"scanorama-api"`
	Timestamp time.Time `json:"timestamp"`
	Uptime    string    `json:"uptime" example:"2h30m45s"`
	Version   string    `json:"version" example:"1.2.3"`
}

// VersionResponse is the body of GET /version: the running build.
type VersionResponse struct {
	Version   string    `json:"version" example:"1.2.3"`
	Commit    string    `json:"commit" example:"abc1234"`
	BuildTime string    `json:"build_time" example:"2026-01-02T15:04:05Z"`
	Timestamp time.Time `json:"timestamp"`
	Service   string    `json:"service" example:"scanorama"`
}

// AdminStatusResponse is the body of GET /admin/status.
type AdminStatusResponse struct {
	AdminStatus string            `json:"admin_status" example:"active"`
	Timestamp   time.Time         `json:"timestamp"`
	ServerInfo  AdminServerInfo   `json:"server_info"`
	Database    AdminDatabaseInfo `json:"database"`
	Nmap        AdminNmapInfo     `json:"nmap"`
}

// AdminDatabaseInfo reports whether the database answers a ping and the
// connection pool's numbers. Configured is false when the server runs
// without a database.
type AdminDatabaseInfo struct {
	Configured         bool   `json:"configured"`
	Connected          bool   `json:"connected"`
	Error              string `json:"error,omitempty" example:"dial tcp 127.0.0.1:5432: connect: connection refused"`
	OpenConnections    int    `json:"open_connections"`
	InUse              int    `json:"in_use"`
	Idle               int    `json:"idle"`
	MaxOpenConnections int    `json:"max_open_connections"`
}

// AdminServerInfo describes the HTTP listener. Timeouts are in nanoseconds.
type AdminServerInfo struct {
	Address      string        `json:"address" example:"127.0.0.1:8080"`
	ReadTimeout  time.Duration `json:"read_timeout"`
	WriteTimeout time.Duration `json:"write_timeout"`
}
