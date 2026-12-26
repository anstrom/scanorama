package discovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

// argRecordingNmap installs a fake nmap that writes its arguments, one per
// line, to the returned file and reports no hosts up.
func argRecordingNmap(t *testing.T) (argsFile string) {
	t.Helper()
	return argRecordingNmapUp(t)
}

// argRecordingNmapUp is argRecordingNmap reporting the given hosts up.
func argRecordingNmapUp(t *testing.T, upIPs ...string) (argsFile string) {
	t.Helper()
	argsFile = filepath.Join(t.TempDir(), "args")
	hosts := ""
	for _, ip := range upIPs {
		hosts += `<host><status state="up"/><address addr="` + ip + `" addrtype="ipv4"/></host>`
	}
	writeFakeNmap(t,
		`printf '%s\n' "$@" > '`+argsFile+`'`+"\n"+
			`printf '%s' '<?xml version="1.0"?><nmaprun>`+hosts+`</nmaprun>'`)
	return argsFile
}

func staticExclusions(cidrs ...string) func(context.Context, []string) (db.ExclusionList, error) {
	return func(context.Context, []string) (db.ExclusionList, error) {
		return db.ParseExclusionList(cidrs), nil
	}
}

func TestScanNetwork_SkipsExcludedTargets(t *testing.T) {
	argsFile := argRecordingNmapUp(t, "10.0.1.1")
	database, mock := newMockDB(t)
	var lookedUp []string
	engine := &Engine{
		db:         database,
		rawSockets: rawSockets(true),
		exclusions: func(_ context.Context, targets []string) (db.ExclusionList, error) {
			lookedUp = targets
			// A CIDR exclusion inside the network and a single address.
			return db.ParseExclusionList([]string{"10.0.1.4/30", "10.0.1.10/32"}), nil
		},
	}
	runID := uuid.New()
	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/28",
			pq.Array([]string{"10.0.1.1"}), runID, pq.Array([]string{"10.0.1.4/30", "10.0.1.10/32"}), 1).
		WillReturnResult(sqlmock.NewResult(0, 0))

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/28", Method: methodPing}, runID)
	require.NoError(t, err)
	assert.Equal(t, 1, found.HostsFound)
	assert.Equal(t, []string{"10.0.1.0/28"}, lookedUp)
	require.NoError(t, mock.ExpectationsWereMet(), "excluded hosts are kept from going gone")

	raw, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for _, ip := range []string{"10.0.1.4", "10.0.1.5", "10.0.1.6", "10.0.1.7", "10.0.1.10"} {
		assert.NotContains(t, args, ip, "excluded address must not reach nmap")
	}
	for _, ip := range []string{"10.0.1.1", "10.0.1.3", "10.0.1.8", "10.0.1.9", "10.0.1.11", "10.0.1.14"} {
		assert.Contains(t, args, ip)
	}
}

func TestScanNetwork_AllTargetsExcluded_DoesNotRunNmap(t *testing.T) {
	argsFile := argRecordingNmap(t)
	engine := &Engine{exclusions: staticExclusions("10.0.1.0/24")}

	found, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/28", Method: methodPing}, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, 0, found.HostsFound)
	assert.NoFileExists(t, argsFile, "nmap must not run when every target is excluded")
}

func TestScanNetwork_ExclusionLookupFails_DoesNotRunNmap(t *testing.T) {
	argsFile := argRecordingNmap(t)
	lookupErr := errors.New("connection reset")
	engine := &Engine{
		exclusions: func(context.Context, []string) (db.ExclusionList, error) { return nil, lookupErr },
	}

	_, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/28", Method: methodPing}, uuid.New())
	require.ErrorIs(t, err, lookupErr)
	assert.NoFileExists(t, argsFile, "discovery must fail closed without its exclusions")
}

func TestRunDiscovery_KeepsExcludedHostsFromGoingGone(t *testing.T) {
	argRecordingNmapUp(t, "10.0.1.1")
	database, mock := newMockDB(t)
	engine := &Engine{
		db:         database,
		rawSockets: rawSockets(true),
		exclusions: staticExclusions("10.0.1.4/30", "10.0.1.10/32"),
	}
	job := &db.DiscoveryJob{
		ID:      uuid.New(),
		Network: db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/28")},
		Method:  methodPing,
		Status:  db.DiscoveryJobStatusRunning,
	}

	// Every up host in the network but the one that answered is a candidate
	// for "gone", except the excluded ones, which were never probed.
	expectKnownHostSeen(mock, "10.0.1.1")
	mock.ExpectExec(`WITH updated AS`).
		WithArgs(db.HostStatusUp, db.HostStatusGone, "10.0.1.0/28",
			pq.Array([]string{"10.0.1.1"}), job.ID, pq.Array([]string{"10.0.1.4/30", "10.0.1.10/32"}), 1).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO discovery_jobs`).WillReturnResult(sqlmock.NewResult(1, 1))

	engine.runDiscovery(context.Background(), job, &Config{Method: methodPing})

	assert.Equal(t, db.DiscoveryJobStatusCompleted, job.Status)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDropExcludedTargets(t *testing.T) {
	excluded := db.ParseExclusionList([]string{"10.0.1.4/30"})
	targets := []string{"10.0.1.3", "10.0.1.4", "10.0.1.7", "10.0.1.8"}

	assert.Equal(t, []string{"10.0.1.3", "10.0.1.8"}, dropExcludedTargets(targets, excluded))
	assert.Equal(t, targets, dropExcludedTargets(targets, nil))
}
