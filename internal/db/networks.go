// Package db provides network and discovery-related database operations for scanorama.
package db

// DiscoveryFilters represents filters for listing discovery jobs.
type DiscoveryFilters struct {
	Status string
	Method string
}
