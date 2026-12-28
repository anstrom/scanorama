//go:build integration

package scanning

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// A host can lose its address between the lookup by address and the write of its
// script output, which is no longer its output then (#1940).
func TestStoreHostNSE_AddressChangedAfterLookup(t *testing.T) {
	database := setupTestDB(t)
	ctx := context.Background()
	const ip = "2001:db8:1940::10"

	for name, tc := range map[string]struct {
		update string
		kept   bool
	}{
		"pending conflict": {
			`INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, '02:00:00:00:00:01')`, false,
		},
		"kept its address": {`UPDATE hosts SET status = 'up' WHERE id = $1`, true},
		"moved":            {`UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1`, false},
		"marked vacated":   {`UPDATE hosts SET ip_vacated = TRUE WHERE id = $1`, false},
	} {
		t.Run(name, func(t *testing.T) {
			id := uuid.New()
			_, err := database.ExecContext(ctx,
				`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, id, ip)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := database.ExecContext(context.Background(), `DELETE FROM hosts WHERE id = $1`, id)
				assert.NoError(t, err)
			})
			_, err = database.ExecContext(ctx, tc.update, id)
			require.NoError(t, err)

			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			repo := db.NewBannerRepository(database)
			storeHostNSE(ctx, repo, id, &Host{Address: ip, Status: "up", Ports: []Port{
				{Number: 80, Protocol: "tcp", State: "open", NSE: &NSEData{HTTPTitle: "Example"}},
				{Number: 443, Protocol: "tcp", State: "open", NSE: &NSEData{
					HTTPTitle: "Example", SSLCert: &NSECertData{SubjectCN: "web.example.com"},
				}},
				{Number: 8443, Protocol: "tcp", State: "open", NSE: &NSEData{
					SSLCert: &NSECertData{SubjectCN: "admin.example.com"},
				}},
			}})

			banners, err := repo.ListPortBanners(ctx, id)
			require.NoError(t, err)
			certs, err := repo.ListCertificates(ctx, id)
			require.NoError(t, err)
			const dropped = "the host moved or has a pending MAC conflict"
			if tc.kept {
				assert.Len(t, banners, 2)
				assert.Len(t, certs, 2)
				assert.NotContains(t, logs.String(), dropped)
			} else {
				assert.Empty(t, banners)
				assert.Empty(t, certs)
				assert.Equal(t, 1, strings.Count(logs.String(), dropped), logs.String())
				assert.Contains(t, logs.String(), "host_id="+id.String())
			}
			assert.NotContains(t, logs.String(), "level=WARN")
		})
	}
}

// A write that fails says nothing about the address: it is logged as a failure,
// and the other writes are still tried.
func TestStoreHostNSE_FailedWriteIsNotADrop(t *testing.T) {
	database := setupTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	storeHostNSE(ctx, db.NewBannerRepository(database), uuid.New(), &Host{
		Address: "2001:db8:1940::20", Status: "up", Ports: []Port{
			{Number: 443, Protocol: "tcp", State: "open", NSE: &NSEData{
				HTTPTitle: "Example", SSLCert: &NSECertData{SubjectCN: "web.example.com"},
			}},
			{Number: 80, Protocol: "tcp", State: "open", NSE: &NSEData{HTTPTitle: "Example"}},
		}})

	assert.Equal(t, 2, strings.Count(logs.String(), "failed to upsert port banner"), logs.String())
	assert.Equal(t, 1, strings.Count(logs.String(), "failed to upsert certificate"), logs.String())
	assert.NotContains(t, logs.String(), "script output dropped")
}

// The address changes hands after the port batch commits but before NSE storage runs.
func TestRunNSEDataStorage_AddressTakenOver(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const ip = "192.0.2.207"
	jobID := uuid.New()
	createScanJobForTest(t, ctx, database, jobID, ip+"/32")

	stored, observations, err := storeHostResults(ctx, database, jobID, []Host{{
		Address: ip, Status: "up", Ports: []Port{{
			Number: 443, Protocol: "tcp", State: "open",
			NSE: &NSEData{HTTPTitle: "Original", SSLCert: &NSECertData{SubjectCN: "original.example"}},
		}},
	}})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Len(t, observations, 1)
	var original uuid.UUID
	require.NoError(t, database.GetContext(ctx, &original, "SELECT host_id FROM port_scans WHERE job_id = $1", jobID))
	require.Equal(t, original, stored[0].ID)

	_, err = database.ExecContext(ctx, "UPDATE hosts SET ip_address = ip_address + 1 WHERE id = $1", original)
	require.NoError(t, err)
	replacement := uuid.New()
	_, err = database.ExecContext(ctx,
		"INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')", replacement, ip)
	require.NoError(t, err)

	runNSEDataStorage(database, stored, observations)

	repo := db.NewBannerRepository(database)
	for _, id := range []uuid.UUID{original, replacement} {
		banners, err := repo.ListPortBanners(ctx, id)
		require.NoError(t, err)
		assert.Empty(t, banners)
		certs, err := repo.ListCertificates(ctx, id)
		require.NoError(t, err)
		assert.Empty(t, certs)
	}
}

// scriptHost adds a host at ip and returns a scan result of it, of which nmap read
// the scripts at read.
func scriptHost(t *testing.T, database *db.DB, ip string, read time.Time, ports ...Port) (uuid.UUID, *Host) {
	t.Helper()
	id := uuid.New()
	_, err := database.ExecContext(t.Context(),
		`INSERT INTO hosts (id, ip_address, status) VALUES ($1, $2, 'up')`, id, ip)
	require.NoError(t, err)
	snapshot, err := db.NewHostRepository(database).ScanSnapshot(t.Context())
	require.NoError(t, err)
	return id, &Host{Address: ip, Status: "up", ownershipSnapshot: snapshot, readAt: read, Ports: ports}
}

// nmap's script output is stored after the scan, but was read during it (#2156).
func TestStoreHostNSE_KeepsTheReadTime(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	read := time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond)
	id, host := scriptHost(t, database, "2001:db8:2156::10", read, Port{
		Number: 443, Protocol: "tcp", State: "open",
		NSE: &NSEData{HTTPTitle: "Example", SSLCert: &NSECertData{SubjectCN: "web.example.com"}},
	})
	storeHostNSE(ctx, db.NewBannerRepository(database), id, host)
	var title, cert time.Time
	require.NoError(t, database.QueryRowContext(ctx, `SELECT (b.script_origin).observed_at, (c.origin).observed_at
		FROM port_banners b JOIN certificates c USING (host_id, port) WHERE host_id = $1`, id).Scan(&title, &cert))
	assert.Equal(t, read, title.UTC())
	assert.Equal(t, read, cert.UTC())
}

// Stored certificates have no transport and count as those of the TCP port, which
// the certificate of a DTLS port is not (#2156).
func TestStoreHostNSE_CertificateOfUDPPort(t *testing.T) {
	database := setupTestDB(t)
	repo := db.NewBannerRepository(database)
	nse := func(name string) *NSEData { return &NSEData{Banner: name, SSLCert: &NSECertData{SubjectCN: name}} }
	id, host := scriptHost(t, database, "192.0.2.61", time.Now(),
		Port{Number: 443, Protocol: "tcp", State: "open", NSE: nse("tls.example.com")},
		Port{Number: 443, Protocol: "udp", State: "open", NSE: nse("dtls.example.com")},
		Port{Number: 4433, Protocol: "udp", State: "open", NSE: nse("dtls.example.com")})
	storeHostNSE(t.Context(), repo, id, host)
	certs, err := repo.ListCertificates(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, certs, 1)
	assert.Equal(t, "tls.example.com", *certs[0].SubjectCN)
	banners, err := repo.ListPortBanners(t.Context(), id)
	require.NoError(t, err)
	assert.Len(t, banners, 3, "what can be told apart is stored")
}

// A report that is stored late closed its ports when nmap saw them closed: what was
// read later stays evidence, and what was read before does not (#2156).
func TestStoreHostResults_LateReportClosesPortsAtItsTime(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const ip = "192.0.2.62"
	scanned := time.Now().Add(-10 * 24 * time.Hour)
	id, before := scriptHost(t, database, ip, time.Time{})
	repo, hosts := db.NewBannerRepository(database), db.NewHostRepository(database)
	for port, read := range map[int]time.Time{443: scanned.Add(time.Hour), 8443: scanned.Add(-time.Hour)} {
		name := "web.example.com"
		held, err := repo.UpsertCertificate(ctx, ip, &db.Certificate{
			HostID: id, Port: port, SubjectCN: &name,
			Read: db.EvidenceRead{Snapshot: before.ownershipSnapshot, ObservedAt: read},
		})
		require.NoError(t, err)
		require.True(t, held)
	}
	jobID := uuid.New()
	createScanJobForTest(t, ctx, database, jobID, ip+"/32")
	report := []Host{{Address: ip, Status: "up", observedAt: scanned, startedAt: scanned.Add(-time.Minute),
		ownershipSnapshot: before.ownershipSnapshot,
		Ports: []Port{
			{Number: 443, Protocol: "tcp", State: portStateClosed},
			{Number: 8443, Protocol: "tcp", State: portStateClosed},
		}}}
	markAnswerTimes(report, scanned.Add(-time.Hour), time.Now())
	_, _, err := storeHostResults(ctx, database, jobID, report)
	require.NoError(t, err)

	evidence, err := hosts.HostEvidence(ctx, []uuid.UUID{id}, time.Now())
	require.NoError(t, err)
	require.Len(t, evidence[id].Certificates, 1)
	assert.Equal(t, 443, evidence[id].Certificates[0].Port)
}
