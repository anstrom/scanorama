package services

import (
	"bytes"
	"context"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	appcrypto "github.com/anstrom/scanorama/internal/crypto"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/enrichment/dnszone"
	"github.com/anstrom/scanorama/internal/errors"
)

// fakeDNSZoneRepo wires only the methods a test needs.
type fakeDNSZoneRepo struct {
	getWithSecretFn func(ctx context.Context, id uuid.UUID) (*db.DNSZoneWithSecret, error)
	createFn        func(ctx context.Context, in db.DNSZoneInput) (*db.DNSZone, error)
	updateFn        func(ctx context.Context, id uuid.UUID, prepare db.DNSZoneUpdateFunc) (*db.DNSZone, error)
	listDueFn       func(ctx context.Context) ([]uuid.UUID, error)
	replaceFn       func(ctx context.Context, id uuid.UUID, version int64, serial *int64,
		recs []db.DNSZoneRecordInput) (*db.DNSZoneSyncStats, error)
	recordErrorFn func(ctx context.Context, id uuid.UUID, version int64, msg string) error
}

func (f *fakeDNSZoneRepo) List(context.Context, db.DNSZoneFilter) ([]*db.DNSZone, error) {
	return nil, nil
}
func (f *fakeDNSZoneRepo) Get(context.Context, uuid.UUID) (*db.DNSZone, error) { return nil, nil }
func (f *fakeDNSZoneRepo) GetWithSecret(ctx context.Context, id uuid.UUID) (*db.DNSZoneWithSecret, error) {
	return f.getWithSecretFn(ctx, id)
}
func (f *fakeDNSZoneRepo) Create(ctx context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
	return f.createFn(ctx, in)
}
func (f *fakeDNSZoneRepo) Update(
	ctx context.Context, id uuid.UUID, prepare db.DNSZoneUpdateFunc,
) (*db.DNSZone, error) {
	return f.updateFn(ctx, id, prepare)
}
func (f *fakeDNSZoneRepo) Delete(context.Context, uuid.UUID) error { return nil }
func (f *fakeDNSZoneRepo) ListDueForSync(ctx context.Context) ([]uuid.UUID, error) {
	return f.listDueFn(ctx)
}
func (f *fakeDNSZoneRepo) ReplaceZoneRecords(
	ctx context.Context, id uuid.UUID, version int64, serial *int64, recs []db.DNSZoneRecordInput,
) (*db.DNSZoneSyncStats, error) {
	return f.replaceFn(ctx, id, version, serial, recs)
}
func (f *fakeDNSZoneRepo) RecordSyncError(ctx context.Context, id uuid.UUID, version int64, msg string) error {
	return f.recordErrorFn(ctx, id, version, msg)
}
func (f *fakeDNSZoneRepo) ListZoneRecords(
	context.Context, uuid.UUID, db.DNSZoneRecordFilter, int, int,
) ([]*db.DNSZoneRecord, int64, error) {
	return nil, 0, nil
}

// fakeSyncer is a ZoneSyncer whose Sync a test supplies.
type fakeSyncer struct {
	syncFn func(ctx context.Context, zone *db.DNSZoneWithSecret) (*dnszone.SyncResult, error)
}

func (f *fakeSyncer) Validate(zone *db.DNSZoneWithSecret) error {
	return dnszone.NewAXFRSyncer().Validate(zone)
}

func (f *fakeSyncer) Sync(ctx context.Context, zone *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
	return f.syncFn(ctx, zone)
}

const validTSIGKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

func newDNSZoneTestService(repo *fakeDNSZoneRepo, syncer *fakeSyncer) *DNSZoneService {
	reg := dnszone.DefaultRegistry()
	if syncer != nil {
		reg[db.DNSZoneProviderAXFR] = syncer
	}
	return NewDNSZoneService(repo, reg, slog.New(slog.DiscardHandler))
}

func validInput() db.DNSZoneInput {
	return db.DNSZoneInput{
		Name: " Lab ", ZoneName: "Lab.Example.COM.", Provider: db.DNSZoneProviderAXFR,
		Config:  db.DNSZoneConfig{Server: " ns1.lab:53 "},
		Enabled: true, SyncIntervalMinutes: 60,
	}
}

