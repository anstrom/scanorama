//go:build integration

package db

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/osfamily"
)

// detection is a stored host-os observation.
type detection struct {
	Family, Name, Version string
	At                    time.Time
}

// detections lists what scans detected on a host, oldest first.
func (p *precedence) detections(id uuid.UUID) []detection {
	p.t.Helper()
	rows, err := p.db.QueryContext(p.ctx, `
		SELECT evidence->0->>'family', evidence->0->>'name', evidence->0->>'version', observed_at
		FROM identity_observations WHERE host_id = $1 AND source = 'host-os' ORDER BY observed_at, id`, id)
	require.NoError(p.t, err)
	defer func() { _ = rows.Close() }()
	out := make([]detection, 0)
	for rows.Next() {
		var d detection
		require.NoError(p.t, rows.Scan(&d.Family, &d.Name, &d.Version, &d.At))
		d.At = d.At.UTC()
		out = append(out, d)
	}
	require.NoError(p.t, rows.Err())
	return out
}

// snapshot is taken before a read begins, to prove its period.
func (p *precedence) snapshot() string {
	p.t.Helper()
	snapshot, err := p.hosts.ScanSnapshot(p.ctx)
	require.NoError(p.t, err)
	return snapshot
}

// detect stores an OS the way a scan does, and reports whether the host shows it.
func (p *precedence) detect(id uuid.UUID, d detection) bool {
	p.t.Helper()
	return p.detectSince(p.snapshot(), id, d)
}

func (p *precedence) detectSince(snapshot string, id uuid.UUID, d detection) bool {
	p.t.Helper()
	var ip string
	require.NoError(p.t, p.db.QueryRowContext(p.ctx, `SELECT host(ip_address) FROM hosts WHERE id = $1`, id).Scan(&ip))
	shown, err := p.hosts.UpdateDetectedOS(p.ctx, ip, EvidenceRead{Snapshot: snapshot, ObservedAt: d.At}, &Host{
		ID: id, OSFamily: &d.Family, OSName: &d.Name, OSVersion: &d.Version, OSDetails: osDetailsJSON(p.t, d),
		OSDetectedAt: &d.At, OSConfidence: new(100),
	})
	require.NoError(p.t, err)
	return shown
}

// detectedOS stores what a scan would have found out about the OS, beside the columns
// and without a period.
func (f *retentionFixture) detectedOS(id uuid.UUID, name string) {
	f.t.Helper()
	f.exec(`INSERT INTO identity_observations (host_id, observed_at, address, source, evidence)
		SELECT id, now(), ip_address, 'host-os', jsonb_build_array(jsonb_build_object('signal', 'os', 'name', $2::text))
		FROM hosts WHERE id = $1`, id, name)
}

func osDetailsJSON(t *testing.T, d detection) JSONB {
	t.Helper()
	details, err := json.Marshal(map[string]any{
		"open_and_closed_tcp": true,
		"name":                d.Name, "os_family": d.Family, "generation": d.Version,
		"device_class": "general purpose",
	})
	require.NoError(t, err)
	return details
}

// report imports an observation about the OS from another source than the scanner.
func (p *precedence) report(id uuid.UUID, ip, name, version string, at time.Time) {
	p.t.Helper()
	_, err := p.identity.Host(p.ctx, id, &identity.Observation{
		Subject: identity.Subject{Address: ip}, ObservedAt: at,
		Evidence: []identity.Evidence{{Signal: "os", Name: name, Version: version}},
	})
	require.NoError(p.t, err)
}

// settle makes the hosts have their addresses for long. That proves the period of an
// import, which has no snapshot.
func (p *precedence) settle() {
	p.exec(`UPDATE address_periods SET changed_at = now() - interval '1 year'`)
}

func hoursAgo(n int) time.Time {
	return time.Now().UTC().Truncate(time.Microsecond).Add(-time.Duration(n) * time.Hour)
}

