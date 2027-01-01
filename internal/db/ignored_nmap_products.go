package db

import (
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/identity"
)

var ignoredNmapProductArg = pq.Array(identity.IgnoredNmapProducts())

// A service reply with no named product still carries any version it reported.
func nmapProductAllowedSQL(product, ignoredProducts string) string {
	return "(" + product + " = ANY(" + ignoredProducts + "::text[])) IS NOT TRUE"
}

// Clear both fields before ranking replies so independent evidence can name the
// listener. Name-only projections can leave the fields unused.
func nmapProductFieldsSQL(ignoredProducts string) string {
	if ignoredProducts == "" {
		return "service_product, service_version"
	}
	keep := "CASE WHEN " + nmapProductAllowedSQL("service_product", ignoredProducts) + " THEN "
	return keep + "service_product END AS service_product, " + keep + "service_version END AS service_version"
}
