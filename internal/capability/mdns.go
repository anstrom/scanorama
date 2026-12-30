package capability

import (
	"regexp"
	"strings"
)

const airPlayVersionField = "osvers"
const applicationVersionField = "version"

// Keep only the reviewed key for each type. TXT can contain private data.
// The key also distinguishes a Darwin generation from a public OS release.
var versionFields = map[string]struct {
	key    string
	format *regexp.Regexp
}{
	"_airplay._tcp":        {airPlayVersionField, regexp.MustCompile(`^[1-9]\d?\.\d{1,2}(?:\.\d{1,2})?$`)},
	"_device-info._tcp":    {"osxvers", regexp.MustCompile(`^[1-9]\d?$`)},
	"_shelly._tcp":         {"ver", regexp.MustCompile(`^\d{1,2}\.\d{1,3}\.\d{1,3}$`)},
	"_esphomelib._tcp":     {applicationVersionField, calendarVersion},
	"_home-assistant._tcp": {applicationVersionField, calendarVersion},
}

var calendarVersion = regexp.MustCompile(`^20\d{2}\.(?:[1-9]|1[012])\.\d{1,3}$`)

// MDNSVersionKey validates a service version at the import boundary too.
func MDNSVersionKey(service, value string) string {
	field, ok := versionFields[service]
	if !ok || len(value) > 11 || !field.format.MatchString(value) {
		return ""
	}
	return field.key
}

// MDNSTXTVersion rejects ambiguous keys and never truncates an invalid value
// into what looks like a valid release.
func MDNSTXTVersion(service string, fields []string) string {
	field, ok := versionFields[service]
	if !ok {
		return ""
	}
	var version string
	for _, pair := range fields {
		key, value, _ := strings.Cut(pair, "=")
		if strings.EqualFold(key, field.key) {
			if version != "" || MDNSVersionKey(service, value) == "" {
				return ""
			}
			version = value
		}
	}
	return version
}
