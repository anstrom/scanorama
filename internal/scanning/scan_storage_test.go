package scanning

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Ullaakut/nmap/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/nmapexec"
)

func TestRunScanWithContext_StoresServiceTextAfterNmapDeadline(t *testing.T) {
	database := setupTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const ip = "10.48.51.1"
	cleanupHost(t, database, ip)

	job := &db.ScanJob{ID: uuid.New(), Status: db.ScanJobStatusPending}
	deleteNowAndAfter(t, database, job.ID, `DELETE FROM scan_jobs WHERE id = $1`)
	require.NoError(t, db.NewScanJobRepository(database).Create(ctx, job))

	name := strings.Repeat("é", 100)
	version := strings.Repeat("界", 255)
	product := "device\uFFFD" + strings.Repeat("ø", 248)
	port := nmap.Port{
		ID:       22,
		Protocol: "tcp",
		State:    nmap.State{State: portStateClosed},
		Service: nmap.Service{
			Name:    "\x00" + name + "suffix",
			Version: version + strings.Repeat("ø", 45),
			Product: "device\xff\x00" + strings.Repeat("ø", 249),
		},
	}
	nmapexec.SetForTest(t, func(scanCtx context.Context, _ string, _ ...nmap.Option) (*nmap.Run, []string, error) {
		<-scanCtx.Done()
		require.ErrorIs(t, scanCtx.Err(), context.DeadlineExceeded)
		return &nmap.Run{Hosts: []nmap.Host{storageTestHost(ip, port)}}, nil, nil
	})

	_, err := RunScanWithContext(ctx, &ScanConfig{
		Targets: []string{ip}, Ports: "22", ScanType: scanTypeConnect, TimeoutSec: 1, ScanID: &job.ID,
	}, database)
	require.NoError(t, err)

	var row db.PortScan
	require.NoError(t, database.GetContext(ctx, &row, `SELECT * FROM port_scans WHERE job_id = $1`, job.ID))
	assert.Equal(t, &name, row.ServiceName)
	assert.Equal(t, &version, row.ServiceVersion)
	assert.Equal(t, &product, row.ServiceProduct)
}

func TestRunScanWithContext_PortWriteFailureKeepsOtherHosts(t *testing.T) {
	database := setupTestDB(t)
	ctx := t.Context()
	const (
		badIP   = "10.48.51.2"
		goodIP  = "10.48.51.3"
		jobName = "port-storage-failure-test"
	)
	cleanupHost(t, database, badIP)
	cleanupHost(t, database, goodIP)
	deleteNowAndAfter(t, database, jobName, `DELETE FROM scan_jobs WHERE execution_details->>'name' = $1`)

	calls := make(chan []uuid.UUID, 1)
	SetPostScanHook(func(gotDB *db.DB, ids []uuid.UUID) {
		if gotDB == database {
			calls <- ids
		}
	})
	t.Cleanup(func() { SetPostScanHook(nil) })

	goodPort := nmap.Port{
		ID:       22,
		Protocol: db.ProtocolTCP,
		State:    nmap.State{State: portStateClosed},
		Scripts:  []nmap.Script{{ID: nseScriptBanner, Output: "test scan banner"}},
	}
	// PostgreSQL rejects port zero after inserting the first port for badIP.
	badPort := nmap.Port{Protocol: goodPort.Protocol, State: goodPort.State}
	nmapexec.SetForTest(t, func(context.Context, string, ...nmap.Option) (*nmap.Run, []string, error) {
		return &nmap.Run{Hosts: []nmap.Host{
			storageTestHost(badIP, goodPort, badPort),
			storageTestHost(goodIP, goodPort),
		}}, nil, nil
	})

	_, err := RunScanWithContext(ctx, &ScanConfig{
		Name: jobName, Targets: []string{badIP, goodIP}, Ports: "22", ScanType: scanTypeConnect,
	}, database)
	require.ErrorContains(t, err, "failed to store port scan results for host "+badIP)
	assert.ErrorContains(t, err, "Data validation failed")

	var job db.ScanJob
	require.NoError(t, database.GetContext(ctx, &job, `SELECT * FROM scan_jobs WHERE execution_details->>'name' = $1`,
		jobName))
	assert.Equal(t, db.ScanJobStatusFailed, job.Status)
	require.NotNil(t, job.ErrorMessage)
	assert.Contains(t, *job.ErrorMessage, badIP)
	assert.Contains(t, *job.ErrorMessage, "Data validation failed")

	var addresses []string
	require.NoError(t, database.SelectContext(ctx, &addresses, `
		SELECT host(h.ip_address) FROM port_scans p JOIN hosts h ON h.id = p.host_id WHERE p.job_id = $1
	`, job.ID))
	assert.Equal(t, []string{goodIP}, addresses)

	var goodID uuid.UUID
	require.NoError(t, database.GetContext(ctx, &goodID, `SELECT id FROM hosts WHERE ip_address = $1::inet`, goodIP))
	select {
	case got := <-calls:
		assert.Equal(t, []uuid.UUID{goodID}, got)
	case <-time.After(10 * time.Second):
		t.Fatal("post-scan hook did not run for the host whose results were stored")
	}

	require.NoError(t, database.SelectContext(ctx, &addresses, `
		SELECT host(h.ip_address) FROM port_banners b JOIN hosts h ON h.id = b.host_id
		WHERE h.ip_address IN ($1::inet, $2::inet) AND b.raw_banner = $3
	`, badIP, goodIP, goodPort.Scripts[0].Output))
	assert.Equal(t, []string{goodIP}, addresses, "NSE data is stored only for the host whose port batch committed")
}

func storageTestHost(ip string, ports ...nmap.Port) nmap.Host {
	return nmap.Host{
		Status:    nmap.Status{State: db.HostStatusUp},
		Addresses: []nmap.Address{{Addr: ip, AddrType: "ipv4"}},
		Ports:     ports,
	}
}
