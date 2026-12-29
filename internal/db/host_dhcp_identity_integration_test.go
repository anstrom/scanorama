//go:build integration

package db

import (
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostDHCPIdentity_MACConflictAndMerge(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	const (
		ipA  = "192.0.2.230"
		ipB  = "192.0.2.231"
		macA = "00:11:22:33:44:aa"
		macB = "00:11:22:33:44:bb"
	)

	// Create host A at ipA with macA.
	hostA := &Host{
		ID:        uuid.New(),
		IPAddress: IPAddr{IP: net.ParseIP(ipA)},
		Status:    HostStatusUp,
	}
	require.NoError(t, repo.CreateOrUpdate(ctx, hostA))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", hostA.ID) })

	_, err := database.ExecContext(ctx,
		`UPDATE hosts SET mac_address = $2::macaddr, vendor = 'Acme', mdns_name = 'nas.local',
		                  tags = ARRAY['storage'], notes = 'primary nas' WHERE id = $1`,
		hostA.ID, macA)
	require.NoError(t, err)
	require.NoError(t, upsertHostIPHistory(ctx, database, hostA.ID, ipA, true))
	require.NoError(t, upsertHostKnownMAC(ctx, database, hostA.ID, macA))

	// Record a MAC conflict at ipA for unknown macB.
	_, err = database.ExecContext(ctx,
		`INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor) VALUES ($1, $2::macaddr, 'Beta')`,
		hostA.ID, macB)
	require.NoError(t, err)

	conflicts, err := repo.GetHostMACConflicts(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	assert.Equal(t, macB, conflicts[0].ReportedMAC)

	// Resolve as new_host: vacates hostA and creates a fresh host at ipA with macB.
	res, err := repo.ResolveHostMACConflict(ctx, hostA.ID, macB, MACConflictActionNewHost)
	require.NoError(t, err)
	require.NotNil(t, res.NewHostID)
	newHostID := *res.NewHostID
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", newHostID) })

	updatedA, err := repo.GetHost(ctx, hostA.ID)
	require.NoError(t, err)
	assert.True(t, updatedA.IPVacated)
	assert.Equal(t, HostStatusGone, updatedA.Status)

	createdNew, err := repo.GetHost(ctx, newHostID)
	require.NoError(t, err)
	assert.False(t, createdNew.IPVacated)
	assert.Equal(t, ipA, createdNew.IPAddress.String())
	require.NotNil(t, createdNew.MACAddress)
	assert.Equal(t, macB, createdNew.MACAddress.String())
	current, err := repo.GetByIP(ctx, IPAddr{IP: net.ParseIP(ipA)})
	require.NoError(t, err)
	assert.Equal(t, 1, current.DiscoveryCount, "discovery saw the new host's MAC")

	// Create duplicate hostB at ipB sharing mDNS name "nas.local".
	hostB := &Host{
		ID:        uuid.New(),
		IPAddress: IPAddr{IP: net.ParseIP(ipB)},
		Status:    HostStatusUp,
	}
	require.NoError(t, repo.CreateOrUpdate(ctx, hostB))
	t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", hostB.ID) })
	_, err = database.ExecContext(ctx,
		`UPDATE hosts SET mdns_name = 'nas.local', hostname = 'nas.home', hostname_source = 'ptr',
		                  ignore_scanning = TRUE, exclude_scheduled_scans = TRUE,
		                  os_family = 'linux', os_name = 'Linux', os_method = 'nmap',
		                  tags = ARRAY['backup'], notes = 'extra note' WHERE id = $1`,
		hostB.ID)
	require.NoError(t, err)
	require.NoError(t, upsertHostIPHistory(ctx, database, hostB.ID, ipB, true))
	for _, info := range []MDNSInfo{{Model: "Macmini9,1", OSXVersion: "23"}, {Name: "nas.local"}} {
		saved, err := repo.UpdateMDNSInfo(ctx, hostB.ID, hostB.IPAddress, info)
		require.NoError(t, err)
		require.True(t, saved)
	}

	// Duplicate detection finds hostB from hostA.
	dups, err := repo.GetHostDuplicates(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, dups, 1)
	assert.Equal(t, hostB.ID, dups[0].HostID)
	require.Len(t, dups[0].Signals, 1)
	assert.Equal(t, "name", dups[0].Signals[0].Kind)

	// Merge hostB (active at ipB) into hostA (vacated at ipA): hostA adopts ipB and both histories!
	merged, err := repo.MergeHosts(ctx, hostA.ID, hostB.ID)
	require.NoError(t, err)
	assert.Equal(t, hostA.ID, merged.TargetHostID)

	finalA, err := repo.GetHost(ctx, hostA.ID)
	require.NoError(t, err)
	assert.False(t, finalA.IPVacated)
	assert.Equal(t, "Macmini9,1", *finalA.MDNSModel)
	assert.Equal(t, "23", *finalA.MDNSOSXVersion)
	assert.Equal(t, ipB, finalA.IPAddress.String())
	assert.Equal(t, HostStatusUp, finalA.Status)
	assert.True(t, finalA.IgnoreScanning)
	assert.True(t, finalA.ExcludeScheduledScans)
	require.NotNil(t, finalA.HostnameSource)
	assert.Equal(t, "ptr", *finalA.HostnameSource)
	require.NotNil(t, finalA.OSMethod)
	assert.Equal(t, "nmap", *finalA.OSMethod)
	assert.ElementsMatch(t, []string{"storage", "backup"}, []string(finalA.Tags))

	ipHist, err := repo.GetHostIPHistory(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, ipHist, 2)
	assert.Equal(t, ipB, ipHist[0].IPAddress)
	assert.True(t, ipHist[0].IsCurrent)
	assert.Equal(t, ipA, ipHist[1].IPAddress)
	assert.False(t, ipHist[1].IsCurrent)

	// Source hostB was cleanly deleted.
	_, err = repo.GetHost(ctx, hostB.ID)
	assert.Error(t, err)

	// Dismiss duplicate pair works and hides suggestions. Both hosts are up, so
	// the pair is offered only when both have the same MAC.
	_, err = database.ExecContext(ctx, `UPDATE hosts SET mac_address = $2::macaddr WHERE id = $1`, newHostID, macA)
	require.NoError(t, err)
	dups, err = repo.GetHostDuplicates(ctx, hostA.ID)
	require.NoError(t, err)
	require.Len(t, dups, 1)

	require.NoError(t, repo.DismissHostDuplicate(ctx, hostA.ID, newHostID))
	dups, err = repo.GetHostDuplicates(ctx, hostA.ID)
	require.NoError(t, err)
	assert.Empty(t, dups)
}

// #1774: a merge keeps the OS and device type a user set or confirmed,
// whichever host has them, over detected ones. The target's win when both hosts
// have such a value. Otherwise the OS follows the address (here the target's)
// and the more specific device type wins.
func TestMergeHosts_KeepsUserDecidedOSAndDeviceType(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	const (
		// Every OS column is NULL on a host never scanned with OS detection.
		noValues = `os_source = NULL`
		detected = `os_family = 'Linux', os_name = 'Linux 4.x', os_version = '4.X', os_confidence = 90,
			os_method = 'nmap', os_detected_at = '2026-01-02T03:04:05Z',
			os_details = '{"name": "Linux 4.x"}', device_type = 'server', device_type_source = 'inferred',
			device_type_confidence = 60, device_type_evidence = '[{"source": "os"}]'`
		manual = `os_family = 'BSD', os_name = 'pfSense', os_source = 'manual',
			os_details = '{"manual_reason": "web UI"}', device_type = 'firewall', device_type_source = 'manual',
			device_type_evidence = '[{"source": "manual_reason"}]'`
		confirmed = `os_family = 'Embedded', os_name = 'RouterOS', os_version = '7', os_source = 'confirmed',
			os_method = 'smb', os_detected_at = '2026-02-03T04:05:06Z',
			os_details = '{"accuracy": 98}', device_type = 'router', device_type_source = 'confirmed',
			device_type_evidence = '[{"source": "snmp"}]'`
		manualUnknown   = `device_type = 'unknown', device_type_source = 'manual'`
		inferredUnknown = `device_type = 'unknown', device_type_source = 'inferred',
			device_type_confidence = 10, device_type_evidence = '[{"source": "vendor"}]'`
		// A match without a class has no family; older versions stored it empty.
		nameOnly = `os_name = 'Unknown device', os_confidence = 90, os_method = 'nmap',
			os_detected_at = '2026-03-04T05:06:07Z', os_details = '{"name": "Unknown device"}'`
		nameOnlyEmpty = nameOnly + `, os_family = '', os_version = ''`
		emptyOS       = `os_family = '', os_name = '', os_version = ''`
		versionOnly   = `os_version = '24.04'`
		detailsOnly   = `os_details = '{"open_and_closed_tcp": true}'`
		bareUnknown   = `device_type = 'unknown', device_type_source = 'inferred'`
	)
	// Every column that moves with the OS or the device type.
	read := func(t *testing.T, id uuid.UUID) (os, deviceType string) {
		t.Helper()
		require.NoError(t, database.QueryRowContext(ctx, `
			SELECT jsonb_build_array(os_family, os_name, os_version, os_confidence, os_method,
			                         os_detected_at, os_details, os_source)::text,
			       jsonb_build_array(device_type, device_type_source, device_type_confidence,
			                         device_type_evidence)::text
			FROM hosts WHERE id = $1`, id).Scan(&os, &deviceType))
		return os, deviceType
	}

	for _, tc := range []struct {
		name, target, source         string
		sourceOSWins, sourceTypeWins bool
	}{
		{"manual source over detected target", detected, manual, true, true},
		{"confirmed source over detected target", detected, confirmed, true, true},
		{"manual target over detected source", manual, detected, false, false},
		{"confirmed target over manual source", confirmed, manual, false, false},
		{"detected target over detected source", detected,
			`os_family = 'Windows', device_type = 'workstation', device_type_source = 'inferred'`, false, false},
		{"empty target OS stays empty", noValues, detected, false, true},
		{"detected target over empty source", detected, noValues, false, false},
		{"only the source OS is manual", detected, `os_family = 'BSD', os_source = 'manual'`, true, false},
		{"manual unknown type over inferred type", detected, manualUnknown, false, true},
		{"inferred type under manual unknown target", manualUnknown, detected, false, false},
		{"inferred type over inferred unknown target", inferredUnknown, detected, false, true},
		{"inferred unknown target over empty source", inferredUnknown, noValues, false, false},
		{"inferred unknown source over empty target", noValues, inferredUnknown, false, true},
		{"manual source over empty target", noValues, manual, true, true},
		{"name without a family over empty source", nameOnly, noValues, false, false},
		{"name with an empty family over empty source", nameOnlyEmpty, noValues, false, false},
		{"name with an empty family over source with empty strings", nameOnlyEmpty, emptyOS, false, false},
		{"name without a family over detected source", nameOnly, detected, false, true},
		{"name without a family over name without a family", nameOnly, `os_name = 'Other device'`, false, false},
		{"manual source over name without a family", nameOnly, manual, true, true},
		{"empty target over source name without a family", noValues, nameOnly, false, false},
		{"target with empty strings over source name with an empty family", emptyOS, nameOnlyEmpty, false, false},
		{"detected target over source name without a family", detected, nameOnly, false, false},
		{"empty target over version alone", noValues, versionOnly, false, false},
		{"version alone over empty source", versionOnly, noValues, false, false},
		{"version alone over name without a family", versionOnly, nameOnly, false, false},
		{"empty target over details alone", noValues, detailsOnly, false, false},
		{"version alone over details alone", versionOnly, detailsOnly, false, false},
		{"unknown type with evidence over one without", bareUnknown, inferredUnknown, false, true},
		{"unknown type with evidence kept", inferredUnknown, bareUnknown, false, false},
		{"unknown type with evidence over one with empty evidence", bareUnknown + `, device_type_evidence = 'null'`,
			inferredUnknown, false, true},
		{"unknown type without evidence over empty target", noValues, bareUnknown, false, true},
		{"empty details over empty target", noValues, `os_details = '{}'`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := addProductTestHost(t, database, "192.0.2.242")
			source := addProductTestHost(t, database, "192.0.2.243")
			for id, values := range map[uuid.UUID]string{target: tc.target, source: tc.source} {
				_, err := database.ExecContext(ctx, `UPDATE hosts SET `+values+` WHERE id = $1`, id)
				require.NoError(t, err)
			}
			wantOS, wantType := read(t, target)
			sourceOS, sourceType := read(t, source)
			if tc.sourceOSWins {
				wantOS = sourceOS
			}
			if tc.sourceTypeWins {
				wantType = sourceType
			}

			_, err := repo.MergeHosts(ctx, target, source)
			require.NoError(t, err)

			gotOS, gotType := read(t, target)
			assert.JSONEq(t, wantOS, gotOS)
			assert.JSONEq(t, wantType, gotType)
		})
	}
}

// #1952: a merge keeps a hostname a user typed, whichever host has it, over one
// from an automatic or unknown source. In every other case the target keeps its
// own hostname if it has one. The hostname and its source move together. A blank
// hostname counts as none, and a host left without one has no source either.
func TestMergeHosts_KeepsHandTypedHostname(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	// A hostname and its source; nil is NULL.
	type name [2]any
	var (
		none    = name{nil, nil}
		ptr     = name{"ptr.example", "ptr"}
		mdns    = name{"mdns.example", "mdns"}
		snmp    = name{"snmp.example", "snmp"}
		cert    = name{"cert.example", "cert"}
		manual  = name{"typed.example", "manual"}
		manual2 = name{"typed-too.example", "manual"}
		// NULL means the origin is not known: UpsertForScan and CreateOrUpdate store
		// names without a source, and migration 083 reset the source of older ones.
		unknown = name{"unknown.example", nil}
		// A source says nothing without a name.
		empty       = name{"", nil}
		emptyManual = name{"", "manual"}
		nullManual  = name{nil, "manual"}
		// Before #1953 a hostname of only whitespace could be saved.
		spaces     = name{"   ", "manual"}
		whitespace = name{" \t\n\r\f\v", "manual"}
		// Before #1978 one of only invisible characters could be.
		noBreak   = name{"\u00a0", "manual"}
		invisible = name{" \u200b\u2060\ufeff", "manual"}
		joiners   = name{"\u200c\u200d", "manual"}
		joined    = name{"می\u200cخواهم", "manual"}
	)
	read := func(t *testing.T, id uuid.UUID) (got name) {
		t.Helper()
		var pair []byte
		require.NoError(t, database.QueryRowContext(ctx,
			`SELECT jsonb_build_array(hostname, hostname_source) FROM hosts WHERE id = $1`, id).Scan(&pair))
		require.NoError(t, json.Unmarshal(pair, &got))
		return got
	}

	for _, tc := range []struct {
		name                 string
		target, source, want name
	}{
		{"manual source over ptr target", ptr, manual, manual},
		{"manual source over mdns target", mdns, manual, manual},
		{"manual source over snmp target", snmp, manual, manual},
		{"manual source over cert target", cert, manual, manual},
		{"manual source over target of unknown origin", unknown, manual, manual},
		{"manual target over manual source", manual, manual2, manual},
		{"manual target over ptr source", manual, ptr, manual},
		{"manual target over source of unknown origin", manual, unknown, manual},
		{"ptr target over mdns source", ptr, mdns, ptr},
		{"ptr target over source of unknown origin", ptr, unknown, ptr},
		{"target of unknown origin over ptr source", unknown, ptr, unknown},
		{"manual source over unnamed target", none, manual, manual},
		{"ptr source over unnamed target", none, ptr, ptr},
		{"source of unknown origin over unnamed target", none, unknown, unknown},
		{"ptr source over target with an empty name", empty, ptr, ptr},
		{"ptr source over target with an empty manual name", emptyManual, ptr, ptr},
		{"manual target over unnamed source", manual, none, manual},
		{"ptr target over unnamed source", ptr, none, ptr},
		{"ptr target over source with an empty manual name", ptr, emptyManual, ptr},
		{"ptr target over manual source of only spaces", ptr, spaces, ptr},
		{"ptr target over manual source of other whitespace", ptr, whitespace, ptr},
		{"target of unknown origin over manual source of only spaces", unknown, spaces, unknown},
		{"ptr source over manual target of only spaces", spaces, ptr, ptr},
		{"ptr source over manual target of other whitespace", whitespace, ptr, ptr},
		{"ptr target over manual source of only a no-break space", ptr, noBreak, ptr},
		{"ptr target over manual source of only invisible characters", ptr, invisible, ptr},
		{"ptr target over manual source of only joiners", ptr, joiners, ptr},
		{"ptr source over manual target of only a no-break space", noBreak, ptr, ptr},
		{"ptr source over manual target of only invisible characters", invisible, ptr, ptr},
		{"manual source with a joiner over ptr target", ptr, joined, joined},
		{"unnamed target and manual source of only invisible characters", none, invisible, none},
		{"both of only invisible characters", invisible, joiners, none},
		{"both unnamed", none, none, none},
		{"unnamed target and source with an empty manual name", none, emptyManual, none},
		{"unnamed target and source with a source but no name", none, nullManual, none},
		{"unnamed target and manual source of only spaces", none, spaces, none},
		{"manual target of only spaces and unnamed source", spaces, none, none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := addProductTestHost(t, database, "192.0.2.242")
			source := addProductTestHost(t, database, "192.0.2.243")
			for id, n := range map[uuid.UUID]name{target: tc.target, source: tc.source} {
				_, err := database.ExecContext(ctx,
					`UPDATE hosts SET hostname = $2, hostname_source = $3 WHERE id = $1`, id, n[0], n[1])
				require.NoError(t, err)
			}

			_, err := repo.MergeHosts(ctx, target, source)
			require.NoError(t, err)

			assert.Equal(t, tc.want, read(t, target))
		})
	}
}

