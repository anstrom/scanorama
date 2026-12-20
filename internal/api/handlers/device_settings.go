package handlers

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/osfamily"
)

const (
	unsetDeviceSetting = "unset"
	maxDeviceName      = 255
)

// A classification is replaced together with its details. In particular a
// reason cannot be left attached to a different choice by a partial edit.
func validateDeviceUpdate(input *db.UpdateDeviceInput) error {
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" || utf8.RuneCountInString(name) > maxDeviceName {
			return fmt.Errorf("device name must contain 1 to %d characters", maxDeviceName)
		}
		input.Name = &name
	}
	if input.Tags != nil {
		tags := normaliseTags(*input.Tags)
		if len(tags) != len(*input.Tags) {
			return fmt.Errorf("device tags cannot be blank")
		}
		if err := validateTagList(tags); err != nil {
			return err
		}
		input.Tags = &tags
	}
	return validateDeviceClassification(input)
}

func validateDeviceClassification(input *db.UpdateDeviceInput) error {
	if input.ManualDeviceType == nil || *input.ManualDeviceType == unsetDeviceSetting {
		if input.ManualDeviceTypeReason != nil {
			return fmt.Errorf("a type reason requires a device type")
		}
	} else if !devicetype.Valid(*input.ManualDeviceType) {
		return fmt.Errorf("unknown device type")
	}
	if input.ManualOSFamily == nil || *input.ManualOSFamily == unsetDeviceSetting {
		if input.ManualOSName != nil || input.ManualOSVersion != nil || input.ManualOSReason != nil {
			return fmt.Errorf("OS details require an OS family")
		}
	} else {
		family, ok := osfamily.Known(*input.ManualOSFamily)
		if !ok {
			return fmt.Errorf("unknown OS family")
		}
		input.ManualOSFamily = &family
	}
	return validateDeviceText(input)
}

func validateDeviceText(input *db.UpdateDeviceInput) error {
	for _, item := range []struct {
		name  string
		value *string
		limit int
	}{
		{"device type reason", input.ManualDeviceTypeReason, maxOverrideReasonLength},
		{"OS reason", input.ManualOSReason, maxOverrideReasonLength},
		{"OS name", input.ManualOSName, maxOSInfoLength},
		{"OS version", input.ManualOSVersion, maxOSVersionLength},
	} {
		if item.value == nil {
			continue
		}
		*item.value = strings.TrimSpace(*item.value)
		if utf8.RuneCountInString(*item.value) > item.limit {
			return fmt.Errorf("%s too long (max %d characters)", item.name, item.limit)
		}
	}
	return nil
}
