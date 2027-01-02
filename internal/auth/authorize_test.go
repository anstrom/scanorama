package auth

import (
	"net/http"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRoleCapabilities(t *testing.T) {
	lowestRole := map[string]string{
		"View inventory, scans, and profiles":                               RoleReadonly,
		"View networks, DNS zones, schedules, and server settings":          RoleReadonly,
		"Preview catalog contributions and local rules":                     RoleReadonly,
		"Run and stop scans and discovery":                                  RoleOperator,
		"Create and delete schedules, delete scans, and edit scan profiles": RoleOperator,
		"Sync DNS zones": RoleOperator,
		"Manage inventory, networks, and server settings":                                    RoleAdmin,
		"Manage webhooks and alert rules":                                                    RoleAdmin,
		"View sign-in settings and logs and manage sessions, SNMP credentials, and API keys": RoleAdmin,
	}
	assert.Len(t, roleCapabilities, len(lowestRole))
	for _, capability := range roleCapabilities {
		minimum := lowestRole[capability.description]
		assert.NotEmpty(t, minimum, capability.description)
		for _, role := range []string{RoleAdmin, RoleOperator, RoleReadonly} {
			want := roleRank[role] >= roleRank[minimum]
			assert.Equal(t, want, slices.Contains(RoleCapabilities(role), capability.description),
				"%s: %s", role, capability.description)
			for _, request := range capability.requests {
				assert.Equal(t, want, RoleAllows(role, request.method, request.path),
					"%s: %s %s", role, request.method, request.path)
			}
		}
	}
}

func TestDeviceEditPermissions(t *testing.T) {
	for _, role := range []string{RoleReadonly, RoleOperator, RoleAdmin} {
		for _, path := range []string{"/hosts/join", "/hosts/1/separate"} {
			assert.Equal(t, RoleAllows(role, http.MethodPut, "/hosts/1"), RoleAllows(role, http.MethodPost, path))
		}
	}
}

func TestRoleAllows(t *testing.T) {
	tests := []struct {
		name, role, method, path string
		want                     bool
	}{
		{"reader reads hosts", RoleReadonly, http.MethodGet, "/hosts", true},
		{"reader reads settings", RoleReadonly, http.MethodGet, "/admin/settings", true},
		{"reader cannot start a scan", RoleReadonly, http.MethodPost, "/scans/1/start", false},
		{"reader cannot delete a host", RoleReadonly, http.MethodDelete, "/hosts/1", false},
		{"reader cannot list sessions", RoleReadonly, http.MethodGet, "/auth/sessions", false},
		{"operator creates a scan", RoleOperator, http.MethodPost, "/scans", true},
		{"operator marks the inventory for an import", RoleOperator, http.MethodGet, "/scans/import/snapshot", true},
		{"operator imports a remote scan", RoleOperator, http.MethodPost, "/scans/import", true},
		{"reader cannot import a remote scan", RoleReadonly, http.MethodPost, "/scans/import", false},
		{"reader reads applicable exclusions", RoleReadonly, http.MethodGet, "/exclusions/applicable", true},
		{"operator triggers smart scan", RoleOperator, http.MethodPost, "/smart-scan/trigger-batch", true},
		{"operator edits a schedule", RoleOperator, http.MethodPut, "/schedules/1", true},
		{"operator starts discovery", RoleOperator, http.MethodPost, "/discovery/1/start", true},
		{"operator imports a remote discovery", RoleOperator, http.MethodPost, "/discovery/import", true},
		{"reader cannot import a remote discovery", RoleReadonly, http.MethodPost, "/discovery/import", false},
		{"operator discovers a network", RoleOperator, http.MethodPost, "/networks/1/discover", true},
		{"operator scans a network", RoleOperator, http.MethodPost, "/networks/1/scan", true},
		{"operator writes profiles", RoleOperator, http.MethodPost, "/profiles", true},
		{"operator cannot delete profiles", RoleOperator, http.MethodDelete, "/profiles/x", false},
		{"operator cannot edit a network", RoleOperator, http.MethodPut, "/networks/1", false},
		{"reader reads dns zones", RoleReadonly, http.MethodGet, "/dns-zones", true},
		{"reader reads dns zone records", RoleReadonly, http.MethodGet, "/dns-zones/1/records", true},
		{"reader cannot sync a dns zone", RoleReadonly, http.MethodPost, "/dns-zones/1/sync", false},
		{"operator syncs a dns zone", RoleOperator, http.MethodPost, "/dns-zones/1/sync", true},
		{"operator cannot add a dns zone", RoleOperator, http.MethodPost, "/dns-zones", false},
		{"operator cannot edit a dns zone", RoleOperator, http.MethodPut, "/dns-zones/1", false},
		{"operator cannot delete a dns zone", RoleOperator, http.MethodDelete, "/dns-zones/1", false},
		{"admin adds a dns zone", RoleAdmin, http.MethodPost, "/dns-zones", true},
		{"admin deletes a dns zone", RoleAdmin, http.MethodDelete, "/dns-zones/1", true},
		{"operator cannot tag hosts", RoleOperator, http.MethodPost, "/hosts/bulk/tags", false},
		{"operator cannot change settings", RoleOperator, http.MethodPut, "/admin/settings", false},
		{"operator cannot add webhooks", RoleOperator, http.MethodPost, "/webhooks", false},
		{"operator cannot revoke sessions", RoleOperator, http.MethodDelete, "/auth/sessions/1", false},
		{"admin changes settings", RoleAdmin, http.MethodPut, "/admin/settings", true},
		{"admin lists sessions", RoleAdmin, http.MethodGet, "/auth/sessions", true},
		{"admin deletes hosts", RoleAdmin, http.MethodDelete, "/hosts", true},
		{"admin reads webhooks", RoleAdmin, http.MethodGet, "/webhooks", true},
		{"admin reads webhook logs", RoleAdmin, http.MethodGet, "/webhooks/1/logs", true},
		{"admin reads alerts", RoleAdmin, http.MethodGet, "/alerts", true},
		{"admin reads a host's alerts", RoleAdmin, http.MethodGet, "/hosts/1/alerts", true},
		{"admin reads logs", RoleAdmin, http.MethodGet, "/admin/logs", true},
		{"admin streams logs", RoleAdmin, http.MethodGet, "/ws/logs", true},
		{"admin reads SNMP credentials", RoleAdmin, http.MethodGet, "/admin/snmp/credentials", true},
		{"admin reads API keys", RoleAdmin, http.MethodGet, "/apikeys", true},
		{"operator reads settings", RoleOperator, http.MethodGet, "/admin/settings", true},
		{"operator reads status", RoleOperator, http.MethodGet, "/admin/status", true},
		{"operator reads a host", RoleOperator, http.MethodGet, "/hosts/1", true},
		{"reader reads a host's decisions", RoleReadonly, http.MethodGet, "/hosts/1/identity/decisions", true},
		{"operator cannot decide on a host", RoleOperator, http.MethodPost, "/hosts/1/identity/decisions", false},
		{"admin decides on a host", RoleAdmin, http.MethodPost, "/hosts/1/identity/decisions", true},
		{"operator streams scans", RoleOperator, http.MethodGet, "/ws/scans", true},
		{"unknown role reads nothing", "superuser", http.MethodGet, "/hosts", false},
		{"empty role", "", http.MethodGet, "/hosts", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, RoleAllows(tt.role, tt.method, tt.path))
		})
	}
}

