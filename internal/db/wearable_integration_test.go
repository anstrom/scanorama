//go:build integration

package db

import (
	"testing"

	"github.com/anstrom/scanorama/internal/devicetype"
)

func TestWearableDeviceTypeConstraint(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	id := f.host("192.0.2.42")
	for _, typ := range devicetype.All() {
		f.exec("UPDATE hosts SET device_type = $2 WHERE id = $1", id, typ)
	}
	f.exec("UPDATE hosts SET device_type = 'wearable' WHERE id = $1", id)
}
