package discovery

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func mdnsFixture() MDNSReport {
	return MDNSReport{Network: "10.0.5.0/29", Snapshot: "10:20:", ObservedAt: time.Now(),
		Services: []MDNSEndpoint{{Address: "10.0.5.2", Type: "_ipp._tcp", Port: 631, Model: "Printer"}}}
}

func TestMDNSReportValidation(t *testing.T) {
	now := time.Now()
	for _, change := range []func(*MDNSReport){
		func(r *MDNSReport) { r.Services = nil },
		func(r *MDNSReport) { r.Services[0].Address = "10.0.6.2" },
		func(r *MDNSReport) { r.Services[0].Port = 0 },
		func(r *MDNSReport) { r.Services[0].Type = "_unknown._tcp" },
		func(r *MDNSReport) { r.Services[0].Type = "_spotify-connect._tcp" },
		func(r *MDNSReport) { r.Services[0].Model = "name\nother" },
		func(r *MDNSReport) { r.ObservedAt = now.Add(-2 * maxSweepAge) },
		func(r *MDNSReport) { r.ObservedAt = now.Add(time.Hour) },
		func(r *MDNSReport) { r.Snapshot = "bad" },
	} {
		engine, _, _ := importEngine(t)
		in := mdnsFixture()
		change(&in)
		_, err := engine.ImportMDNS(t.Context(), in)
		require.Error(t, err)
	}
}

func TestMDNSImportFiltersBeforeSaving(t *testing.T) {
	engine, mock, _ := importEngine(t)
	engine.exclusions = staticExclusions("10.0.5.2/32")
	in := mdnsFixture()
	in.Services = append(in.Services, in.Services[0])
	mock.ExpectQuery("SELECT pg_snapshot_xmax").WithArgs(in.Snapshot).
		WillReturnRows(sqlmock.NewRows([]string{"known"}).AddRow(true))
	expectUnregisteredNetwork(mock)
	result, err := engine.ImportMDNS(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, MDNSResult{Skipped: 1}, result)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMDNSDisabledNetwork(t *testing.T) {
	engine, mock, _ := importEngine(t)
	in := mdnsFixture()
	mock.ExpectQuery("SELECT pg_snapshot_xmax").WithArgs(in.Snapshot).
		WillReturnRows(sqlmock.NewRows([]string{"known"}).AddRow(true))
	mock.ExpectQuery(networkFlagsQuery).WithArgs(in.Network).
		WillReturnRows(sqlmock.NewRows([]string{"is_active", "scan_enabled"}).AddRow(false, true))
	_, err := engine.ImportMDNS(t.Context(), in)
	require.ErrorIs(t, err, ErrNetworkDiscoveryDisabled)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMDNSUnknownOwner(t *testing.T) {
	engine, mock, _ := importEngine(t)
	in := mdnsFixture()
	mock.ExpectQuery("SELECT pg_snapshot_xmax").WithArgs(in.Snapshot).
		WillReturnRows(sqlmock.NewRows([]string{"known"}).AddRow(true))
	expectUnregisteredNetwork(mock)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT owner, origin FROM evidence_owner").
		WillReturnRows(sqlmock.NewRows([]string{"owner", "origin"}))
	mock.ExpectRollback()
	result, err := engine.ImportMDNS(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, MDNSResult{Skipped: 1}, result)
	require.NoError(t, mock.ExpectationsWereMet())
	_, err = NewEngine(nil).ImportMDNS(t.Context(), in)
	require.ErrorIs(t, err, ErrImportUnavailable)
}
