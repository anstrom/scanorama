package db

import "strings"

// NormalizeHostTag returns the form a host tag is stored and compared in:
// lowercase, without surrounding whitespace. A blank tag becomes "".
func NormalizeHostTag(tag string) string {
	return strings.ToLower(strings.TrimSpace(tag))
}

// NormalizeHostTags normalizes each tag and drops blank and repeated ones,
// keeping the order. It is the only rule for host tags: every HostRepository
// method that takes tags from a caller applies it, and migration 084 applied
// it to the tags stored before. SQL therefore only compares tags exactly; it
// must not fold or trim them, as lower() depends on the database's locale. The
// result is never nil: the tags column refuses NULL.
func NormalizeHostTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		if tag = NormalizeHostTag(tag); tag != "" && !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	return out
}
