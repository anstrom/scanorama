// Tests for the RBAC roles and their permission checks.

package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRole_HasPermission(t *testing.T) {
	tests := []struct {
		name        string
		role        *Role
		resource    string
		action      string
		expected    bool
		description string
	}{
		{
			name: "admin_has_all_permissions",
			role: &Role{
				Name:     RoleAdmin,
				IsActive: true,
				Permissions: map[string]interface{}{
					ResourceAll: []interface{}{PermissionAdmin},
				},
			},
			resource:    ResourceScans,
			action:      PermissionWrite,
			expected:    true,
			description: "Admin role should have all permissions",
		},
		{
			name: "readonly_has_read_permission",
			role: &Role{
				Name:     RoleReadonly,
				IsActive: true,
				Permissions: map[string]interface{}{
					ResourceScans: []interface{}{PermissionRead},
				},
			},
			resource:    ResourceScans,
			action:      PermissionRead,
			expected:    true,
			description: "Readonly role should have read permission",
		},
		{
			name: "readonly_no_write_permission",
			role: &Role{
				Name:     RoleReadonly,
				IsActive: true,
				Permissions: map[string]interface{}{
					ResourceScans: []interface{}{PermissionRead},
				},
			},
			resource:    ResourceScans,
			action:      PermissionWrite,
			expected:    false,
			description: "Readonly role should not have write permission",
		},
		{
			name: "inactive_role_no_permissions",
			role: &Role{
				Name:     RoleAdmin,
				IsActive: false,
				Permissions: map[string]interface{}{
					ResourceAll: []interface{}{PermissionAdmin},
				},
			},
			resource:    ResourceScans,
			action:      PermissionRead,
			expected:    false,
			description: "Inactive role should not have any permissions",
		},
		{
			name: "specific_resource_permission",
			role: &Role{
				Name:     RoleOperator,
				IsActive: true,
				Permissions: map[string]interface{}{
					ResourceScans: []interface{}{PermissionRead, PermissionWrite},
					ResourceHosts: []interface{}{PermissionRead},
				},
			},
			resource:    ResourceScans,
			action:      PermissionWrite,
			expected:    true,
			description: "Role should have write permission on scans",
		},
		{
			name: "no_permission_on_different_resource",
			role: &Role{
				Name:     RoleOperator,
				IsActive: true,
				Permissions: map[string]interface{}{
					ResourceScans: []interface{}{PermissionRead, PermissionWrite},
				},
			},
			resource:    ResourceHosts,
			action:      PermissionRead,
			expected:    false,
			description: "Role should not have permission on different resource",
		},
		{
			name: "wildcard_action_permission",
			role: &Role{
				Name:     "custom",
				IsActive: true,
				Permissions: map[string]interface{}{
					ResourceScans: []interface{}{PermissionAdmin},
				},
			},
			resource:    ResourceScans,
			action:      PermissionDelete,
			expected:    true,
			description: "Wildcard action should grant any permission",
		},
		{
			name: "empty_permissions",
			role: &Role{
				Name:        "empty",
				IsActive:    true,
				Permissions: map[string]interface{}{},
			},
			resource:    ResourceScans,
			action:      PermissionRead,
			expected:    false,
			description: "Empty permissions should not grant access",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.role.HasPermission(tt.resource, tt.action)
			assert.Equal(t, tt.expected, result, tt.description)
		})
	}
}

func TestDefaultRoles(t *testing.T) {
	roles := DefaultRoles()

	// Should have exactly 3 default roles
	assert.Len(t, roles, 3)

	// Check that all default roles exist
	roleNames := make(map[string]bool)
	for _, role := range roles {
		roleNames[role.Name] = true
		assert.True(t, role.IsActive)
		assert.True(t, role.IsSystem)
		assert.NotEmpty(t, role.Description)
		assert.NotNil(t, role.Permissions)
	}

	assert.True(t, roleNames[RoleAdmin])
	assert.True(t, roleNames[RoleReadonly])
	assert.True(t, roleNames[RoleOperator])

	// Test admin role
	var adminRole *Role
	for i := range roles {
		if roles[i].Name == RoleAdmin {
			adminRole = &roles[i]
			break
		}
	}
	require.NotNil(t, adminRole)
	assert.True(t, adminRole.HasPermission(ResourceScans, PermissionDelete))
	assert.True(t, adminRole.HasPermission(ResourceHosts, PermissionWrite))
	assert.True(t, adminRole.HasPermission(ResourceNetworks, PermissionAdmin))

	// Test readonly role
	var readonlyRole *Role
	for i := range roles {
		if roles[i].Name == RoleReadonly {
			readonlyRole = &roles[i]
			break
		}
	}
	require.NotNil(t, readonlyRole)
	assert.True(t, readonlyRole.HasPermission(ResourceScans, PermissionRead))
	assert.True(t, readonlyRole.HasPermission(ResourceHosts, PermissionRead))
	assert.True(t, readonlyRole.HasPermission(ResourceNetworks, PermissionRead))
	assert.False(t, readonlyRole.HasPermission(ResourceScans, PermissionWrite))
	assert.False(t, readonlyRole.HasPermission(ResourceHosts, PermissionDelete))

	// Test operator role
	var operatorRole *Role
	for i := range roles {
		if roles[i].Name == RoleOperator {
			operatorRole = &roles[i]
			break
		}
	}
	require.NotNil(t, operatorRole)
	assert.True(t, operatorRole.HasPermission(ResourceScans, PermissionWrite))
	assert.True(t, operatorRole.HasPermission(ResourceDiscovery, PermissionDelete))
	assert.True(t, operatorRole.HasPermission(ResourceHosts, PermissionRead))
	assert.False(t, operatorRole.HasPermission(ResourceHosts, PermissionWrite))
	assert.False(t, operatorRole.HasPermission(ResourceAPIKeys, PermissionRead))
}

func TestRoleConstants(t *testing.T) {
	// Test permission actions
	assert.Equal(t, "read", PermissionRead)
	assert.Equal(t, "write", PermissionWrite)
	assert.Equal(t, "delete", PermissionDelete)
	assert.Equal(t, "*", PermissionAdmin)

	// Test resources
	assert.Equal(t, "*", ResourceAll)
	assert.Equal(t, "scans", ResourceScans)
	assert.Equal(t, "hosts", ResourceHosts)
	assert.Equal(t, "networks", ResourceNetworks)
	assert.Equal(t, "profiles", ResourceProfiles)
	assert.Equal(t, "discovery", ResourceDiscovery)
	assert.Equal(t, "apikeys", ResourceAPIKeys)
	assert.Equal(t, "admin", ResourceAdmin)

	// Test role names
	assert.Equal(t, "admin", RoleAdmin)
	assert.Equal(t, "readonly", RoleReadonly)
	assert.Equal(t, "operator", RoleOperator)
}

// Benchmark tests
func BenchmarkRole_HasPermission(b *testing.B) {
	role := &Role{
		Name:     RoleAdmin,
		IsActive: true,
		Permissions: map[string]interface{}{
			ResourceAll: []interface{}{PermissionAdmin},
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		role.HasPermission(ResourceScans, PermissionRead)
	}
}
