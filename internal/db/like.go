package db

import "strings"

// likeEscaper escapes LIKE's escape character and wildcards. PostgreSQL's
// LIKE and ILIKE use backslash as the escape character by default, so the
// escaped text matches itself literally without an ESCAPE clause.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// EscapeLike escapes s for use inside a LIKE or ILIKE pattern, so that a
// '%' or '_' typed by a user is matched literally instead of as a wildcard.
func EscapeLike(s string) string {
	return likeEscaper.Replace(s)
}

// containsPattern returns a LIKE pattern that matches s anywhere in a value.
func containsPattern(s string) string {
	return "%" + EscapeLike(s) + "%"
}
