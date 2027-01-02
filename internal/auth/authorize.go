// Package auth — role checks for web UI sessions that carry a role.
//
// An OIDC session carries one of the system roles (admin, operator,
// readonly). Every role may read; a write (POST, PUT, PATCH) or delete needs
// the matching permission on the resource the path belongs to, as granted by
// DefaultRoles. Paths that expose credentials or other users are admin-only,
// reads included (see adminOnlyPath). API keys, and sessions created from
// them, carry no role and keep their unrestricted access.
package auth

import (
	"net/http"
	"strings"
)

// systemRoles holds DefaultRoles by name.
var systemRoles = func() map[string]Role {
	m := make(map[string]Role)
	for _, r := range DefaultRoles() {
		m[r.Name] = r
	}
	return m
}()

// roleRank orders the system roles by privilege.
var roleRank = map[string]int{RoleReadonly: 1, RoleOperator: 2, RoleAdmin: 3}

// IsSessionRole reports whether role is a system role a session may carry.
func IsSessionRole(role string) bool {
	_, ok := roleRank[role]
	return ok
}

// HigherRole returns the more privileged of two roles; an unknown or empty
// role ranks below every system role.
func HigherRole(a, b string) string {
	if roleRank[b] > roleRank[a] {
		return b
	}
	return a
}

// RoleAllows reports whether a session with role may send a method request
// to path, the API path below /api/v1 (e.g. "/scans/123/start").
func RoleAllows(role, method, path string) bool {
	r, ok := systemRoles[role]
	if !ok {
		return false
	}
	if adminOnlyPath(path) {
		return role == RoleAdmin
	}
	if method == http.MethodPost {
		switch path {
		case "/local-rules/preview", "/catalog/contributions/preview":
			return true
		case "/local-rules/confirm":
			return role == RoleAdmin
		}
	}
	// DELETE stops the producer, just like a POST to a scan stop route.
	if path == "/refresh" && (method == http.MethodPost || method == http.MethodDelete) {
		return r.HasPermission(ResourceScans, PermissionWrite)
	}
	action := actionForMethod(method)
	if action == PermissionRead {
		return true
	}
	return r.HasPermission(resourceForPath(path), action)
}

// RoleCapabilities describes what a role can do on the Sign-in page. The
// relevant request for each part of a description must be allowed.
func RoleCapabilities(role string) []string {
	capabilities := make([]string, 0, len(roleCapabilities))
	for _, capability := range roleCapabilities {
		allowed := true
		for _, request := range capability.requests {
			allowed = allowed && RoleAllows(role, request.method, request.path)
		}
		if allowed {
			capabilities = append(capabilities, capability.description)
		}
	}
	return capabilities
}

type roleRequest struct{ method, path string }