// TestRoleAllows_AdminOnlyReads checks every credential-bearing read for
// every role: only admin may read them.
func TestRoleAllows_AdminOnlyReads(t *testing.T) {
	paths := []string{
		"/webhooks", "/webhooks/1", "/webhooks/1/logs",
		"/alerts", "/alerts/1", "/hosts/1/alerts",
		"/admin/logs", "/ws/logs",
		"/admin/snmp/credentials",
		"/apikeys",
		"/auth/sessions",
	}
	for _, path := range paths {
		for _, role := range []string{RoleAdmin, RoleOperator, RoleReadonly} {
			t.Run(role+" GET "+path, func(t *testing.T) {
				assert.Equal(t, role == RoleAdmin, RoleAllows(role, http.MethodGet, path))
			})
		}
	}
	// Prefixes match whole segments only.
	assert.True(t, RoleAllows(RoleReadonly, http.MethodGet, "/alertsx"))
	assert.True(t, RoleAllows(RoleReadonly, http.MethodGet, "/hosts/1/scans"))
}

func TestHigherRole(t *testing.T) {
	assert.Equal(t, RoleAdmin, HigherRole(RoleReadonly, RoleAdmin))
	assert.Equal(t, RoleOperator, HigherRole(RoleOperator, RoleReadonly))
	assert.Equal(t, RoleReadonly, HigherRole("", RoleReadonly))
	assert.Equal(t, "", HigherRole("", ""))
	assert.True(t, IsSessionRole(RoleOperator))
	assert.False(t, IsSessionRole("root"))
}

func TestRefreshPermissions(t *testing.T) {
	for _, role := range []string{RoleReadonly, RoleOperator, RoleAdmin} {
		assert.True(t, RoleAllows(role, http.MethodGet, "/refresh"))
		for _, method := range []string{http.MethodPost, http.MethodDelete} {
			assert.Equal(t, RoleAllows(role, http.MethodPost, "/scans"), RoleAllows(role, method, "/refresh"), role)
		}
	}
}
