package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRouteLabel(t *testing.T) {
	tests := map[string]string{
		"/api/v1/networks/" + uuidID:                     "/api/v1/networks/{id}",
		"/api/v1/hosts/" + uuidID + "/tags":              "/api/v1/hosts/{id}/tags",
		"/api/v1/hosts/{id}/mac-conflicts/{mac}/resolve": "/api/v1/hosts/{id}/mac-conflicts/{mac}/resolve",
		"/api/v1/ports/{port:[0-9]+}":                    "/api/v1/ports/{port}",
		"/api/v1/networks/stats":                         "/api/v1/networks/stats",
	}
	for tmpl, want := range tests {
		assert.Equal(t, want, routeLabel(tmpl), tmpl)
	}
}
