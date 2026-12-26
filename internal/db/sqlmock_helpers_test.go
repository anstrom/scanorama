package db

import (
	"regexp"
	"strings"
)

// exactSQL returns a sqlmock pattern that matches query and nothing else,
// ignoring differences in whitespace. Use it where a test must pin the whole
// statement: any change to the SQL then has to be made in the test too.
func exactSQL(query string) string {
	return "^" + regexp.QuoteMeta(strings.Join(strings.Fields(query), " ")) + "$"
}

func strPtr(s string) *string { return &s }