func TestDNSZoneService_CreateZone(t *testing.T) {
	var stored db.DNSZoneInput
	repo := &fakeDNSZoneRepo{createFn: func(_ context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
		stored = in
		return &db.DNSZone{ID: uuid.New(), Name: in.Name}, nil
	}}
	svc := newDNSZoneTestService(repo, nil)

	_, err := svc.CreateZone(context.Background(), validInput())
	require.NoError(t, err)
	assert.Equal(t, "Lab", stored.Name)
	assert.Equal(t, "lab.example.com", stored.ZoneName)
	assert.Equal(t, "ns1.lab:53", stored.Config.Server)

	tests := []struct {
		name    string
		mutate  func(in *db.DNSZoneInput)
		wantErr string
	}{
		{"no name", func(in *db.DNSZoneInput) { in.Name = "  " }, "name is required"},
		{"bad zone name", func(in *db.DNSZoneInput) { in.ZoneName = "bad name" }, "not a valid DNS name"},
		{"interval too short", func(in *db.DNSZoneInput) { in.SyncIntervalMinutes = 3 }, "sync_interval_minutes"},
		{"interval too long", func(in *db.DNSZoneInput) { in.SyncIntervalMinutes = 100000 }, "sync_interval_minutes"},
		{"AXFR settings on Azure", func(in *db.DNSZoneInput) { in.Provider = db.DNSZoneProviderAzureDNS }, "AXFR"},
		{"unknown provider", func(in *db.DNSZoneInput) { in.Provider = "route53" }, "not supported"},
		{"provider config", func(in *db.DNSZoneInput) { in.Config.Server = "" }, "config.server is required"},
		{"tsig without secret", func(in *db.DNSZoneInput) { in.Config.TSIGName = "k" }, "needs a secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := validInput()
			tt.mutate(&in)
			_, err := svc.CreateZone(context.Background(), in)
			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}

	t.Run("manual-only interval", func(t *testing.T) {
		in := validInput()
		in.SyncIntervalMinutes = 0
		_, err := svc.CreateZone(context.Background(), in)
		assert.NoError(t, err)
	})
}

func TestDNSZoneService_UpdateZone(t *testing.T) {
	id := uuid.New()
	storedSecret := validTSIGKey
	var storedSecretErr error
	var stored db.DNSZoneInput
	repo := &fakeDNSZoneRepo{
		// Like the repository: prepare runs against the locked zone.
		updateFn: func(_ context.Context, _ uuid.UUID, prepare db.DNSZoneUpdateFunc) (*db.DNSZone, error) {
			current := &db.DNSZone{ID: id, Provider: db.DNSZoneProviderAXFR}
			in, err := prepare(current, func() (string, error) { return storedSecret, storedSecretErr })
			if err != nil {
				return nil, err
			}
			stored = in
			return &db.DNSZone{ID: id, Name: in.Name}, nil
		},
	}
	svc := newDNSZoneTestService(repo, nil)
	tsig := validInput()
	tsig.Config.TSIGName = "xfr-key"

	t.Run("omitted secret validates against the stored one", func(t *testing.T) {
		_, err := svc.UpdateZone(context.Background(), id, tsig)
		require.NoError(t, err)
		assert.Equal(t, "Lab", stored.Name, "the stored input is the normalized one")
		assert.Equal(t, "lab.example.com", stored.ZoneName)
		assert.Empty(t, stored.Secret, "an omitted secret keeps the stored one")
	})

	t.Run("undecryptable stored secret asks for a new one", func(t *testing.T) {
		storedSecretErr = fmt.Errorf("%w: cipher: message authentication failed", db.ErrDNSZoneSecretDecrypt)
		defer func() { storedSecretErr = nil }()
		_, err := svc.UpdateZone(context.Background(), id, tsig)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
		assert.Contains(t, err.Error(), "re-enter the secret")

		in := tsig
		in.Secret = validTSIGKey
		_, err = svc.UpdateZone(context.Background(), id, in)
		assert.NoError(t, err, "a new secret replaces the undecryptable one")
	})

	t.Run("no stored secret fails tsig validation", func(t *testing.T) {
		storedSecret = ""
		defer func() { storedSecret = validTSIGKey }()
		_, err := svc.UpdateZone(context.Background(), id, tsig)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	})

	t.Run("clearing the secret of a tsig zone fails", func(t *testing.T) {
		in := tsig
		in.ClearSecret = true
		_, err := svc.UpdateZone(context.Background(), id, in)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	})

	t.Run("secret and clear_secret together fail", func(t *testing.T) {
		in := tsig
		in.Secret, in.ClearSecret = validTSIGKey, true
		_, err := svc.UpdateZone(context.Background(), id, in)
		assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	})

	t.Run("missing zone is not found", func(t *testing.T) {
		repo.updateFn = func(context.Context, uuid.UUID, db.DNSZoneUpdateFunc) (*db.DNSZone, error) {
			return nil, errors.ErrNotFound("dns_zone")
		}
		_, err := svc.UpdateZone(context.Background(), id, tsig)
		assert.True(t, errors.IsNotFound(err))
	})
}

func zoneWithSecret(id uuid.UUID) func(context.Context, uuid.UUID) (*db.DNSZoneWithSecret, error) {
	return func(context.Context, uuid.UUID) (*db.DNSZoneWithSecret, error) {
		return &db.DNSZoneWithSecret{DNSZone: db.DNSZone{
			ID: id, ZoneName: "lab.example.com", Provider: db.DNSZoneProviderAXFR,
			Config:  db.DNSZoneConfig{Server: "ns1.lab"},
			Enabled: true, SyncIntervalMinutes: 60, ConfigVersion: 1,
		}}, nil
	}
}

func TestDNSZoneService_SyncZone_Success(t *testing.T) {
	id := uuid.New()
	serial := int64(42)
	var stored []db.DNSZoneRecordInput
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: zoneWithSecret(id),
		replaceFn: func(
			_ context.Context, _ uuid.UUID, version int64, s *int64, recs []db.DNSZoneRecordInput,
		) (*db.DNSZoneSyncStats, error) {
			assert.Equal(t, int64(1), version, "the records are stored for the version the sync read")
			assert.Equal(t, serial, *s)
			stored = recs
			return &db.DNSZoneSyncStats{RecordCount: len(recs), MatchedHosts: 1}, nil
		},
	}
	syncer := &fakeSyncer{syncFn: func(context.Context, *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		return &dnszone.SyncResult{Serial: &serial, Records: []dnszone.Record{
			{
				FQDN: "h.lab.example.com", Type: dnszone.TypeA, Value: "10.0.0.1",
				ResolvedIP: netip.MustParseAddr("10.0.0.1"),
			},
			{FQDN: "lab.example.com", Type: dnszone.TypeTXT, Value: "hello"},
		}}, nil
	}}

	sum, err := newDNSZoneTestService(repo, syncer).SyncZone(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, id, sum.ZoneID)
	assert.Equal(t, 2, sum.RecordCount)
	assert.Equal(t, 1, sum.MatchedHosts)
	assert.Equal(t, serial, *sum.Serial)
	require.Len(t, stored, 2)
	assert.Equal(t, "10.0.0.1", stored[0].ResolvedIP)
	assert.Empty(t, stored[1].ResolvedIP)
}

