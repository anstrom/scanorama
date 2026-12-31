package services

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/logging"
)

const (
	ensureExclusionSQL = `INSERT INTO network_exclusions .* ON CONFLICT DO NOTHING`
	listNetworksSQL    = `SELECT .* FROM networks\s+ORDER BY name`
)

func expectNetworkCountTx(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout = '500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`LOCK TABLE hosts IN EXCLUSIVE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SET LOCAL lock_timeout = DEFAULT`).WillReturnResult(sqlmock.NewResult(0, 0))
}

func discoveryNetworkRow(id uuid.UUID, name, cidr, method string, active bool) *sqlmock.Rows {
	now := time.Now()
	return sqlmock.NewRows(networkColumns).AddRow(
		id, name, cidr, nil, method, active, true, nil, nil,
		3600, "22", "connect", nil, 0, 0, now, now, nil)
}

func expectNetworkCreated(mock sqlmock.Sqlmock, id uuid.UUID, name, cidr, description, method string, active bool) {
	mock.ExpectQuery(`INSERT INTO networks`).
		WithArgs(name, cidr, description, method, active, true, "").
		WillReturnRows(discoveryNetworkRow(id, name, cidr, method, active))
	mock.ExpectQuery(`UPDATE networks`).WithArgs(cidr, id).
		WillReturnRows(sqlmock.NewRows([]string{"host_count", "active_host_count", "updated_at"}).
			AddRow(0, 0, time.Now()))
}

// Global exclusions are stored whatever auto_seed says, in the form the cidr
// column accepts; networks are not.
func TestApplyDiscoveryConfig_GlobalExclusionsWithoutAutoSeed(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	mock.ExpectBegin()
	for _, cidr := range []string{"192.0.2.1/32", "198.51.100.0/24", "2001:db8::1/128"} {
		mock.ExpectExec(ensureExclusionSQL).WithArgs(nil, cidr, configGlobalExclusionReason).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()

	require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
		GlobalExclusions: []string{"192.0.2.1", "198.51.100.7/24", "2001:db8::1"},
		Networks:         []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24"}},
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}

// An empty section, the default, does not touch the database.
func TestApplyDiscoveryConfig_Empty(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.Default().Discovery))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyDiscoveryConfig_RetriesHostInventoryLockTimeout(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()

	for range 4 {
		mock.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
		mock.ExpectBegin()
		mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`LOCK TABLE hosts`).WillReturnError(&pq.Error{Code: pqerror.LockNotAvailable})
		mock.ExpectRollback()
	}

	mock.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
	expectNetworkCountTx(mock)
	expectNetworkCreated(mock, uuid.New(), "lan", "192.0.2.0/24", "", "ping", true)
	mock.ExpectCommit()

	require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
		AutoSeed: true, Networks: []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24"}},
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyDiscoveryConfig_StopsWaitingWithItsContext(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), hostCountBusyPause/2)
	defer cancel()

	mock.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`LOCK TABLE hosts`).WillReturnError(&pq.Error{Code: pqerror.LockNotAvailable})
	mock.ExpectRollback()

	require.ErrorIs(t, svc.ApplyDiscoveryConfig(ctx, &config.DiscoveryConfig{
		AutoSeed: true, Networks: []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24"}},
	}), db.ErrNetworkHostCountBusy)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyDiscoveryConfig_CreatesMissingNetworks(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()
	logged := captureLog(t)
	lan, dmz, disabled := uuid.New(), uuid.New(), false

	mock.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
	expectNetworkCountTx(mock)
	expectNetworkCreated(mock, lan, "lan", "192.0.2.0/24", "Office", "arp", true)
	mock.ExpectExec(ensureExclusionSQL).WithArgs(&lan, "192.0.2.1/32", configNetworkExclusionReason).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectNetworkCreated(mock, dmz, "dmz", "198.51.100.0/24", "", "tcp", false)
	mock.ExpectCommit()

	require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
		AutoSeed: true,
		Defaults: config.DiscoveryDefaults{Method: "tcp"},
		Networks: []config.NetworkConfig{
			{
				Name: "lan", CIDR: "192.0.2.0/24", Description: "Office", Method: "arp",
				Exclusions: []string{"192.0.2.1"},
			},
			{Name: "dmz", CIDR: "198.51.100.0/24", Enabled: &disabled},
		},
	}))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Contains(t, logged.String(), `networks="[lan (192.0.2.0/24) dmz (198.51.100.0/24)]"`)
	assert.Contains(t, logged.String(), "exclusions=[192.0.2.1/32]")
}

// A network whose exclusion cannot be stored is not registered either: a
// discovery of it would probe the excluded address.
func TestApplyDiscoveryConfig_ExclusionFails_StoresNothing(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()
	logged := captureLog(t)
	boom := errors.New("boom")

	mock.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
	expectNetworkCountTx(mock)
	expectNetworkCreated(mock, uuid.New(), "lan", "192.0.2.0/24", "", "ping", true)
	mock.ExpectExec(ensureExclusionSQL).WillReturnError(boom)
	mock.ExpectRollback()

	require.ErrorIs(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
		AutoSeed: true,
		Networks: []config.NetworkConfig{{Name: "lan", CIDR: "192.0.2.0/24", Exclusions: []string{"192.0.2.1"}}},
	}), boom)
	require.NoError(t, mock.ExpectationsWereMet())
	assert.NotContains(t, logged.String(), "Registered", "nothing was registered")
}