// Every detection is an observation, also without a name, under a pin or stored late,
// and only the newest one of the scanner counts.
func TestOSCapture_Detections(t *testing.T) {
	old, at, later := hoursAgo(3), hoursAgo(2), hoursAgo(1)
	ubuntu := detection{osfamily.Linux, "Ubuntu", "22.04", at}
	for _, tc := range []struct {
		name   string
		second detection
		late   bool
		scoped []string
	}{
		{"repeated later", detection{osfamily.Linux, "Ubuntu", "22.04", later}, false, []string{"ubuntu accepted"}},
		{"another OS", detection{osfamily.Linux, "Debian", "12", later}, false, []string{"debian accepted"}},
		{"older and stored late", detection{osfamily.Linux, "Debian", "12", old}, true, []string{"ubuntu accepted"}},
		{"a name outside the catalog", detection{osfamily.Linux, "Linux 5.4", "5.X", later}, false, []string{}},
		{"only a family", detection{osfamily.Linux, "", "", later}, false, []string{}},
		{"nothing certain", detection{"", "", "", later}, false, []string{}},
	} {
		for _, pinned := range []bool{false, true} {
			name := tc.name
			if pinned {
				name += " under a pin"
			}
			want := []detection{ubuntu, tc.second}
			if tc.late {
				want = []detection{tc.second, ubuntu}
			}
			t.Run(name, func(t *testing.T) {
				p := newPrecedence(t)
				id := p.host("192.0.2.10")
				if pinned {
					p.pin(id, &ManualOS{Family: osfamily.Embedded, Name: "DSM", Reason: "label"})
					require.Empty(t, p.detections(id), "a pin is no detection")
				}
				require.True(t, p.detect(id, ubuntu))
				assert.Equal(t, !tc.late, p.detect(id, tc.second))
				assert.Equal(t, want, p.detections(id))
				if pinned {
					assert.Equal(t, [3]string{"Embedded", "DSM", "manual"}, p.os(id))
					assert.Contains(t, p.current(id), "synology-dsm accepted")
					// Another pin isn't a detection either, nor is the reset.
					p.pin(id, &ManualOS{Family: osfamily.BSD, Name: "pfSense"})
					p.pin(id, nil)
					assert.Equal(t, want, p.detections(id))
				}
				assert.Equal(t, tc.scoped, p.current(id))
				newest := want[1]
				if newest.Name == "Linux 5.4" {
					newest.Name = ""
				}
				assert.Equal(t, [3]string{newest.Family, newest.Name, ""}, p.os(id))
				host, err := p.hosts.GetHost(p.ctx, id)
				require.NoError(t, err)
				if pinned && newest.Family == "" && newest.Name == "" {
					assert.Nil(t, host.OSDetectedAt, "no accepted OS to restore")
				} else {
					require.NotNil(t, host.OSDetectedAt)
					assert.True(t, newest.At.Equal(*host.OSDetectedAt), "a reset keeps the time of the detection")
				}
			})
		}
	}
}

// Two detections of one time are both kept. The one with the higher observation ID is
// newer, for what is shown as for the inventory, in whatever order they came.
func TestOSCapture_SameTime(t *testing.T) {
	p := newPrecedence(t)
	at := hoursAgo(1)
	for i, products := range []map[string]string{{"Ubuntu": "ubuntu", "Debian": "debian"}, {"Ubuntu": "ubuntu"}} {
		for n := range 5 { // the IDs are random
			id := p.host(fmt.Sprintf("192.0.2.%d", 10+10*i+n))
			second := detection{osfamily.Linux, "Ubuntu", "", at}
			if len(products) > 1 {
				second.Name = "Debian"
			}
			require.True(t, p.detect(id, detection{osfamily.Linux, "Ubuntu", "", at}))
			first := p.newestDetection(id)
			replaced := p.detect(id, second)
			seen := p.detections(id)
			require.Len(t, seen, 2)
			assert.Equal(t, p.newestDetection(id) != first, replaced)
			assert.Equal(t, [3]string{osfamily.Linux, seen[1].Name, ""}, p.os(id))
			assert.Equal(t, []string{products[seen[1].Name] + " accepted"}, p.current(id))
			_, err := p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: osfamily.Linux, Name: seen[1].Name})
			assert.NoError(t, err)
		}
	}
}

