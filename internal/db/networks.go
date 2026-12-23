// Package db provides network and discovery-related database operations for scanorama.
package db

// DiscoveryFilters represents filters for listing discovery jobs.
type DiscoveryFilters struct {
	Status string
	Method string
	// Unresolved restricts the list to discoveries that failed in the last 24
	// hours, leaving out those a user stopped and those that a later completed
	// discovery of the same network made up for.
	Unresolved bool
}