// A registered network is kept as it is, found by CIDR or by name, but still
// gets the exclusions listed for it.
func TestApplyDiscoveryConfig_KeepsRegisteredNetworks(t *testing.T) {
	registered := uuid.New()
	for name, entry := range map[string]config.NetworkConfig{
		"same CIDR": {Name: "renamed", CIDR: "192.0.2.9/24", Exclusions: []string{"192.0.2.1"}},
		"same name": {Name: "lan", CIDR: "192.0.2.0/25", Exclusions: []string{"192.0.2.1"}},
	} {
		t.Run(name, func(t *testing.T) {
			svc, mock, cleanup := newMockService(t)
			defer cleanup()
			mock.ExpectQuery(listNetworksSQL).
				WillReturnRows(discoveryNetworkRow(registered, "lan", "192.0.2.0/24", "ping", true))
			mock.ExpectBegin()
			mock.ExpectExec(ensureExclusionSQL).
				WithArgs(&registered, "192.0.2.1/32", configNetworkExclusionReason).
				WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectCommit()

			require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
				AutoSeed: true, Networks: []config.NetworkConfig{entry},
			}))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestApplyDiscoveryConfig_Errors(t *testing.T) {
	boom := errors.New("boom")
	seed := func(entry config.NetworkConfig) *config.DiscoveryConfig {
		return &config.DiscoveryConfig{AutoSeed: true, Networks: []config.NetworkConfig{entry}}
	}
	lan := config.NetworkConfig{Name: "lan", CIDR: "192.0.2.0/24"}
	tests := []struct {
		name   string
		cfg    *config.DiscoveryConfig
		expect func(sqlmock.Sqlmock)
		want   string
	}{
		{
			name: "exclusion not stored",
			cfg:  &config.DiscoveryConfig{GlobalExclusions: []string{"192.0.2.1"}},
			expect: func(m sqlmock.Sqlmock) {
				m.ExpectBegin()
				m.ExpectExec(ensureExclusionSQL).WillReturnError(boom)
				m.ExpectRollback()
			},
			want: "store exclusion 192.0.2.1/32",
		},
		{
			name: "invalid exclusion",
			cfg:  &config.DiscoveryConfig{GlobalExclusions: []string{"router"}},
			expect: func(m sqlmock.Sqlmock) {
				m.ExpectBegin()
				m.ExpectRollback()
			},
			want: `invalid exclusion "router"`,
		},
		{
			name:   "networks not readable",
			cfg:    seed(lan),
			expect: func(m sqlmock.Sqlmock) { m.ExpectQuery(listNetworksSQL).WillReturnError(boom) },
			want:   "discovery.networks",
		},
		{
			name: "invalid network CIDR",
			cfg:  seed(config.NetworkConfig{Name: "lan", CIDR: "nonsense"}),
			expect: func(m sqlmock.Sqlmock) {
				m.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
				m.ExpectBegin()
				m.ExpectRollback()
			},
			want: "lan: invalid CIDR nonsense",
		},
		{
			name: "network not created",
			cfg:  seed(lan),
			expect: func(m sqlmock.Sqlmock) {
				m.ExpectQuery(listNetworksSQL).WillReturnRows(sqlmock.NewRows(networkColumns))
				expectNetworkCountTx(m)
				m.ExpectQuery(`INSERT INTO networks`).WillReturnError(boom)
				m.ExpectRollback()
			},
			want: "discovery.networks: lan",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, mock, cleanup := newMockService(t)
			defer cleanup()
			tt.expect(mock)
			require.ErrorContains(t, svc.ApplyDiscoveryConfig(context.Background(), tt.cfg), tt.want)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// captureLog collects what the service logs.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := logging.Default()
	logging.SetDefault(&logging.Logger{Logger: slog.New(slog.NewTextHandler(&buf, nil))})
	t.Cleanup(func() { logging.SetDefault(prev) })
	return &buf
}

// A network found by name can have another CIDR than the entry. An exclusion
// outside it would not apply to a scan of the entry's CIDR, so it is global.
func TestApplyDiscoveryConfig_ExclusionOutsideRegisteredNetwork(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()
	logged := captureLog(t)
	registered := uuid.New()
	mock.ExpectQuery(listNetworksSQL).
		WillReturnRows(discoveryNetworkRow(registered, "lan", "192.0.2.0/24", "ping", true))
	mock.ExpectBegin()
	mock.ExpectExec(ensureExclusionSQL).WithArgs(&registered, "192.0.2.128/25", configNetworkExclusionReason).
		WillReturnResult(sqlmock.NewResult(0, 1))
	for _, cidr := range []string{"192.0.3.1/32", "192.0.2.0/23"} {
		mock.ExpectExec(ensureExclusionSQL).WithArgs(nil, cidr, configNetworkExclusionReason).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()

	require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
		AutoSeed: true,
		Networks: []config.NetworkConfig{
			{Name: "lan", CIDR: "192.0.0.0/22", Exclusions: []string{"192.0.3.1", "192.0.2.128/25", "192.0.2.0/23"}},
		},
	}))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Contains(t, logged.String(), "storing them as global")
	assert.Contains(t, logged.String(), `exclusions="[192.0.3.1 192.0.2.0/23]"`)
}

func TestApplyDiscoveryConfig_WarnsAboutUnseededExclusions(t *testing.T) {
	svc, mock, cleanup := newMockService(t)
	defer cleanup()
	logged := captureLog(t)

	require.NoError(t, svc.ApplyDiscoveryConfig(context.Background(), &config.DiscoveryConfig{
		Networks: []config.NetworkConfig{
			{Name: "lan", CIDR: "192.0.2.0/24", Exclusions: []string{"192.0.2.1"}},
			{Name: "dmz", CIDR: "198.51.100.0/24"},
		},
	}))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, 1, strings.Count(logged.String(), "discovery.auto_seed is off"), logged.String())
	assert.Contains(t, logged.String(), "network=lan")
}
