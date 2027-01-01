package capability

import (
	"regexp"
	"strings"
)

const airPlayVersionField = "osvers"
const applicationVersionField = "version"
const devialetVersionField = "firmwareVersion"
const heosVersionField = "vers"

type versionUse int

const (
	systemVersion versionUse = iota
	applicationVersion
	firmwareVersion
)

// Keep only the reviewed key for each type. TXT can contain private data.
// The key also distinguishes a Darwin generation from a public OS release.
var versionFields = map[string]struct {
	key    string
	format *regexp.Regexp
	use    versionUse
}{
	"_airplay._tcp": {
		airPlayVersionField, regexp.MustCompile(`^[1-9]\d?\.\d{1,2}(?:\.\d{1,2})?$`), systemVersion,
	},
	"_device-info._tcp":    {"osxvers", regexp.MustCompile(`^[1-9]\d?$`), systemVersion},
	"_shelly._tcp":         {"ver", decimalVersion, systemVersion},
	"_esphomelib._tcp":     {applicationVersionField, calendarVersion, applicationVersion},
	"_home-assistant._tcp": {applicationVersionField, calendarVersion, applicationVersion},
	"_homey._tcp":          {applicationVersionField, decimalVersion, applicationVersion},
	"_heos-audio._tcp":     {heosVersionField, decimalVersion, applicationVersion},
	"_devialet-http._tcp": {
		devialetVersionField, regexp.MustCompile(`^(\d{1,2}\.\d{1,3}\.\d{1,3})\.\d{1,5}$`), firmwareVersion,
	},
}

var calendarVersion = regexp.MustCompile(`^20\d{2}\.(?:[1-9]|1[012])\.\d{1,3}$`)
var decimalVersion = regexp.MustCompile(`^\d{1,2}\.\d{1,3}\.\d{1,3}$`)

// MDNSVersionKey validates a service version at the import boundary too.
func MDNSVersionKey(service, value string) string {
	field, ok := versionFields[service]
	if !ok || !field.format.MatchString(value) {
		return ""
	}
	return field.key
}

// MDNSFirmwareVersion reads a hardware release. A capture group extracts
// the public release from a validated build without changing the stored TXT.
func MDNSFirmwareVersion(fields map[string]string) string {
	field := versionFields[fields["type"]]
	if field.use != firmwareVersion {
		return ""
	}
	match := field.format.FindStringSubmatch(fields[field.key])
	switch len(match) {
	case 1:
		return match[0]
	case 2:
		return match[1]
	default:
		return ""
	}
}

// MDNSApplicationVersion reads a reviewed software release from a service.
func MDNSApplicationVersion(fields map[string]string) string {
	field := versionFields[fields["type"]]
	if field.use == applicationVersion && field.format.MatchString(fields[field.key]) {
		return fields[field.key]
	}
	return ""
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