func TestDNSZoneService_SyncZone_ProviderFailureIsStored(t *testing.T) {
	id := uuid.New()
	var recorded string
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: zoneWithSecret(id),
		recordErrorFn: func(ctx context.Context, _ uuid.UUID, version int64, msg string) error {
			assert.NoError(t, ctx.Err(), "the error is stored even after the sync's context ends")
			assert.Equal(t, int64(1), version)
			recorded = msg
			return nil
		},
	}
	syncer := &fakeSyncer{syncFn: func(ctx context.Context, _ *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		<-ctx.Done()
		return nil, stderrors.New("zone transfer refused")
	}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := newDNSZoneTestService(repo, syncer).SyncZone(ctx, id)
	require.ErrorIs(t, err, ErrDNSZoneSyncFailed)
	assert.Contains(t, err.Error(), "zone transfer refused")
	assert.Equal(t, "zone transfer refused", recorded)
}

func TestDNSZoneService_SyncZone_UnsupportedStoredProvider(t *testing.T) {
	id := uuid.New()
	recorded := false
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: func(context.Context, uuid.UUID) (*db.DNSZoneWithSecret, error) {
			return &db.DNSZoneWithSecret{DNSZone: db.DNSZone{ID: id, Provider: "unknown"}}, nil
		},
		recordErrorFn: func(context.Context, uuid.UUID, int64, string) error { recorded = true; return nil },
	}
	_, err := newDNSZoneTestService(repo, nil).SyncZone(context.Background(), id)
	assert.ErrorIs(t, err, ErrDNSZoneSyncFailed)
	assert.True(t, recorded)
}

func TestDNSZoneService_SyncZone_NotFound(t *testing.T) {
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: func(context.Context, uuid.UUID) (*db.DNSZoneWithSecret, error) {
			return nil, errors.ErrNotFound("dns_zone")
		},
	}
	_, err := newDNSZoneTestService(repo, nil).SyncZone(context.Background(), uuid.New())
	assert.True(t, errors.IsNotFound(err))
}

func TestDNSZoneService_SyncZone_StoreFailure(t *testing.T) {
	id := uuid.New()
	var recorded string
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: zoneWithSecret(id),
		replaceFn: func(
			context.Context, uuid.UUID, int64, *int64, []db.DNSZoneRecordInput,
		) (*db.DNSZoneSyncStats, error) {
			return nil, stderrors.New("disk full")
		},
		recordErrorFn: func(_ context.Context, _ uuid.UUID, _ int64, msg string) error { recorded = msg; return nil },
	}
	syncer := &fakeSyncer{syncFn: func(context.Context, *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		return &dnszone.SyncResult{}, nil
	}}
	_, err := newDNSZoneTestService(repo, syncer).SyncZone(context.Background(), id)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrDNSZoneSyncFailed)
	assert.Equal(t, "storing the synced records failed", recorded, "database details stay out of last_error")
}

func TestDNSZoneService_SyncZone_OneAtATimePerZone(t *testing.T) {
	id := uuid.New()
	started, release := make(chan struct{}), make(chan struct{})
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: zoneWithSecret(id),
		replaceFn: func(
			context.Context, uuid.UUID, int64, *int64, []db.DNSZoneRecordInput,
		) (*db.DNSZoneSyncStats, error) {
			return &db.DNSZoneSyncStats{}, nil
		},
	}
	syncer := &fakeSyncer{syncFn: func(context.Context, *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		close(started)
		<-release
		return &dnszone.SyncResult{}, nil
	}}
	svc := newDNSZoneTestService(repo, syncer)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := svc.SyncZone(context.Background(), id)
		assert.NoError(t, err)
	}()
	<-started

	_, err := svc.SyncZone(context.Background(), id)
	assert.True(t, errors.IsConflict(err), "got %v", err)

	close(release)
	wg.Wait()

	// Done: the zone syncs again.
	syncer.syncFn = func(context.Context, *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		return &dnszone.SyncResult{}, nil
	}
	_, err = svc.SyncZone(context.Background(), id)
	assert.NoError(t, err)
}

