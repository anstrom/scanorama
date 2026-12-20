//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeviceSettingsFollowDevice(t *testing.T) {
	ctx := t.Context()
	f := newMoveFixture(t)
	repo := NewDeviceRepository(f.database)
	before := hostHistorySnapshot(ctx, t, f.database, f.old)
	tags := []string{"office", "lease,2026"}
	name, notes := "Laptop", "Property of IT"
	typ, typeReason := "laptop", "Inventory"
	family, osName, version, osReason := "Linux", "Debian", "13", "Asset record"
	updated, err := repo.UpdateDevice(ctx, f.device, UpdateDeviceInput{
		Name: &name, Notes: &notes, Tags: &tags, ManualDeviceType: &typ, ManualDeviceTypeReason: &typeReason,
		ManualOSFamily: &family, ManualOSName: &osName, ManualOSVersion: &version, ManualOSReason: &osReason,
	})
	require.NoError(t, err)
	assert.Equal(t, tags, updated.Tags)
	assert.Equal(t, &typeReason, updated.ManualDeviceTypeReason)
	assert.Equal(t, &osName, updated.ManualOSName)
	assert.Equal(t, &version, updated.ManualOSVersion)
	assert.Equal(t, &osReason, updated.ManualOSReason)
	move := f.save(t)
	detail, err := repo.GetDeviceDetail(ctx, f.device)
	require.NoError(t, err)
	assert.Equal(t, *updated, detail.Device)
	require.Len(t, detail.Hosts, 2)
	assert.Equal(t, before, hostHistorySnapshot(ctx, t, f.database, f.old))
	next, err := NewHostRepository(f.database).GetHost(ctx, move.HostID)
	require.NoError(t, err)
	assert.Empty(t, next.Tags)
	assert.Nil(t, next.DeviceTypeSource)
	assert.Nil(t, next.OSFamily)
	list, err := repo.ListDevices(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, tags, list[0].Tags)
	assert.Equal(t, &typ, list[0].ManualDeviceType)
	assert.Equal(t, &family, list[0].ManualOSFamily)
	assert.Equal(t, 2, list[0].HostCount)
	require.NoError(t, repo.DetachHost(ctx, f.device, f.old))
	require.NoError(t, repo.DetachHost(ctx, f.device, move.HostID))
	replacement, err := repo.CreateDevice(ctx, CreateDeviceInput{Name: "Other"})
	require.NoError(t, err)
	require.NoError(t, repo.AttachHost(ctx, replacement.ID, move.HostID))
	other, err := repo.GetDevice(ctx, replacement.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{}, other.Tags)
	assert.Nil(t, other.ManualDeviceType)
	assert.Nil(t, other.ManualOSFamily)
	offline, err := repo.GetDevice(ctx, f.device)
	require.NoError(t, err)
	assert.Equal(t, updated, offline)
}

func TestDeviceSettingsPartialUpdate(t *testing.T) {
	ctx := t.Context()
	f := newMoveFixture(t)
	repo := NewDeviceRepository(f.database)
	f.exec(t, `UPDATE devices SET tags='{lab}',manual_device_type='printer',manual_device_type_reason='Old',
        manual_os_family='Linux',manual_os_name='Ubuntu',manual_os_version='22',manual_os_reason='Previous'`)
	typ, family, unset := "unknown", "Windows", "unset"
	got, err := repo.UpdateDevice(ctx, f.device, UpdateDeviceInput{ManualDeviceType: &typ, ManualOSFamily: &family})
	require.NoError(t, err)
	assert.Equal(t, &typ, got.ManualDeviceType)
	assert.Nil(t, got.ManualDeviceTypeReason)
	assert.Equal(t, &family, got.ManualOSFamily)
	assert.Nil(t, got.ManualOSName)
	assert.Nil(t, got.ManualOSVersion)
	assert.Nil(t, got.ManualOSReason)
	assert.Equal(t, []string{"lab"}, got.Tags)
	got, err = repo.UpdateDevice(ctx, f.device, UpdateDeviceInput{Tags: &[]string{}, ManualDeviceType: &unset})
	require.NoError(t, err)
	assert.Equal(t, []string{}, got.Tags)
	assert.Nil(t, got.ManualDeviceType)
	assert.Equal(t, &family, got.ManualOSFamily)
	got, err = repo.UpdateDevice(ctx, f.device, UpdateDeviceInput{ManualOSFamily: &unset})
	require.NoError(t, err)
	assert.Nil(t, got.ManualOSFamily)
	assert.Equal(t, "Laptop", got.Name)
}
