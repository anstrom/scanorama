// Package db provides search result models for unified cross-entity search.
package db

// SearchResult represents a single search hit from any entity type.
type SearchResult struct {
	ID    string `json:"id" validate:"required"`
	Label string `json:"label" validate:"required"`
	// URL is the path and query of the UI page that opens the item.
	URL  string `json:"url" validate:"required"`
	Type string `json:"type" enums:"host,network,scan,profile" validate:"required"`
}

// SearchResults is the top-level response returned by the search endpoint.
type SearchResults struct {
	// Results holds the hits under their type: host, network, scan or profile.
	Results map[string][]SearchResult `json:"results" validate:"required"`
	Total   int                       `json:"total" validate:"required"`
}