func TestDNSZoneService_SyncZone_Timeout(t *testing.T) {
	id := uuid.New()
	repo := &fakeDNSZoneRepo{
		getWithSecretFn: zoneWithSecret(id),
		recordErrorFn:   func(context.Context, uuid.UUID, int64, string) error { return nil },
	}
	syncer := &fakeSyncer{syncFn: func(ctx context.Context, _ *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	svc := newDNSZoneTestService(repo, syncer)
	svc.syncTimeout = 20 * time.Millisecond

	_, err := svc.SyncZone(context.Background(), id)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestDNSZoneService_SyncDue(t *testing.T) {
	failing, healthy := uuid.New(), uuid.New()
	var synced []uuid.UUID
	repo := &fakeDNSZoneRepo{
		listDueFn: func(context.Context) ([]uuid.UUID, error) { return []uuid.UUID{failing, healthy}, nil },
		getWithSecretFn: func(ctx context.Context, id uuid.UUID) (*db.DNSZoneWithSecret, error) {
			return zoneWithSecret(id)(ctx, id)
		},
		replaceFn: func(
			_ context.Context, id uuid.UUID, _ int64, _ *int64, _ []db.DNSZoneRecordInput,
		) (*db.DNSZoneSyncStats, error) {
			synced = append(synced, id)
			return &db.DNSZoneSyncStats{}, nil
		},
		recordErrorFn: func(context.Context, uuid.UUID, int64, string) error { return nil },
	}
	syncer := &fakeSyncer{syncFn: func(_ context.Context, z *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		if z.ID == failing {
			return nil, stderrors.New("refused")
		}
		return &dnszone.SyncResult{}, nil
	}}
	svc := newDNSZoneTestService(repo, syncer)

	require.NoError(t, svc.SyncDue(context.Background()))
	assert.Equal(t, []uuid.UUID{healthy}, synced, "a failing zone does not stop the others")

	repo.listDueFn = func(context.Context) ([]uuid.UUID, error) { return nil, stderrors.New("db down") }
	assert.Error(t, svc.SyncDue(context.Background()))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	synced = nil
	repo.listDueFn = func(context.Context) ([]uuid.UUID, error) { return []uuid.UUID{healthy}, nil }
	require.NoError(t, svc.SyncDue(ctx))
	assert.Empty(t, synced, "a stopped loop syncs nothing more")
}

// zoneStore is a fake repository holding zones and enforcing config versions
// as the real one does: an update bumps the version and clears
// last_attempted_at, and a sync's writes for an older version store nothing.
type zoneStore struct {
	mu      sync.Mutex
	zones   map[uuid.UUID]*db.DNSZoneWithSecret
	records map[uuid.UUID][]db.DNSZoneRecordInput
}

func newZoneStore(zones ...db.DNSZoneWithSecret) *zoneStore {
	st := &zoneStore{
		zones:   make(map[uuid.UUID]*db.DNSZoneWithSecret),
		records: make(map[uuid.UUID][]db.DNSZoneRecordInput),
	}
	for i := range zones {
		z := zones[i]
		st.zones[z.ID] = &z
	}
	return st
}

func (st *zoneStore) get(id uuid.UUID) db.DNSZoneWithSecret {
	st.mu.Lock()
	defer st.mu.Unlock()
	return *st.zones[id]
}

func staleConfig() error {
	return errors.WrapScanError(errors.CodeConflict, "dns_zone conflict: settings changed", db.ErrDNSZoneConfigChanged)
}

func (st *zoneStore) repo() *fakeDNSZoneRepo {
	return &fakeDNSZoneRepo{
		getWithSecretFn: func(_ context.Context, id uuid.UUID) (*db.DNSZoneWithSecret, error) {
			z := st.get(id)
			return &z, nil
		},
		updateFn: func(_ context.Context, id uuid.UUID, prepare db.DNSZoneUpdateFunc) (*db.DNSZone, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			z := st.zones[id]
			current := z.DNSZone
			in, err := prepare(&current, func() (string, error) { return z.Secret, nil })
			if err != nil {
				return nil, err
			}
			z.ZoneName, z.Config = in.ZoneName, in.Config
			z.Enabled, z.SyncIntervalMinutes = in.Enabled, in.SyncIntervalMinutes
			z.LastAttemptedAt = nil
			z.ConfigVersion++
			updated := z.DNSZone
			return &updated, nil
		},
		replaceFn: func(
			_ context.Context, id uuid.UUID, version int64, _ *int64, recs []db.DNSZoneRecordInput,
		) (*db.DNSZoneSyncStats, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			z := st.zones[id]
			if version != z.ConfigVersion {
				return nil, staleConfig()
			}
			now := time.Now()
			z.LastAttemptedAt, z.LastSyncedAt, z.LastError = &now, &now, nil
			st.records[id] = recs
			return &db.DNSZoneSyncStats{RecordCount: len(recs)}, nil
		},
		recordErrorFn: func(_ context.Context, id uuid.UUID, version int64, msg string) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			z := st.zones[id]
			if version != z.ConfigVersion {
				return staleConfig()
			}
			now := time.Now()
			z.LastAttemptedAt, z.LastError = &now, &msg
			return nil
		},
	}
}

func storedZone(id uuid.UUID) db.DNSZoneWithSecret {
	z, _ := zoneWithSecret(id)(context.Background(), id)
	return *z
}

// TestDNSZoneService_SyncZone_UpdatedMidSyncStoresNothing: a sync that read
// the zone before an update finishes after it, and stores neither the
// records nor the error it got from the old server.
func TestDNSZoneService_SyncZone_UpdatedMidSyncStoresNothing(t *testing.T) {
	outcomes := map[string]func() (*dnszone.SyncResult, error){
		"records": func() (*dnszone.SyncResult, error) {
			return &dnszone.SyncResult{Records: []dnszone.Record{
				{FQDN: "old.lab.example.com", Type: dnszone.TypeA, Value: "10.0.0.1"},
			}}, nil
		},
		"provider error": func() (*dnszone.SyncResult, error) {
			return nil, stderrors.New("old server refused the transfer")
		},
	}
	for name, outcome := range outcomes {
		t.Run(name, func(t *testing.T) {
			id := uuid.New()
			st := newZoneStore(storedZone(id))
			started, release := make(chan struct{}), make(chan struct{})
			var servers []string
			syncFn := func(_ context.Context, z *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
				servers = append(servers, z.Config.Server)
				if len(servers) == 1 {
					close(started)
					<-release
				}
				return outcome()
			}
			svc := newDNSZoneTestService(st.repo(), &fakeSyncer{syncFn: syncFn})

			errc := make(chan error, 1)
			go func() {
				_, err := svc.SyncZone(context.Background(), id)
				errc <- err
			}()
			<-started

			moved := validInput()
			moved.Config.Server = "ns2.lab"
			_, err := svc.UpdateZone(context.Background(), id, moved)
			require.NoError(t, err, "an update does not wait for a running sync")
			close(release)

			err = <-errc
			require.ErrorIs(t, err, db.ErrDNSZoneConfigChanged)
			assert.True(t, errors.IsConflict(err))
			assert.NotErrorIs(t, err, ErrDNSZoneSyncFailed)

			z := st.get(id)
			assert.Nil(t, z.LastAttemptedAt, "the zone stays due for a sync with its new settings")
			assert.Nil(t, z.LastError)
			assert.Empty(t, st.records[id])

			// The next sync reads the new settings and stores.
			_, err = svc.SyncZone(context.Background(), id)
			if name == "records" {
				require.NoError(t, err)
				assert.Len(t, st.records[id], 1)
			} else {
				require.ErrorIs(t, err, ErrDNSZoneSyncFailed)
				require.NotNil(t, st.get(id).LastError)
			}
			assert.Equal(t, []string{"ns1.lab", "ns2.lab"}, servers)
		})
	}
}

func TestDNSZoneService_SyncDue_RechecksEligibility(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	zone := func(mutate func(z *db.DNSZoneWithSecret)) db.DNSZoneWithSecret {
		z := storedZone(uuid.New())
		mutate(&z)
		return z
	}
	disabled := zone(func(z *db.DNSZoneWithSecret) { z.Enabled = false })
	manualOnly := zone(func(z *db.DNSZoneWithSecret) { z.SyncIntervalMinutes = 0 })
	recent := zone(func(z *db.DNSZoneWithSecret) { z.LastAttemptedAt = ago(10 * time.Minute) })
	overdue := zone(func(z *db.DNSZoneWithSecret) { z.LastAttemptedAt = ago(2 * time.Hour) })
	// Listed as due, then synced on request while queued behind first.
	first, queued := storedZone(uuid.New()), storedZone(uuid.New())

	st := newZoneStore(disabled, manualOnly, recent, overdue, first, queued)
	repo := st.repo()
	repo.listDueFn = func(context.Context) ([]uuid.UUID, error) {
		return []uuid.UUID{first.ID, queued.ID, disabled.ID, manualOnly.ID, recent.ID, overdue.ID}, nil
	}
	var synced []uuid.UUID
	var svc *DNSZoneService
	syncer := &fakeSyncer{syncFn: func(ctx context.Context, z *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		synced = append(synced, z.ID)
		if z.ID == first.ID {
			_, err := svc.SyncZone(ctx, queued.ID)
			require.NoError(t, err)
		}
		return &dnszone.SyncResult{}, nil
	}}
	svc = newDNSZoneTestService(repo, syncer)

	require.NoError(t, svc.SyncDue(context.Background()))
	assert.Equal(t, []uuid.UUID{first.ID, queued.ID, overdue.ID}, synced,
		"queued is synced once, on request; zones no longer due are skipped")
	assert.Nil(t, st.get(disabled.ID).LastAttemptedAt, "a skipped zone is not marked attempted")
}

func TestDNSZoneService_SyncZone_UndecryptableSecret(t *testing.T) {
	newRepo := func(z db.DNSZoneWithSecret, recorded *[]string) *fakeDNSZoneRepo {
		return &fakeDNSZoneRepo{
			getWithSecretFn: func(context.Context, uuid.UUID) (*db.DNSZoneWithSecret, error) {
				return &z, fmt.Errorf("%w: cipher: message authentication failed", db.ErrDNSZoneSecretDecrypt)
			},
			recordErrorFn: func(_ context.Context, _ uuid.UUID, version int64, msg string) error {
				assert.Equal(t, z.ConfigVersion, version)
				*recorded = append(*recorded, msg)
				return nil
			},
			listDueFn: func(context.Context) ([]uuid.UUID, error) { return []uuid.UUID{z.ID}, nil },
		}
	}
	syncer := &fakeSyncer{syncFn: func(context.Context, *db.DNSZoneWithSecret) (*dnszone.SyncResult, error) {
		t.Fatal("a zone whose secret cannot be decrypted is not synced")
		return nil, nil
	}}

	t.Run("on request the failure is stored, without the crypto error", func(t *testing.T) {
		var recorded []string
		z := storedZone(uuid.New())
		var logs bytes.Buffer
		svc := newDNSZoneTestService(newRepo(z, &recorded), syncer)
		svc.logger = slog.New(slog.NewTextHandler(&logs, nil))
		_, err := svc.SyncZone(context.Background(), z.ID)
		assert.Contains(t, logs.String(), "cipher: message authentication failed")
		require.ErrorIs(t, err, db.ErrDNSZoneSecretDecrypt)
		assert.NotErrorIs(t, err, ErrDNSZoneSyncFailed)
		assert.NotContains(t, err.Error(), "cipher")
		assert.Equal(t, []string{db.ErrDNSZoneSecretDecrypt.Error()}, recorded)
	})

	t.Run("periodically it is stored when due, pacing the retries", func(t *testing.T) {
		var recorded []string
		z := storedZone(uuid.New())
		require.NoError(t, newDNSZoneTestService(newRepo(z, &recorded), syncer).SyncDue(context.Background()))
		assert.Len(t, recorded, 1)

		recorded = nil
		recent := time.Now().Add(-time.Minute)
		z.LastAttemptedAt = &recent
		require.NoError(t, newDNSZoneTestService(newRepo(z, &recorded), syncer).SyncDue(context.Background()))
		assert.Empty(t, recorded, "a zone not due again is left alone")
	})
}

func TestDueForSync(t *testing.T) {
	now := time.Now()
	at := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	tests := []struct {
		name string
		zone db.DNSZone
		want bool
	}{
		{"never attempted", db.DNSZone{Enabled: true, SyncIntervalMinutes: 60}, true},
		{"interval passed", db.DNSZone{Enabled: true, SyncIntervalMinutes: 60, LastAttemptedAt: at(time.Hour)}, true},
		{"within interval", db.DNSZone{Enabled: true, SyncIntervalMinutes: 60, LastAttemptedAt: at(59 * time.Minute)},
			false},
		{"disabled", db.DNSZone{SyncIntervalMinutes: 60}, false},
		{"manual only", db.DNSZone{Enabled: true}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dueForSync(&tt.zone, now))
		})
	}
}

