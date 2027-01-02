package services

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

type fakeIdentityStore struct {
	hosts []*db.Host
	err   error
	asked [][]uuid.UUID
}

func (f *fakeIdentityStore) ListHostIdentities(_ context.Context, ids []uuid.UUID) ([]*db.Host, error) {
	f.asked = append(f.asked, ids)
	return f.hosts, f.err
}

func (f *fakeIdentityStore) ListHostNames(context.Context, *db.HostFilters) ([]*db.Host, error) {
	return f.hosts, f.err
}

func TestHostNamer_Matching(t *testing.T) {
	first, second, other := uuid.New(), uuid.New(), uuid.New()
	lamp, desk := "Desk Lamp", "desk"
	device := []*db.Host{{ID: first, CustomName: &lamp}, {ID: second}}
	store := &fakeIdentityStore{hosts: []*db.Host{
		{ID: first, Device: &db.Device{Members: device}},
		// The search matched something of this host that is not its name.
		{ID: other, CustomName: &desk},
	}}
	got, err := NewHostNamer(store, nil).Matching(t.Context(), "lamp")
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{first, first, second}, got)

	store.err = errors.New("down")
	_, err = NewHostNamer(store, nil).Matching(t.Context(), "lamp")
	require.Error(t, err)
}

func TestHostNamer_SetNames(t *testing.T) {
	named, unnamed, deleted := uuid.New(), uuid.New(), uuid.New()
	old := "old.example.test"
	store := &fakeIdentityStore{hosts: []*db.Host{
		{ID: named, Hostname: &old, PTRNames: []string{"new.example.test"}},
		{ID: unnamed},
	}}
	rows := make([]db.HostName, 4)

	require.NoError(t, NewHostNamer(store, nil).SetNames(context.Background(), []NamedHost{
		{ID: named, IPAddress: "192.0.2.10", Name: &rows[0]},
		{ID: unnamed, IPAddress: "192.0.2.12", Name: &rows[1]},
		{ID: named, IPAddress: "192.0.2.10", Name: &rows[2]},
		{ID: deleted, IPAddress: "192.0.2.13", Name: &rows[3]},
	}))

	assert.Equal(t, []db.HostName{
		{DisplayName: "new.example.test", DisplayNameSource: "ptr"},
		{DisplayName: "192.0.2.12", DisplayNameSource: "ip"},
		{DisplayName: "new.example.test", DisplayNameSource: "ptr"},
		{DisplayName: "192.0.2.13", DisplayNameSource: "ip"},
	}, rows)
	assert.Equal(t, [][]uuid.UUID{{named, unnamed, deleted}}, store.asked, "one lookup, each host once")
}

func TestHostNamer_SetNames_NoRowsNoLookup(t *testing.T) {
	store := &fakeIdentityStore{}
	require.NoError(t, NewHostNamer(store, nil).SetNames(context.Background(), nil))
	assert.Empty(t, store.asked)
}

func TestHostNamer_SetNames_Error(t *testing.T) {
	failed := errors.New("connection lost")
	err := NewHostNamer(&fakeIdentityStore{err: failed}, nil).SetNames(context.Background(),
		[]NamedHost{{ID: uuid.New(), IPAddress: "192.0.2.10", Name: &db.HostName{}}})
	assert.ErrorIs(t, err, failed)
}

// A handler that was not given a namer must fail, not show every host by its
// address.
func TestHostNamer_SetNames_NilNamer(t *testing.T) {
	var namer *HostNamer
	assert.Error(t, namer.SetNames(context.Background(),
		[]NamedHost{{ID: uuid.New(), IPAddress: "192.0.2.10", Name: &db.HostName{}}}))
}

func TestOtherHostNamesJoinedDevice(t *testing.T) {
	first := &db.Host{CustomName: new("Desk"), PTRNames: []string{"first.example.test", "SECOND.example.test."}}
	second := &db.Host{CustomName: new("Lab"), CertDNSNames: []string{"second.example.test"}}
	host := &db.Host{Device: &db.Device{Members: []*db.Host{first, second}}}
	display := HostDisplayName(host, DefaultIdentityRankOrder)
	require.Equal(t, "Desk", display.Name)
	assert.Equal(t, []OtherName{
		{Name: "Lab", Sources: []string{"custom"}},
		{Name: "second.example.test", Sources: []string{"cert", "ptr"}},
		{Name: "first.example.test", Sources: []string{"ptr"}},
	}, OtherHostNames(host, display.Name, DefaultIdentityRankOrder))
}
