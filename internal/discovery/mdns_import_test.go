package discovery

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func mdnsFixture() MDNSReport {
	return MDNSReport{Network: "10.0.5.0/29", Snapshot: "10:20:", ObservedAt: time.Now(),
		Services: []MDNSEndpoint{{Address: "10.0.5.2", Type: "_ipp._tcp", Port: new(uint16(631)), Model: "Printer"}}}
}

func TestMDNSReportValidation(t *testing.T) {
	now := time.Now()
	for _, change := range []func(*MDNSReport){
		func(r *MDNSReport) { r.Services = nil },
		func(r *MDNSReport) { r.Services[0].Address = "10.0.6.2" },
		func(r *MDNSReport) { r.Services[0].Port = new(uint16) },
		func(r *MDNSReport) { r.Services[0].Type = "_invalid._tcp.local" },
		func(r *MDNSReport) { r.Services[0].Version = "18.2" },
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

func TestMDNSImportRejectsOversizedNetwork(t *testing.T) {
	engine, mock, _ := importEngine(t)
	in := mdnsFixture()
	in.Network = "0.0.0.0/0"
	_, err := engine.ImportMDNS(t.Context(), in)
	require.ErrorContains(t, err, "network size too large")
	require.NoError(t, mock.ExpectationsWereMet())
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

func TestMDNSVersionConflicts(t *testing.T) {
	in := MDNSReport{Network: "192.0.2.0/24", ObservedAt: time.Now()}
	network, err := sweepNetwork(in.Network)
	require.NoError(t, err)
	const address = "192.0.2.8"
	s := MDNSEndpoint{Address: address, Type: "_airplay._tcp", Port: new(uint16(7000)), Model: "AppleTV6,2",
		Version: "18.2"}
	in.Services = []MDNSEndpoint{s, s}
	check := func(version string) {
		rows, groupErr := in.group(network, time.Now(), &MDNSResult{})
		require.NoError(t, groupErr)
		endpoints := rows[netip.MustParseAddr(address)]
		require.Len(t, endpoints, 1)
		require.Equal(t, s.Model, endpoints[0].Model)
		require.Equal(t, version, endpoints[0].Version)
	}
	check("18.2")
	for i := range 1022 {
		s.Version = fmt.Sprintf("18.%d.%d", i/100, i%100)
		in.Services = append(in.Services, s)
	}
	check("")

	second := s
	second.Model = "AppleTV11,1"
	in.Services = []MDNSEndpoint{s, second, s}
	rows, err := in.group(network, time.Now(), &MDNSResult{})
	require.NoError(t, err)
	claims := rows[netip.MustParseAddr(address)]
	require.Len(t, claims, 2)
	require.Empty(t, claims[0].Version)
	require.Empty(t, claims[1].Version)
}

func TestMDNSListingValidation(t *testing.T) {
	in := mdnsFixture()
	network, err := sweepNetwork(in.Network)
	require.NoError(t, err)
	listing := MDNSEndpoint{Address: in.Services[0].Address, Type: "_lab._tcp", Port: new(uint16)}
	for _, invalid := range []string{"_", "_Lab._tcp", "_lab._tcp.local.", "_bad name._udp",
		"_hidden\n._tcp", "_bad._xyz", "_" + strings.Repeat("a", 63) + "._tcp"} {
		in.Services = []MDNSEndpoint{{Address: listing.Address, Type: invalid, Port: new(uint16)}}
		_, err = in.group(network, time.Now(), &MDNSResult{})
		require.Error(t, err, invalid)
	}
	for _, bad := range []MDNSEndpoint{
		{Address: listing.Address, Type: listing.Type, Port: new(uint16(123)), Model: "bad\nvalue"},
		{Address: listing.Address, Type: listing.Type, Port: new(uint16), Model: "Example"},
	} {
		in.Services = []MDNSEndpoint{bad}
		_, err = in.group(network, time.Now(), &MDNSResult{})
		require.Error(t, err)
	}
	in.Services = []MDNSEndpoint{listing, listing}
	for i := range 15 {
		entry := listing
		entry.Type = fmt.Sprintf("_lab%d._udp", i)
		in.Services = append(in.Services, entry)
	}
	hosts, err := in.group(network, time.Now(), &MDNSResult{})
	require.NoError(t, err)
	require.Len(t, hosts[netip.MustParseAddr(listing.Address)], 16)
	in.Services = append(in.Services, MDNSEndpoint{Address: listing.Address, Type: "_overflow._tcp", Port: new(uint16)})
	_, err = in.group(network, time.Now(), &MDNSResult{})
	require.Error(t, err)
}

func TestDeviceAdvertisementImport(t *testing.T) {
	const address = "192.0.2.5"
	in := MDNSReport{Network: "192.0.2.0/24", ObservedAt: time.Now()}
	network, err := sweepNetwork(in.Network)
	require.NoError(t, err)
	for _, tc := range []struct {
		service, model, version string
	}{
		{"_devialet-http._tcp", "Phantom 108 dB", "4.31.5.12345"},
		{"_plejd._tcp", "GWY-01", ""},
		{"_homey._tcp", "", "14.2.3"},
		{"_heos-audio._tcp", "Denon Example", "4.123.456"},
		{"_adx._tcp", "", ""},
	} {
		t.Run(tc.service, func(t *testing.T) {
			service := MDNSEndpoint{Address: address, Type: tc.service, Port: new(uint16(7000)),
				Model: tc.model, Version: tc.version}
			in.Services = []MDNSEndpoint{service}
			rows, err := in.group(network, time.Now(), &MDNSResult{})
			require.NoError(t, err)
			claims := rows[netip.MustParseAddr(address)]
			require.Len(t, claims, 1)
			require.Equal(t, tc.model, claims[0].Model)
			require.Equal(t, tc.version, claims[0].Version)

			in.Services[0].Version = "1.2.3.123456789"
			_, err = in.group(network, time.Now(), &MDNSResult{})
			require.Error(t, err)
			in.Services[0] = service
			in.Services[0].Model = " name\n"
			_, err = in.group(network, time.Now(), &MDNSResult{})
			require.Error(t, err)
			in.Services[0].Model = "Model "
			_, err = in.group(network, time.Now(), &MDNSResult{})
			require.Error(t, err)
		})
	}
}