func TestDNSZoneService_AzureCredentials(t *testing.T) {
	for _, provider := range []string{db.DNSZoneProviderAzureDNS, db.DNSZoneProviderAzurePrivateDNS} {
		t.Run(provider, func(t *testing.T) {
			var stored db.DNSZoneInput
			id := uuid.New()
			reads := 0
			repo := &fakeDNSZoneRepo{
				createFn: func(_ context.Context, in db.DNSZoneInput) (*db.DNSZone, error) {
					stored = in
					return &db.DNSZone{
						ID: id, Provider: in.Provider, Config: in.Config, HasSecret: in.Secret != "",
					}, nil
				},
				updateFn: func(_ context.Context, id uuid.UUID, prepare db.DNSZoneUpdateFunc) (*db.DNSZone, error) {
					next, err := prepare(&db.DNSZone{ID: id, Provider: provider}, func() (string, error) {
						reads++
						return stored.Secret, nil
					})
					if err != nil {
						return nil, err
					}
					assert.Empty(t, next.Secret, "keep the encrypted secret in place")
					assert.False(t, next.ClearSecret)
					return &db.DNSZone{ID: id, Config: next.Config}, nil
				},
			}
			svc := newDNSZoneTestService(repo, nil)
			in := validInput()
			in.Provider = provider
			in.Config = db.DNSZoneConfig{
				TenantID: " tenant ", ClientID: " client ", SubscriptionID: " sub ", ResourceGroup: " RG ",
			}
			_, err := svc.CreateZone(t.Context(), in)
			require.True(t, errors.IsCode(err, errors.CodeValidation))

			in.Secret = " write-only "
			zone, err := svc.CreateZone(t.Context(), in)
			require.NoError(t, err)
			assert.Equal(t, provider, zone.Provider)
			assert.True(t, zone.HasSecret)
			assert.Equal(t, in.Secret, stored.Secret)
			assert.Equal(t, db.DNSZoneConfig{
				TenantID: "tenant", ClientID: "client", SubscriptionID: "sub", ResourceGroup: "RG",
			}, zone.Config)

			in.Secret = ""
			in.Config.ResourceGroup = " moved "
			updated, err := svc.UpdateZone(t.Context(), id, in)
			require.NoError(t, err)
			assert.Equal(t, "moved", updated.Config.ResourceGroup)
			assert.Equal(t, 1, reads)

			in.ClearSecret = true
			_, err = svc.UpdateZone(t.Context(), id, in)
			require.ErrorContains(t, err, "credentials")
			assert.True(t, errors.IsCode(err, errors.CodeValidation))
			assert.Equal(t, 1, reads, "explicit clearing must not reuse the stored secret")
		})
	}
}