func (p *precedence) newestDetection(id uuid.UUID) (observation string) {
	p.t.Helper()
	require.NoError(p.t, p.db.QueryRowContext(p.ctx, `SELECT id FROM identity_observations
		WHERE host_id = $1 AND source = 'host-os' ORDER BY observed_at DESC, id DESC LIMIT 1`, id).Scan(&observation))
	return observation
}

// A detection counts only for the period of the address that it was read in.
func TestOSCapture_AddressPeriod(t *testing.T) {
	const none = "no detected OS"
	leave := func(p *precedence, id uuid.UUID) {
		p.exec(`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, id)
		p.exec(`UPDATE hosts SET ip_vacated = FALSE WHERE id = $1`, id)
	}
	for name, tc := range map[string]struct {
		detect func(p *precedence, id uuid.UUID, d detection) (shown bool)
		shown  bool
		fails  string
	}{
		"read during the change": {func(p *precedence, id uuid.UUID, d detection) bool {
			before := p.snapshot()
			leave(p, id)
			return p.detectSince(before, id, d)
		}, false, none},
		"read before the change": {func(p *precedence, id uuid.UUID, d detection) bool {
			shown := p.detect(id, d)
			leave(p, id)
			return shown
		}, true, none},
		"read after the change": {func(p *precedence, id uuid.UUID, d detection) bool {
			leave(p, id)
			return p.detect(id, d) // whatever the clock of the scanner says
		}, true, ""},
		"unknown period": {func(p *precedence, id uuid.UUID, d detection) bool {
			return p.detectSince("", id, d)
		}, true, none},
	} {
		for _, pinned := range []bool{false, true} {
			if pinned {
				name += " under a pin"
			}
			t.Run(name, func(t *testing.T) {
				p := newPrecedence(t)
				id := p.host("192.0.2.10")
				if pinned {
					p.pin(id, &ManualOS{Family: osfamily.BSD})
				}
				ubuntu := detection{osfamily.Linux, "Ubuntu", "", hoursAgo(1)}
				assert.Equal(t, tc.shown, tc.detect(p, id, ubuntu))
				if tc.shown {
					assert.Equal(t, []detection{ubuntu}, p.detections(id))
				} else {
					assert.Empty(t, p.detections(id), "not the answer of this host")
				}
				p.pin(id, nil)
				_, err := p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: osfamily.Linux, Name: "Ubuntu"})
				if tc.fails == "" {
					assert.NoError(t, err)
				} else {
					assert.ErrorContains(t, err, tc.fails)
				}
			})
		}
	}
}

// Only a single detected OS can be confirmed, as the client displayed it.
func TestConfirmOS_Sources(t *testing.T) {
	const ip = "192.0.2.10"
	at, later := hoursAgo(2), hoursAgo(1)
	type other struct {
		name, version string
		at            time.Time
	}
	const changed, none = "has changed", "no detected OS"
	for _, tc := range []struct {
		name  string
		scan  detection
		other *other
		seen  SeenOS
		fails string
	}{
		{"one source", detection{osfamily.Linux, "Ubuntu", "24.04", at}, nil,
			SeenOS{osfamily.Linux, "Ubuntu", "24.04"}, ""},
		{"detected under an alias", detection{osfamily.Linux, "Ubuntu Linux", "24.04", at}, nil,
			SeenOS{osfamily.Linux, "Ubuntu", "24.04"}, ""},
		{"another version than displayed", detection{osfamily.Linux, "Ubuntu", "24.04", at}, nil,
			SeenOS{osfamily.Linux, "Ubuntu", "22.04"}, changed},
		{"only a family", detection{osfamily.Linux, "", "", at}, nil, SeenOS{Family: osfamily.Linux}, ""},
		{"nothing certain", detection{"", "", "", at}, nil, SeenOS{Family: osfamily.Linux}, none},
		{"expired", detection{osfamily.Linux, "Ubuntu", "", hoursAgo(31 * 24)}, nil,
			SeenOS{Family: osfamily.Linux, Name: "Ubuntu"}, none},
		{"sources conflict", detection{osfamily.Linux, "Debian", "12", at}, &other{"Ubuntu", "22.04", at},
			SeenOS{osfamily.Linux, "Debian", "12"}, none},
		{"sources conflict, the newer one", detection{osfamily.Linux, "Debian", "12", at},
			&other{"Ubuntu", "22.04", later}, SeenOS{osfamily.Linux, "Ubuntu", "22.04"}, none},
		{"an expired source conflicts no more", detection{osfamily.Linux, "Debian", "12", at},
			&other{"Ubuntu", "22.04", hoursAgo(31 * 24)}, SeenOS{osfamily.Linux, "Debian", "12"}, ""},
		{"two versions, none displayed", detection{osfamily.Linux, "Ubuntu", "24.04", at},
			&other{"Ubuntu", "22.04", at}, SeenOS{Family: osfamily.Linux, Name: "Ubuntu"}, ""},
		{"one of two versions", detection{osfamily.Linux, "Ubuntu", "24.04", at},
			&other{"Ubuntu", "22.04", at}, SeenOS{osfamily.Linux, "Ubuntu", "24.04"}, changed},
		{"the version of the newest source", detection{osfamily.Linux, "Ubuntu", "24.04", later},
			&other{"Ubuntu Linux", "22.04", at}, SeenOS{osfamily.Linux, "Ubuntu", "24.04"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPrecedence(t)
			id := p.host(ip)
			p.settle()
			require.True(t, p.detect(id, tc.scan))
			if tc.other != nil {
				p.report(id, ip, tc.other.name, tc.other.version, tc.other.at)
			}
			before := p.detections(id)
			host, err := p.hosts.ConfirmOS(p.ctx, id, tc.seen)
			assert.Equal(t, before, p.detections(id), "a confirmation is no detection")
			if tc.fails != "" {
				require.True(t, errors.IsConflict(err), "%v", err)
				require.ErrorContains(t, err, tc.fails)
				assert.Empty(t, p.os(id)[2])
				return
			}
			require.NoError(t, err)
			assert.Equal(t, [4]string{tc.seen.Family, tc.seen.Name, tc.seen.Version, "confirmed"},
				[4]string{value(host.OSFamily), value(host.OSName), value(host.OSVersion), value(host.OSSource)})
		})
	}
}

func testIdentityCatalog(t *testing.T) *identity.Catalog {
	t.Helper()
	catalog, err := identity.DefaultCatalog()
	require.NoError(t, err)
	return catalog
}

// A bulk change pins and resets each listed host on its own detection.
func TestOSCapture_BulkChange(t *testing.T) {
	p := newPrecedence(t)
	a, b, other := p.host("192.0.2.10"), p.host("192.0.2.11"), p.host("192.0.2.12")
	seen := map[uuid.UUID][]detection{
		a:     {{osfamily.Linux, "Debian", "12", hoursAgo(3)}},
		b:     {{osfamily.Linux, "Ubuntu", "24.04", hoursAgo(2)}},
		other: {},
	}
	for id, list := range seen {
		for _, d := range list {
			require.True(t, p.detect(id, d))
		}
	}
	n, err := p.hosts.BulkSetOS(p.ctx, []uuid.UUID{a, b, other, uuid.New()},
		&ManualOS{Family: osfamily.Embedded, Name: "DSM"})
	require.NoError(t, err)
	assert.EqualValues(t, 3, n)
	for id := range seen {
		assert.Contains(t, p.current(id), "synology-dsm accepted")
	}

	// Resetting two of them leaves the pin of the third.
	_, err = p.hosts.BulkSetOS(p.ctx, []uuid.UUID{a, b}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"debian accepted"}, p.current(a))
	assert.Equal(t, []string{"ubuntu accepted"}, p.current(b))
	assert.Equal(t, []string{"synology-dsm accepted"}, p.current(other))
	for id, list := range seen {
		assert.Equal(t, list, p.detections(id))
	}
}

// The inventory summary of the host list follows the same rules as the report.
func TestOSPin_HostSummary(t *testing.T) {
	p := newPrecedence(t)
	pinned, unlisted, detected := p.host("192.0.2.10"), p.host("192.0.2.11"), p.host("192.0.2.12")
	for _, id := range []uuid.UUID{unlisted, detected} {
		require.True(t, p.detect(id, detection{Family: osfamily.Linux, Name: "Debian", At: hoursAgo(1)}))
	}
	p.pin(pinned, &ManualOS{Family: osfamily.Linux, Name: "Ubuntu"})
	p.pin(unlisted, &ManualOS{Family: osfamily.Linux, Name: "Rocky Linux 9"})
	assert.Equal(t, "ubuntu", *p.resolve(pinned).Identity.OS.ProductID)
	assert.Equal(t, "Rocky Linux 9", *p.resolve(unlisted).Identity.OS.Label)
	assert.Equal(t, "debian", *p.resolve(detected).Identity.OS.ProductID)
}

// A reported platform is searchable even when the report supplies no kernel.
func TestHostCoverage_KnownOSWithoutFamily(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.10"
	named, unknown, linux := p.host(ip), p.host("192.0.2.11"), p.host("192.0.2.12")
	p.settle()
	p.exec("UPDATE hosts SET device_type='server',device_type_source='manual'")
	p.report(named, ip, "DSM", "7.2", hoursAgo(1))
	require.True(t, p.detect(linux, detection{Family: osfamily.Linux, At: hoursAgo(1)}))

	coverage, err := p.hosts.HostCoverage(p.ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, coverage.MissingOS)
	families, err := NewStatsRepository(p.db).HostsByOSFamily(p.ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []OSFamilyCount{{Family: OSFamilyUnknown, Count: 1},
		{Family: "DSM", Count: 1}, {Family: osfamily.Linux, Count: 1}}, families)
	for name, filters := range map[string]*HostFilters{
		"missing":   {Expr: &FilterExpr{Field: "missing", Cmp: "is", Value: MissingOS}},
		"os_family": {Expr: &FilterExpr{Field: "os_family", Cmp: "is", Value: OSFamilyUnknown}},
		"os":        {OSFamily: OSFamilyUnknown},
	} {
		ids, err := p.hosts.ListHostIDs(p.ctx, filters, 0)
		require.NoError(t, err)
		assert.ElementsMatch(t, []uuid.UUID{unknown}, ids, name)
	}

	assert.Equal(t, [3]string{"", "DSM", ""}, p.os(named), "no family is inferred from the product")
	assert.Equal(t, "synology-dsm", value(p.resolve(named).Identity.OS.ProductID))
	assert.Nil(t, p.resolve(unknown).Identity.OS.ProductID)
	assert.Nil(t, p.resolve(linux).Identity.OS.ProductID)
}

// Rows that migration 097 stored for a pin are no detections.
func TestOSCapture_IgnoresStoredOverrides(t *testing.T) {
	p := newPrecedence(t)
	const ip = "192.0.2.10"
	id := p.host(ip)
	p.exec(`INSERT INTO identity_observations (host_id, observed_at, address, source, state, evidence)
		SELECT $1, now(), $2, 'host-os', state, '[{"signal":"os","name":"Ubuntu"}]'
		FROM unnest($3::text[]) state`, id, ip, pq.Array([]string{"override", "withdrawn"}))
	assert.Empty(t, p.current(id))
	_, err := p.hosts.ConfirmOS(p.ctx, id, SeenOS{Family: osfamily.Linux, Name: "Ubuntu"})
	assert.ErrorContains(t, err, "no detected OS")
}

func TestStoredAndroidTVFingerprint(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.50")
	p.detect(id, detection{"Linux", "Android TV OS 11 (Linux 4.19)", "11", hoursAgo(1)})
	p.exec(`UPDATE identity_observations SET evidence=jsonb_set(evidence,'{0,device_class}','"media device"')
		WHERE host_id=$1 AND source='host-os'`, id)
	got := p.resolve(id).Identity.OS
	assert.Nil(t, got.Shown, "a media-device fingerprint belongs in the technical details")
	require.NotNil(t, got.NmapGuess)
	assert.Equal(t, "Android", got.NmapGuess.Family)
	assert.Equal(t, "Android TV OS 11 (Linux 4.19)", got.NmapGuess.Name)
	assert.Equal(t, "11", got.NmapGuess.Version)
	assert.Equal(t, "android-tv", testIdentityCatalog(t).OSTarget("Android TV OS").ProductID)
}

func TestWindowsSMBPrecedesSameSystemFingerprint(t *testing.T) {
	p := newPrecedence(t)
	address := 100
	for _, report := range []struct{ name, family string }{
		{"Windows 10 IoT Enterprise 17763", osfamily.Windows},
		{"Windows Embedded Standard 7601 Service Pack 1", osfamily.Embedded},
	} {
		t.Run(report.name, func(t *testing.T) {
			for _, smbFirst := range []bool{true, false} {
				address++
				id := p.host(fmt.Sprintf("192.0.2.%d", address))
				smbAt, nmapAt := hoursAgo(2), hoursAgo(1)
				if !smbFirst {
					smbAt, nmapAt = nmapAt, smbAt
				}
				smb := func() {
					p.exec(`INSERT INTO identity_observations(host_id,address,observed_at,period,source,evidence)
						SELECT id,ip_address,$2,address_period(ip_address),'smb',
						jsonb_build_array(jsonb_build_object(
							'signal','os','family','Windows','name',$3::text,'method','smb'))
						FROM hosts WHERE id=$1`, id, smbAt, report.name)
				}
				fingerprint := func() {
					p.detect(id, detection{osfamily.Windows, "Microsoft Windows 10 1607", "", nmapAt})
				}
				if smbFirst {
					smb()
					fingerprint()
				} else {
					fingerprint()
					smb()
				}
				got := p.resolve(id).Identity.OS
				assert.Equal(t, &report.name, got.Label)
				assert.Equal(t, &report.family, got.Family)
				assert.Equal(t, report.name, p.evidence(id).Detection.Name)
			}
		})
	}
}

func TestStoredEmbeddedOSFingerprints(t *testing.T) {
	p := newPrecedence(t)
	id := p.host("192.0.2.51")
	for _, match := range []struct{ name, oldFamily string }{
		{"Microsoft Windows CE 5.0", "Windows"},
		{"Windows XP Embedded SP3", "Windows"},
		{"VxWorks 6.9", "Other"},
	} {
		t.Run(match.name, func(t *testing.T) {
			p.detect(id, detection{match.oldFamily, match.name, "", time.Now().Add(-time.Second)})
			answer := p.resolve(id).Identity.OS
			assert.Nil(t, answer.Shown)
			require.NotNil(t, answer.NmapGuess)
			assert.Equal(t, osfamily.Embedded, answer.NmapGuess.Family)
			assert.Equal(t, match.name, answer.NmapGuess.Name)
		})
	}
}