// TestHostDHCPIdentity_ResolveSameHostVendor checks the vendor a same_host
// resolution leaves: the new MAC's vendor when it has one, and none when the
// new MAC has no vendor, rather than the vendor of the MAC it replaced.
func TestHostDHCPIdentity_ResolveSameHostVendor(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	for _, tc := range []struct {
		name, ip, oldMAC, newMAC, conflictVendor string
		wantVendor                               *string
	}{
		{name: "conflict vendor replaces the old one", ip: "192.0.2.240",
			oldMAC: "00:11:22:33:44:c0", newMAC: "fc:ff:ff:00:00:c1", conflictVendor: "Beta",
			wantVendor: func() *string { v := "Beta"; return &v }()},
		{name: "no vendor clears the old one", ip: "192.0.2.241",
			oldMAC: "00:11:22:33:44:c2", newMAC: "fc:ff:ff:00:00:c3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &Host{ID: uuid.New(), IPAddress: IPAddr{IP: net.ParseIP(tc.ip)}, Status: HostStatusUp}
			require.NoError(t, repo.CreateOrUpdate(ctx, host))
			t.Cleanup(func() { _, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id = $1", host.ID) })
			_, err := database.ExecContext(ctx,
				`UPDATE hosts SET mac_address = $2::macaddr, vendor = 'Acme' WHERE id = $1`, host.ID, tc.oldMAC)
			require.NoError(t, err)
			_, err = database.ExecContext(ctx,
				`INSERT INTO host_mac_conflicts (host_id, reported_mac, vendor)
				 VALUES ($1, $2::macaddr, NULLIF($3, ''))`,
				host.ID, tc.newMAC, tc.conflictVendor)
			require.NoError(t, err)

			_, err = repo.ResolveHostMACConflict(ctx, host.ID, tc.newMAC, MACConflictActionSameHost)
			require.NoError(t, err)

			got, err := repo.GetHost(ctx, host.ID)
			require.NoError(t, err)
			require.NotNil(t, got.MACAddress)
			assert.Equal(t, tc.newMAC, got.MACAddress.String())
			assert.Equal(t, tc.wantVendor, got.Vendor)
		})
	}
}

func TestDiscoveryDHCP_MoveAndSwap(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	discRepo := NewDiscoveryRepository(database)
	hostRepo := NewHostRepository(database)

	const (
		subnet = "198.51.100.0/24"
		ip1    = "198.51.100.10"
		ip2    = "198.51.100.20"
		ip3    = "198.51.100.30"
		mac1   = "bc:24:11:10:00:01"
		mac2   = "bc:24:11:10:00:02"
	)

	// Sweep 1: discover host1 at ip1 and host2 at ip2.
	_, err := discRepo.RecordDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip1, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac1,
	}, subnet, nil, true)
	require.NoError(t, err)
	_, err = discRepo.RecordDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip2, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac2,
	}, subnet, nil, true)
	require.NoError(t, err)

	h1, err := hostRepo.GetByIP(ctx, IPAddr{IP: net.ParseIP(ip1)})
	require.NoError(t, err)
	h2, err := hostRepo.GetByIP(ctx, IPAddr{IP: net.ParseIP(ip2)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = database.ExecContext(ctx, "DELETE FROM hosts WHERE id IN ($1, $2)", h1.ID, h2.ID)
	})

	// Sweep 2: host1 moves via DHCP from ip1 → ip3 (ip1 silent).
	_, err = discRepo.RecordDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip3, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac1,
	}, subnet, nil, true)
	require.NoError(t, err)

	moved1, err := hostRepo.GetHost(ctx, h1.ID)
	require.NoError(t, err)
	assert.Equal(t, ip3, moved1.IPAddress.String())
	assert.False(t, moved1.IPVacated)

	hist1, err := hostRepo.GetHostIPHistory(ctx, h1.ID)
	require.NoError(t, err)
	require.Len(t, hist1, 2)
	assert.Equal(t, ip3, hist1[0].IPAddress)
	assert.True(t, hist1[0].IsCurrent)
	assert.Equal(t, ip1, hist1[1].IPAddress)
	assert.False(t, hist1[1].IsCurrent)

	// Sweep 3: host1 (ip3) and host2 (ip2) swap IPs in a single sweep without
	// emitting any spurious "gone" status transition.
	out1, err := discRepo.RecordDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip3, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac2,
	}, subnet, nil, true)
	require.NoError(t, err)
	assert.Equal(t, h1.ID, out1.VacatedHostID)
	assert.Equal(t, ip2, out1.MovedFromIP)

	out2, err := discRepo.RecordDiscoveredHost(ctx, &DiscoveredHost{
		IPAddress: ip2, Status: HostStatusUp, Method: DiscoveryMethodARP, MACAddress: mac1,
	}, subnet, nil, true)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, out2.VacatedHostID)

	require.NoError(t, discRepo.MarkVacatedHostsGone(ctx, []uuid.UUID{out1.VacatedHostID}))

	swapped1, err := hostRepo.GetHost(ctx, h1.ID)
	require.NoError(t, err)
	assert.Equal(t, ip2, swapped1.IPAddress.String())
	assert.False(t, swapped1.IPVacated)
	assert.Equal(t, HostStatusUp, swapped1.Status)

	swapped2, err := hostRepo.GetHost(ctx, h2.ID)
	require.NoError(t, err)
	assert.Equal(t, ip3, swapped2.IPAddress.String())
	assert.False(t, swapped2.IPVacated)
	assert.Equal(t, HostStatusUp, swapped2.Status)

	var goneEvents int
	require.NoError(t, database.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM host_status_events WHERE host_id IN ($1, $2) AND to_status = 'gone'`,
		h1.ID, h2.ID).Scan(&goneEvents))
	assert.Zero(t, goneEvents, "A↔B swap must not emit spurious gone transitions")
	assert.False(t, swapped2.IPVacated)
}

// A merge is not a sighting: the address history keeps the times at which
// sweeps saw the two records. A row both records have for one address takes
// the earlier first and the later last time, and a record without history gets
// a row with the time of the merge.
func TestMergeHosts_KeepsAddressHistoryTimes(t *testing.T) {
	database := newHostScratchDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	const targetIP, sourceIP, sharedIP, unseenIP = "198.18.177.80", "198.18.177.81", "198.18.177.82", "198.18.177.83"
	targetID, sourceID, unseenID, vacatedID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	_, err := database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, status, first_seen, last_seen)
		VALUES ($1, $2, 'up', NOW() - INTERVAL '9 days', NOW() - INTERVAL '1 hour'),
		       ($3, $4, 'up', NOW() - INTERVAL '20 days', NOW() - INTERVAL '10 days'),
		       ($5, $6, 'up', NOW() - INTERVAL '30 days', NOW() - INTERVAL '25 days')`,
		targetID, targetIP, sourceID, sourceIP, unseenID, unseenIP)
	require.NoError(t, err)
	// An older record at the target's address that no sweep ever saw.
	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, ip_vacated, status, first_seen, last_seen)
		VALUES ($1, $2, TRUE, 'gone', NOW() - INTERVAL '40 days', NOW() - INTERVAL '35 days')`,
		vacatedID, targetIP)
	require.NoError(t, err)
	// Hours ago: first and last sighting of each address. The target and the
	// source were both seen at sharedIP, the source both earlier and later.
	_, err = database.ExecContext(ctx, `
		INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen, is_current)
		SELECT v.host_id, v.ip::inet, NOW() - v.first_hours * INTERVAL '1 hour',
		       NOW() - v.last_hours * INTERVAL '1 hour', v.is_current
		FROM (VALUES ($1::uuid, $2, 200, 2, TRUE), ($1, $5, 400, 300, FALSE),
		             ($3::uuid, $4, 480, 240, TRUE), ($3, $5, 600, 250, FALSE)
		) AS v(host_id, ip, first_hours, last_hours, is_current)`,
		targetID, targetIP, sourceID, sourceIP, sharedIP)
	require.NoError(t, err)

	type row struct {
		IP         string `db:"ip"`
		FirstHours int    `db:"first_hours"`
		LastHours  int    `db:"last_hours"`
		IsCurrent  bool   `db:"is_current"`
	}
	history := func() []row {
		var rows []row
		require.NoError(t, database.SelectContext(ctx, &rows, `
			SELECT host(ip_address) AS ip, is_current,
			       ROUND(EXTRACT(EPOCH FROM (NOW() - first_seen)) / 3600)::int AS first_hours,
			       ROUND(EXTRACT(EPOCH FROM (NOW() - last_seen)) / 3600)::int AS last_hours
			FROM host_ip_history WHERE host_id = $1 ORDER BY ip_address`, targetID))
		return rows
	}

	_, err = repo.MergeHosts(ctx, targetID, sourceID)
	require.NoError(t, err)
	folded := make([]row, 0, 4)
	folded = append(folded,
		row{IP: targetIP, FirstHours: 200, LastHours: 2, IsCurrent: true},
		row{IP: sourceIP, FirstHours: 480, LastHours: 240},
		row{IP: sharedIP, FirstHours: 600, LastHours: 250},
	)
	assert.Equal(t, folded, history())

	// The record without history shares the target's address, which has one.
	_, err = repo.MergeHosts(ctx, targetID, vacatedID)
	require.NoError(t, err)
	assert.Equal(t, folded, history())

	_, err = repo.MergeHosts(ctx, targetID, unseenID)
	require.NoError(t, err)
	assert.Equal(t, append(folded, row{IP: unseenIP, FirstHours: 720, LastHours: 600}), history())
}

// A merged host that takes over the source's address takes its misses too, so
// one silent sweep cannot mark it gone for misses at its old address (#1768).
func TestMergeHosts_AdoptedAddressKeepsItsMisses(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)
	const oldIP, activeIP = "198.18.176.80", "198.18.176.81"
	targetID, sourceID := uuid.New(), uuid.New()
	runID := newDiscoveryRun(ctx, t, database)
	t.Cleanup(func() {
		_, _ = database.ExecContext(ctx, `DELETE FROM hosts WHERE id IN ($1, $2)`, targetID, sourceID)
		_, _ = database.ExecContext(ctx, `DELETE FROM discovery_jobs WHERE id = $1`, runID)
	})
	_, err := database.ExecContext(ctx, `DELETE FROM hosts WHERE ip_address IN ($1, $2)`, oldIP, activeIP)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `
		INSERT INTO hosts (id, ip_address, ip_vacated, status, timeout_count, last_seen, last_timeout_at)
		VALUES ($1, $2, TRUE, 'gone', 5, NOW() - INTERVAL '1 day', NOW() - INTERVAL '1 minute'),
		       ($3, $4, FALSE, 'up', 1, NOW() - INTERVAL '1 hour', NOW() - INTERVAL '5 minutes')`,
		targetID, oldIP, sourceID, activeIP)
	require.NoError(t, err)

	_, err = repo.MergeHosts(ctx, targetID, sourceID)
	require.NoError(t, err)
	gone, err := repo.MarkGoneHosts(ctx, activeIP+"/32", nil, nil, runID, 3)
	require.NoError(t, err)

	assert.Zero(t, gone)
	merged, err := repo.GetHost(ctx, targetID)
	require.NoError(t, err)
	assert.Equal(t, HostStatusUp, merged.Status)
	assert.Equal(t, 2, merged.TimeoutCount)
}

// #1978: a custom name without a visible character counts as none in a merge.
func TestMergeHosts_IgnoresBlankCustomName(t *testing.T) {
	database := connectTestDB(t)
	ctx := context.Background()
	repo := NewHostRepository(database)

	for _, tc := range []struct {
		name                 string
		target, source, want any
	}{
		{"target keeps its own", "Front desk", "Back office", "Front desk"},
		{"source over none", nil, "Back office", "Back office"},
		{"source over empty", "", "Back office", "Back office"},
		{"source over whitespace", " \u00a0", "Back office", "Back office"},
		{"source over invisible characters", "\u200b\u2060\ufeff", "Back office", "Back office"},
		{"target over invisible characters", "Front desk", "\u200b", "Front desk"},
		{"joiners in a name are kept", "\u200b", "👩\u200d💻", "👩\u200d💻"},
		{"none and invisible characters", nil, "\u200d", nil},
		{"both blank", " ", "\u200b", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := addProductTestHost(t, database, "192.0.2.242")
			source := addProductTestHost(t, database, "192.0.2.243")
			for id, name := range map[uuid.UUID]any{target: tc.target, source: tc.source} {
				_, err := database.ExecContext(ctx, `UPDATE hosts SET custom_name = $2 WHERE id = $1`, id, name)
				require.NoError(t, err)
			}

			_, err := repo.MergeHosts(ctx, target, source)
			require.NoError(t, err)

			var got any
			require.NoError(t, database.QueryRowContext(ctx,
				`SELECT custom_name FROM hosts WHERE id = $1`, target).Scan(&got))
			assert.Equal(t, tc.want, got)
		})
	}
}