func TestDNSZoneService_UpdateZone_ProviderSwitchSecretHandling(t *testing.T) {
	azureCfg := db.DNSZoneConfig{
		TenantID: "tenant", ClientID: "client", SubscriptionID: "sub", ResourceGroup: "rg",
	}
	axfrTSIGCfg := db.DNSZoneConfig{Server: "ns1.lab", TSIGName: "xfr-key"}
	axfrUnsignedCfg := db.DNSZoneConfig{Server: "ns1.lab"}

	tests := []struct {
		name            string
		currentProvider string
		storedSecret    string
		nextProvider    string
		nextConfig      db.DNSZoneConfig
		nextSecret      string
		clearSecret     bool
		wantErr         string
		wantClearSecret bool
		wantSecret      string
		wantReads       int
	}{
		{
			name:            "TSIG AXFR to Azure omitting secret fails without reusing TSIG key",
			currentProvider: db.DNSZoneProviderAXFR,
			storedSecret:    validTSIGKey,
			nextProvider:    db.DNSZoneProviderAzureDNS,
			nextConfig:      azureCfg,
			wantErr:         "credentials",
			wantReads:       0,
		},
		{
			name:            "Azure to TSIG AXFR omitting secret fails even if Azure secret looks like base64",
			currentProvider: db.DNSZoneProviderAzureDNS,
			storedSecret:    validTSIGKey,
			nextProvider:    db.DNSZoneProviderAXFR,
			nextConfig:      axfrTSIGCfg,
			wantErr:         "needs a secret",
			wantReads:       0,
		},
		{
			name:            "Azure to TSIG AXFR omitting secret fails cleanly when Azure secret is not base64",
			currentProvider: db.DNSZoneProviderAzureDNS,
			storedSecret:    "azure~secret~not-base64",
			nextProvider:    db.DNSZoneProviderAXFR,
			nextConfig:      axfrTSIGCfg,
			wantErr:         "needs a secret",
			wantReads:       0,
		},
		{
			name:            "Azure to unsigned AXFR omitting secret succeeds and clears stale secret",
			currentProvider: db.DNSZoneProviderAzureDNS,
			storedSecret:    "azure~secret",
			nextProvider:    db.DNSZoneProviderAXFR,
			nextConfig:      axfrUnsignedCfg,
			wantClearSecret: true,
			wantReads:       0,
		},
		{
			name:            "AXFR to Azure with new secret succeeds",
			currentProvider: db.DNSZoneProviderAXFR,
			storedSecret:    validTSIGKey,
			nextProvider:    db.DNSZoneProviderAzureDNS,
			nextConfig:      azureCfg,
			nextSecret:      "new-azure-secret",
			wantSecret:      "new-azure-secret",
			wantReads:       0,
		},
		{
			name:            "TSIG AXFR to Azure with clear_secret fails",
			currentProvider: db.DNSZoneProviderAXFR,
			storedSecret:    validTSIGKey,
			nextProvider:    db.DNSZoneProviderAzureDNS,
			nextConfig:      azureCfg,
			clearSecret:     true,
			wantErr:         "credentials",
			wantReads:       0,
		},
		{
			name:            "Azure to unsigned AXFR with clear_secret succeeds",
			currentProvider: db.DNSZoneProviderAzureDNS,
			storedSecret:    "azure~secret",
			nextProvider:    db.DNSZoneProviderAXFR,
			nextConfig:      axfrUnsignedCfg,
			clearSecret:     true,
			wantClearSecret: true,
			wantReads:       0,
		},
		{
			name:            "Azure public to Azure private omitting secret keeps stored service principal secret",
			currentProvider: db.DNSZoneProviderAzureDNS,
			storedSecret:    "shared-azure-secret",
			nextProvider:    db.DNSZoneProviderAzurePrivateDNS,
			nextConfig:      azureCfg,
			wantClearSecret: false,
			wantReads:       1,
		},
		{
			name:            "Azure private to Azure public omitting secret keeps stored service principal secret",
			currentProvider: db.DNSZoneProviderAzurePrivateDNS,
			storedSecret:    "shared-azure-secret",
			nextProvider:    db.DNSZoneProviderAzureDNS,
			nextConfig:      azureCfg,
			wantClearSecret: false,
			wantReads:       1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := uuid.New()
			reads := 0
			var stored db.DNSZoneInput
			repo := &fakeDNSZoneRepo{
				updateFn: func(_ context.Context, _ uuid.UUID, prepare db.DNSZoneUpdateFunc) (*db.DNSZone, error) {
					next, err := prepare(&db.DNSZone{ID: id, Provider: tt.currentProvider}, func() (string, error) {
						reads++
						return tt.storedSecret, nil
					})
					if err != nil {
						return nil, err
					}
					stored = next
					return &db.DNSZone{ID: id, Provider: next.Provider, Config: next.Config}, nil
				},
			}
			svc := newDNSZoneTestService(repo, nil)
			in := validInput()
			in.Provider = tt.nextProvider
			in.Config = tt.nextConfig
			in.Secret = tt.nextSecret
			in.ClearSecret = tt.clearSecret

			_, err := svc.UpdateZone(t.Context(), id, in)
			assert.Equal(t, tt.wantReads, reads)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantClearSecret, stored.ClearSecret)
			assert.Equal(t, tt.wantSecret, stored.Secret)
		})
	}
}