var roleCapabilities = []struct {
	description string
	requests    []roleRequest
}{
	{"View inventory, scans, and profiles", []roleRequest{
		{http.MethodGet, "/hosts"}, {http.MethodGet, "/scans"}, {http.MethodGet, "/profiles"},
	}},
	{"View networks, DNS zones, schedules, and server settings", []roleRequest{
		{http.MethodGet, "/networks"}, {http.MethodGet, "/dns-zones"},
		{http.MethodGet, "/schedules"}, {http.MethodGet, "/admin/settings"},
	}},
	{"Preview catalog contributions and local rules", []roleRequest{
		{http.MethodPost, "/catalog/contributions/preview"}, {http.MethodPost, "/local-rules/preview"},
	}},
	{"Run and stop scans and discovery", []roleRequest{
		{http.MethodPost, "/scans/00000000-0000-0000-0000-000000000001/start"},
		{http.MethodPost, "/scans/00000000-0000-0000-0000-000000000001/stop"},
		{http.MethodPost, "/discovery/00000000-0000-0000-0000-000000000001/start"},
		{http.MethodPost, "/discovery/00000000-0000-0000-0000-000000000001/stop"},
	}},
	{"Create and delete schedules, delete scans, and edit scan profiles", []roleRequest{
		{http.MethodPost, "/schedules"},
		{http.MethodDelete, "/schedules/00000000-0000-0000-0000-000000000001"},
		{http.MethodDelete, "/scans/00000000-0000-0000-0000-000000000001"},
		{http.MethodPut, "/profiles/example"},
	}},
	{"Sync DNS zones", []roleRequest{
		{http.MethodPost, "/dns-zones/00000000-0000-0000-0000-000000000001/sync"},
	}},
	{"Manage inventory, networks, and server settings", []roleRequest{
		{http.MethodPost, "/hosts/bulk/tags"}, {http.MethodPost, "/networks"},
		{http.MethodPut, "/admin/settings"},
	}},
	{"Manage webhooks and alert rules", []roleRequest{
		{http.MethodGet, "/webhooks"}, {http.MethodPost, "/webhooks"},
		{http.MethodGet, "/alerts"}, {http.MethodPost, "/alerts"},
	}},
	{"View sign-in settings and logs and manage sessions and credentials", []roleRequest{
		{http.MethodGet, "/admin/sign-in"}, {http.MethodGet, "/admin/logs"},
		{http.MethodGet, "/auth/sessions"}, {http.MethodDelete, "/auth/sessions"},
		{http.MethodPut, "/admin/snmp/credentials"},
		{http.MethodDelete, "/admin/snmp/credentials/00000000-0000-0000-0000-000000000001"},
	}},
}

// adminOnlyPrefixes are path prefixes only admin may use, reads included:
// sessions list other users; webhook and alert channel URLs are bearer
// credentials, and webhook delivery logs echo them; logs may hold anything;
// SNMP credentials hold community strings; API keys are credentials.
var adminOnlyPrefixes = []string{
	"auth/sessions",
	"webhooks",
	"alerts",
	"admin/logs",
	"admin/sign-in",
	"admin/snmp",
	"ws/logs",
	"apikeys",
}

// adminOnlyPath reports paths only admin may use, reads included.
func adminOnlyPath(path string) bool {
	p := strings.Trim(path, "/")
	for _, prefix := range adminOnlyPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	// A host's alert rules carry the same channel URLs: hosts/{id}/alerts.
	segments := strings.Split(p, "/")
	const hostAlertsSegments = 3
	return len(segments) == hostAlertsSegments && segments[0] == "hosts" && segments[2] == "alerts"
}

func actionForMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return PermissionRead
	case http.MethodDelete:
		return PermissionDelete
	default:
		return PermissionWrite
	}
}

// resourceForPath maps an API path to the resource whose permission a write
// to it needs. Paths outside the scan, discovery, host, network (DNS zones
// included) and profile areas (settings, SNMP credentials, alerts, webhooks,
// sessions, anything new) belong to admin, so a new endpoint is admin-only
// for role sessions until it is mapped here.
func resourceForPath(path string) string {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	switch segments[0] {
	case "scans", "smart-scan", "schedules":
		return ResourceScans
	case "discovery":
		return ResourceDiscovery
	case "profiles":
		return ResourceProfiles
	case "hosts", "tags", "groups":
		return ResourceHosts
	case "exclusions":
		return ResourceNetworks
	case "dns-zones":
		// Syncing a zone reads its DNS server, as a discovery run probes a
		// network; changing a zone changes network configuration. Reads
		// are open: a zone's secret is never returned.
		const zoneActionSegment = 2
		if len(segments) > zoneActionSegment && segments[zoneActionSegment] == "sync" {
			return ResourceDiscovery
		}
		return ResourceNetworks
	case "networks":
		// Starting a discovery or a scan of a network is scan work, not a
		// change to the network.
		const networkActionSegment = 2
		if len(segments) > networkActionSegment {
			switch segments[networkActionSegment] {
			case "discover":
				return ResourceDiscovery
			case "scan":
				return ResourceScans
			}
		}
		return ResourceNetworks
	}
	return ResourceAdmin
}
