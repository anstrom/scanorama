// Package auth provides role-based access control (RBAC) structures and utilities.
// This file implements the Role structure and permission management for the Scanorama API.
package auth

import "time"

// Permission actions
const (
	PermissionRead   = "read"
	PermissionWrite  = "write"
	PermissionDelete = "delete"
	PermissionAdmin  = "*" // Wildcard for all actions
)

// Resource types
const (
	ResourceAll       = "*" // Wildcard for all resources
	ResourceScans     = "scans"
	ResourceHosts     = "hosts"
	ResourceNetworks  = "networks"
	ResourceProfiles  = "profiles"
	ResourceDiscovery = "discovery"
	ResourceAPIKeys   = "apikeys"
	ResourceAdmin     = "admin"
)

// System role names
const (
	RoleAdmin    = "admin"
	RoleReadonly = "readonly"
	RoleOperator = "operator"
)

// Role represents a role in the RBAC system
type Role struct {
	ID          string                 `json:"id" db:"id"`
	Name        string                 `json:"name" db:"name" validate:"required,min=1,max=100"`
	Description string                 `json:"description,omitempty" db:"description"`
	Permissions map[string]interface{} `json:"permissions" db:"permissions"`
	IsActive    bool                   `json:"is_active" db:"is_active"`
	IsSystem    bool                   `json:"is_system" db:"is_system"`
	CreatedAt   time.Time              `json:"created_at" db:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at" db:"updated_at"`
	CreatedBy   *string                `json:"created_by,omitempty" db:"created_by"`
}

// HasPermission checks if the role has a specific permission
func (r *Role) HasPermission(resource, action string) bool {
	if !r.IsActive {
		return false
	}

	// Check for wildcard permissions (admin role)
	if r.hasWildcardPermission() {
		return true
	}

	// Check wildcard resource for specific action
	if r.hasResourcePermission(ResourceAll, action) {
		return true
	}

	// Check specific resource permissions
	return r.hasResourcePermission(resource, action)
}

// hasWildcardPermission checks if the role has admin permissions for all resources
func (r *Role) hasWildcardPermission() bool {
	actions, exists := r.Permissions[ResourceAll]
	if !exists {
		return false
	}

	actionList, ok := actions.([]interface{})
	if !ok {
		return false
	}

	for _, a := range actionList {
		if a == PermissionAdmin {
			return true
		}
	}
	return false
}

// hasResourcePermission checks if the role has specific permission for a resource
func (r *Role) hasResourcePermission(resource, action string) bool {
	actions, exists := r.Permissions[resource]
	if !exists {
		return false
	}

	actionList, ok := actions.([]interface{})
	if !ok {
		return false
	}

	for _, a := range actionList {
		actionStr, ok := a.(string)
		if !ok {
			continue
		}
		if actionStr == action || actionStr == PermissionAdmin {
			return true
		}
	}
	return false
}

// DefaultRoles returns the default system roles
func DefaultRoles() []Role {
	adminPerms := map[string]interface{}{
		ResourceAll: []interface{}{PermissionAdmin},
	}

	readonlyPerms := map[string]interface{}{
		ResourceAll: []interface{}{PermissionRead},
	}

	operatorPerms := map[string]interface{}{
		ResourceScans:     []interface{}{PermissionRead, PermissionWrite, PermissionDelete},
		ResourceDiscovery: []interface{}{PermissionRead, PermissionWrite, PermissionDelete},
		ResourceHosts:     []interface{}{PermissionRead},
		ResourceNetworks:  []interface{}{PermissionRead},
		ResourceProfiles:  []interface{}{PermissionRead, PermissionWrite},
	}

	return []Role{
		{
			Name:        RoleAdmin,
			Description: "Full administrative access to all resources",
			Permissions: adminPerms,
			IsActive:    true,
			IsSystem:    true,
			CreatedAt:   time.Now().UTC(),
			UpdatedAt:   time.Now().UTC(),
		},
		{
			Name:        RoleReadonly,
			Description: "Read-only access to all resources",
			Permissions: readonlyPerms,
			IsActive:    true,
			IsSystem:    true,
			CreatedAt:   time.Now().UTC(),
			UpdatedAt:   time.Now().UTC(),
		},
		{
			Name:        RoleOperator,
			Description: "Operational access for scans and discovery",
			Permissions: operatorPerms,
			IsActive:    true,
			IsSystem:    true,
			CreatedAt:   time.Now().UTC(),
			UpdatedAt:   time.Now().UTC(),
		},
	}
}