func TestDNSZoneService_AzureUnchangedSerial(t *testing.T) {
	for _, provider := range []string{db.DNSZoneProviderAzureDNS, db.DNSZoneProviderAzurePrivateDNS} {
		t.Run(provider, func(t *testing.T) {
			serial := int64(7)
			id := uuid.New()
			zone := db.DNSZoneWithSecret{
				DNSZone: db.DNSZone{ID: id, Provider: provider, LastSerial: &serial, ConfigVersion: 3},
				Secret:  "stored-credential",
			}
			repo := &fakeDNSZoneRepo{
				getWithSecretFn: func(context.Context, uuid.UUID) (*db.DNSZoneWithSecret, error) {
					return &zone, nil
				},
				replaceFn: func(_ context.Context, gotID uuid.UUID, version int64, gotSerial *int64,
					records []db.DNSZoneRecordInput) (*db.DNSZoneSyncStats, error) {
					assert.Equal(t, id, gotID)
					assert.Equal(t, zone.ConfigVersion, version)
					assert.Equal(t, &serial, gotSerial)
					require.Len(t, records, 2)
					assert.Equal(t, "192.0.2.1", records[0].ResolvedIP)
					assert.Equal(t, "192.0.2.1", records[1].ResolvedIP)
					assert.Equal(t, dnszone.TypeCNAME, records[1].RecordType)
					return &db.DNSZoneSyncStats{RecordCount: len(records), MatchedHosts: 1}, nil
				},
			}
			syncer := &fakeSyncer{syncFn: func(
				_ context.Context, z *db.DNSZoneWithSecret,
			) (*dnszone.SyncResult, error) {
				assert.Equal(t, zone.Secret, z.Secret)
				ip := netip.MustParseAddr("192.0.2.1")
				return &dnszone.SyncResult{Serial: &serial, Records: []dnszone.Record{
					{FQDN: "lb.test", Type: dnszone.TypeA, Value: ip.String(), ResolvedIP: ip},
					{FQDN: "app.test", Type: dnszone.TypeCNAME, Value: "lb.test", ResolvedIP: ip},
				}}, nil
			}}
			svc := NewDNSZoneService(repo, dnszone.Registry{provider: syncer}, slog.New(slog.DiscardHandler))
			summary, err := svc.SyncZone(t.Context(), id)
			require.NoError(t, err)
			assert.Equal(t, &serial, summary.Serial)
			assert.Equal(t, 2, summary.RecordCount)
			assert.Equal(t, 1, summary.MatchedHosts)
		})
	}
}

