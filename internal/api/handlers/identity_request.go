package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/gorilla/mux"

	"github.com/anstrom/scanorama/internal/api/middleware"
	"github.com/anstrom/scanorama/internal/auth"
)

func identityCaller(ctx context.Context) (caller, role string) {
	session, _ := ctx.Value(middleware.SessionInfoKey).(*auth.SessionInfo)
	if session != nil && session.ID != "" && auth.IsSessionRole(session.Role) {
		return "session:" + session.ID, session.Role
	}
	key, _ := ctx.Value(middleware.APIKeyInfoKey).(*auth.APIKeyInfo)
	if key != nil && key.ID != "" && auth.IsSessionRole(key.Role) {
		return "database-key:" + key.ID, key.Role
	}
	if id, ok := ctx.Value(middleware.ConfigKeyIDKey).(string); ok && id != "" {
		return "config-key:" + id, auth.RoleAdmin
	}
	return "", ""
}

func writeIdentityParseError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errRequestBodyTooLarge) {
		writeError(w, r, http.StatusRequestEntityTooLarge, requestBodyTooLarge(maxRequestBodySize(r)))
		return
	}
	writeError(w, r, http.StatusBadRequest, errors.New("provide one JSON object matching the request schema"))
}

func productHostID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(mux.Vars(r)["id"])
	if err != nil || id == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, errors.New("a valid host ID is required"))
		return uuid.Nil, false
	}
	return id, true
}
