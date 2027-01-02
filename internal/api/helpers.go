// Package api — HTTP response helpers, pagination, and query parameter utilities.
package api

import (
	"net/http"

	apihandlers "github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/api/requestid"
)

// writeError logs err and writes the standard error response, the same
// {"error", "message"} body the handlers write.
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, statusCode int, err error) {
	s.logger.Error("API error",
		"request_id", requestid.FromContext(r.Context()),
		"method", r.Method,
		"path", middleware.SafeRequestPath(r),
		"status", statusCode,
		"error", err,
		"remote_addr", r.RemoteAddr,
		"client_ip", middleware.ClientIPFromRequest(r))

	apihandlers.WriteError(w, r, statusCode, err)
}

// WriteJSON writes a JSON response. Data that cannot be encoded is answered
// with a 500, see apihandlers.SendJSON.
func (s *Server) WriteJSON(w http.ResponseWriter, r *http.Request, statusCode int, data interface{}) {
	if err := apihandlers.SendJSON(w, r, statusCode, data); err != nil {
		s.logger.Error("Failed to write JSON response",
			"request_id", requestid.FromContext(r.Context()),
			"error", err,
			"path", middleware.SafeRequestPath(r),
			"method", r.Method)
	}
}