func TestDNSZoneService_UnreadableSecretEdits(t *testing.T) {
	for _, cause := range []error{appcrypto.ErrMissingKey, db.ErrDNSZoneSecretDecrypt} {
		t.Run(cause.Error(), func(t *testing.T) {
			current := &db.DNSZone{ID: uuid.New(), Name: "Old", ZoneName: "lab.example.com",
				Provider: db.DNSZoneProviderAXFR,
				Config:   db.DNSZoneConfig{Server: "ns1.lab:53", TSIGName: "xfr"},
				Enabled:  true, HasSecret: true, CredentialError: cause.Error()}
			repo := &fakeDNSZoneRepo{updateFn: func(
				_ context.Context, _ uuid.UUID, prepare db.DNSZoneUpdateFunc,
			) (*db.DNSZone, error) {
				readErr := fmt.Errorf("read secret: %w", cause)
				next, err := prepare(current, func() (string, error) { return "", readErr })
				if err != nil {
					return nil, err
				}
				assert.Empty(t, next.Secret)
				assert.False(t, next.ClearSecret)
				return &db.DNSZone{Name: next.Name, Enabled: next.Enabled}, nil
			}}
			svc := newDNSZoneTestService(repo, nil)
			in := validInput()
			in.Config.TSIGName = "xfr"
			in.Config.TSIGAlgorithm = "hmac-sha256"
			got, err := svc.UpdateZone(context.Background(), current.ID, in)
			require.NoError(t, err)
			assert.Equal(t, "Lab", got.Name)
			in.Enabled = false
			got, err = svc.UpdateZone(context.Background(), current.ID, in)
			require.NoError(t, err)
			assert.False(t, got.Enabled)

			in.Name = " "
			_, err = svc.UpdateZone(context.Background(), current.ID, in)
			require.ErrorContains(t, err, "name is required")
			in.Name = "Lab"
			in.Config.Server = "changed"
			_, err = svc.UpdateZone(context.Background(), current.ID, in)
			if cause == appcrypto.ErrMissingKey {
				require.ErrorIs(t, err, appcrypto.ErrMissingKey)
			} else {
				require.ErrorContains(t, err, "re-enter")
			}
		})
	}
}
