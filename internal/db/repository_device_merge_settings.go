package db

import (
	"slices"
	"strings"
)

// Device tags follow valid_device_tags in migration 080.
const maxMergedDeviceTags = 100

// Setting groups a merge cannot combine, as named in DeviceMergePreview.Conflicts.
const (
	mergeConflictNotes = "notes"
	mergeConflictTags  = "tags"
	mergeConflictType  = "manual_device_type"
	mergeConflictOS    = "manual_os"
)

// combineDeviceSettings keeps every target value and fills each empty group
// from the source. A group set differently on both sides is a conflict for
// the operator to resolve first. Within an agreeing classification the
// target's reason wins and the source's fills a missing one. Tags are the
// union, target order first.
func combineDeviceSettings(src, dst DeviceSettings) (out DeviceSettings, conflicts []string) {
	out = dst
	conflicts = make([]string, 0)
	groups := []struct {
		name  string
		merge func(src DeviceSettings, out *DeviceSettings) bool
	}{
		{mergeConflictNotes, mergeNotes},
		{mergeConflictTags, mergeTags},
		{mergeConflictType, mergeDeviceType},
		{mergeConflictOS, mergeOS},
	}
	for _, g := range groups {
		if !g.merge(src, &out) {
			conflicts = append(conflicts, g.name)
		}
	}
	return out, conflicts
}

// Each merge function reports whether the group combined without conflict.

func mergeNotes(src DeviceSettings, out *DeviceSettings) bool {
	switch {
	case !hasText(src.Notes):
	case !hasText(out.Notes):
		out.Notes = src.Notes
	case strings.TrimSpace(*src.Notes) != strings.TrimSpace(*out.Notes):
		return false
	}
	return true
}

func mergeTags(src DeviceSettings, out *DeviceSettings) bool {
	tags := slices.Clone(out.Tags)
	if tags == nil {
		tags = make([]string, 0, len(src.Tags))
	}
	for _, tag := range src.Tags {
		if !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	out.Tags = tags
	return len(tags) <= maxMergedDeviceTags
}

func mergeDeviceType(src DeviceSettings, out *DeviceSettings) bool {
	switch {
	case src.ManualDeviceType == nil:
	case out.ManualDeviceType == nil:
		out.ManualDeviceType, out.ManualDeviceTypeReason = src.ManualDeviceType, src.ManualDeviceTypeReason
	case *src.ManualDeviceType != *out.ManualDeviceType:
		return false
	case !hasText(out.ManualDeviceTypeReason):
		out.ManualDeviceTypeReason = src.ManualDeviceTypeReason
	}
	return true
}

func mergeOS(src DeviceSettings, out *DeviceSettings) bool {
	switch {
	case src.ManualOSFamily == nil:
	case out.ManualOSFamily == nil:
		out.ManualOSFamily, out.ManualOSName = src.ManualOSFamily, src.ManualOSName
		out.ManualOSVersion, out.ManualOSReason = src.ManualOSVersion, src.ManualOSReason
	case !sameText(src.ManualOSFamily, out.ManualOSFamily) || !sameText(src.ManualOSName, out.ManualOSName) ||
		!sameText(src.ManualOSVersion, out.ManualOSVersion):
		return false
	case !hasText(out.ManualOSReason):
		out.ManualOSReason = src.ManualOSReason
	}
	return true
}

func hasText(s *string) bool {
	return s != nil && strings.TrimSpace(*s) != ""
}

func sameText(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}
