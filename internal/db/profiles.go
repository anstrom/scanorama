// Package db provides scan profile database operations for scanorama.
package db

import "github.com/lib/pq"

// ProfileFilters represents filters for listing profiles.
type ProfileFilters struct {
	ScanType string
	// Search matches any part of the name, ignoring case.
	Search    string
	SortBy    string
	SortOrder string
}

// parsePostgreSQLArray converts a scanned PostgreSQL text[] value to []string.
// The driver hands an array column scanned into an interface{} back as its
// text form ({a,b}); a value that is already a slice is converted as is.
func parsePostgreSQLArray(arrayInterface interface{}) []string {
	switch v := arrayInterface.(type) {
	case nil:
		return nil
	case []interface{}:
		result := make([]string, len(v))
		for i, item := range v {
			if s, ok := item.(string); ok {
				result[i] = s
			}
		}
		return result
	case []byte, string:
		var arr pq.StringArray
		if err := arr.Scan(v); err != nil {
			return nil
		}
		return []string(arr)
	default:
		return nil
	}
}
