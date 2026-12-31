package discovery

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Ullaakut/nmap/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/nmapexec"

	"github.com/anstrom/scanorama/internal/db"
)

func rawSockets(available bool) func() RawSocketAccess {
	return func() RawSocketAccess { return RawSocketAccess{Available: available, Reason: "test"} }
}

// #1376: the nmap arguments for each discovery method, with and without raw
// sockets.
func TestBuildNmapLibraryOptions_ArgsPerMethod(t *testing.T) {
	tcpPing := "-PS22,80,443,8080,8022,8379"
	tests := []struct {
		method string
		probe  string
	}{
		{methodPing, "-PE"},
		{methodICMP, "-PE"},
		{methodARP, "-PR"},
		{methodTCP, tcpPing},
	}
	for _, tt := range tests {
		for _, privileged := range []bool{true, false} {
			name := tt.method + "/unprivileged"
			want, notWant := "--unprivileged", "--privileged"
			if privileged {
				name = tt.method + "/privileged"
				want, notWant = notWant, want
			}
			t.Run(name, func(t *testing.T) {
				args := nmapArgs((&Engine{}).buildNmapLibraryOptions(
					[]string{"10.0.0.1"}, &Config{Method: tt.method}, maxTimeout, privileged))

				assert.Contains(t, args, "-sn")
				assert.Contains(t, args, tt.probe)
				assert.Contains(t, args, want)
				assert.NotContains(t, args, notWant)
			})
		}
	}
}

// readArgs returns the arguments argRecordingNmap recorded.
func readArgs(t *testing.T, argsFile string) []string {
	t.Helper()
	raw, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func TestNmapDiscoveryWithTargets_PrivilegedWhenNmapHasRawSockets(t *testing.T) {
	argsFile := argRecordingNmap(t)
	engine := &Engine{rawSockets: rawSockets(true)}

	result, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.1"}, &Config{Method: methodARP}, time.Minute)

	require.NoError(t, err)
	assert.False(t, result.unprivileged)
	args := readArgs(t, argsFile)
	assert.Contains(t, args, "--privileged")
	assert.Contains(t, args, "-PR")
}

func TestNmapDiscoveryWithTargets_UnprivilegedWithoutRawSockets(t *testing.T) {
	argsFile := argRecordingNmap(t)
	engine := &Engine{rawSockets: rawSockets(false)}

	result, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.1"}, &Config{Method: methodPing}, time.Minute)

	require.NoError(t, err)
	assert.True(t, result.unprivileged, "the run reports it fell back to TCP connect probes")
	args := readArgs(t, argsFile)
	assert.Contains(t, args, "--unprivileged")
	assert.NotContains(t, args, "--privileged")
}

// A privileged run that cannot open a raw socket (capabilities detected but
// not honored) is retried unprivileged instead of failing the discovery.
func TestNmapDiscoveryWithTargets_RetriesUnprivilegedOnRawSocketError(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	xml := `<?xml version="1.0"?><nmaprun>` +
		`<host><status state="up"/><address addr="10.0.0.1" addrtype="ipv4"/></host></nmaprun>`
	writeFakeNmap(t, `echo "$*" >> '`+calls+`'
case " $* " in
*" --privileged "*)
  echo "Couldn't open a raw socket. Error: Operation not permitted (1)" >&2
  exit 1 ;;
esac
printf '%s' '`+xml+`'`)
	engine := &Engine{rawSockets: rawSockets(true)}

	result, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.1"}, &Config{Method: methodPing}, time.Minute)

	require.NoError(t, err)
	assert.True(t, result.unprivileged)
	require.Len(t, result.hosts, 1)
	raw, err := os.ReadFile(calls)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], "--privileged")
	assert.Contains(t, lines[1], "--unprivileged")
}

// The unprivileged retry gets what is left of the run's timeout, not a
// fresh one.
func TestNmapDiscoveryWithTargets_RetrySharesTimeout(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("SCANORAMA_RETRY_ARGS", calls)
	writeFakeNmap(t, `printf '%s\n' "$*" >> "$SCANORAMA_RETRY_ARGS"
case " $* " in
*" --privileged "*)
  sleep 1
  echo "Couldn't open a raw socket. Error: Operation not permitted (1)" >&2
  exit 1 ;;
esac
exec sleep 30`)
	engine := &Engine{rawSockets: rawSockets(true)}

	start := time.Now()
	_, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.1"}, &Config{Method: methodPing}, 2*time.Second)

	require.Error(t, err)
	assert.ErrorIs(t, err, nmap.ErrScanTimeout)
	assert.Less(t, time.Since(start), 3500*time.Millisecond, "both runs fit in one timeout")
	args := readArgs(t, calls)
	require.Len(t, args, 2)
	first, err := time.ParseDuration(hostTimeoutArg(strings.Fields(args[0])))
	require.NoError(t, err)
	retry, err := time.ParseDuration(hostTimeoutArg(strings.Fields(args[1])))
	require.NoError(t, err)
	assert.Equal(t, 2*time.Second, first)
	assert.Positive(t, retry)
	assert.Less(t, retry, first)
}

// Any other failure of a privileged run is the discovery's error; it is not
// retried.
func TestNmapDiscoveryWithTargets_OtherErrorsAreNotRetried(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	writeFakeNmap(t, `echo "$*" >> '`+calls+`'
echo "Failed to resolve given hostname/IP" >&2
exit 1`)
	engine := &Engine{rawSockets: rawSockets(true)}

	_, err := engine.nmapDiscoveryWithTargets(context.Background(),
		[]string{"10.0.0.1"}, &Config{Method: methodPing}, time.Minute)

	require.Error(t, err)
	raw, readErr := os.ReadFile(calls)
	require.NoError(t, readErr)
	assert.Len(t, strings.Split(strings.TrimSpace(string(raw)), "\n"), 1)
}

// A zero-target discovery fails even when nmap exits successfully.
func TestScanNetwork_NoAcceptedIPv6TargetsFails(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	writeFakeNmap(t, `echo "$*" >> '`+calls+`'
echo "WARNING: No targets were specified, so 0 hosts scanned." >&2
echo '<nmaprun><runstats><hosts up="0" down="0" total="0"/></runstats></nmaprun>'`)
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(true)}
	mock.ExpectExec(`WITH updated AS`).WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "2001:db8::/126", Method: methodPing}, uuid.New())

	require.Error(t, err)
	assert.ErrorIs(t, err, nmapexec.ErrNoTargets)
	args := readArgs(t, calls)
	require.Len(t, args, 1, "nmap runs once")
	assert.Contains(t, args[0], "-6")
	assertGonePassSkipped(t, mock)
}

// ScanNetwork and Discover's background run report an unprivileged sweep, so
// the job can record it.
func TestScanNetwork_ReportsUnprivilegedRun(t *testing.T) {
	argRecordingNmap(t)
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(false)}

	summary, err := engine.ScanNetwork(context.Background(),
		&Config{Network: "10.0.1.0/30", Method: methodARP}, uuid.New())

	require.NoError(t, err)
	assert.True(t, summary.Unprivileged)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestRunDiscovery_RecordsUnprivilegedRun(t *testing.T) {
	argRecordingNmap(t)
	database, mock := newMockDB(t)
	expectRunStart(mock)
	engine := &Engine{db: database, exclusions: staticExclusions(), rawSockets: rawSockets(false)}
	job := &db.DiscoveryJob{
		ID:      uuid.New(),
		Network: db.NetworkAddr{IPNet: mustParseCIDR("10.0.1.0/30")},
		Method:  methodPing,
		Status:  db.DiscoveryJobStatusRunning,
	}
	mock.ExpectExec(discoverJobInsert).
		WithArgs(job.ID, nil, "10.0.1.0/30", methodPing, db.DiscoveryJobStatusCompleted,
			sqlmock.AnyArg(), sqlmock.AnyArg(), 0, 0, nil, true, false).
		WillReturnResult(sqlmock.NewResult(1, 1))

	engine.runDiscovery(engine.runs.start(context.Background(), job.ID), job, &Config{Method: methodPing})

	assert.True(t, job.Unprivileged)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestIsRawSocketError(t *testing.T) {
	assert.True(t, isRawSocketError(assert.AnError,
		[]string{"Couldn't open a raw socket. Error: Operation not permitted (1)"}))
	assert.True(t, isRawSocketError(assert.AnError, []string{"dnet: Failed to open device eth0"}))
	assert.False(t, isRawSocketError(assert.AnError, []string{"Failed to resolve given hostname/IP"}))
	assert.False(t, isRawSocketError(assert.AnError,
		[]string{"Failed to open XML output file /tmp/x.xml: Permission denied"}),
		"a permission error that is not about raw sockets is not retried")
	assert.False(t, isRawSocketError(assert.AnError, nil))
}

// vfsCaps builds a security.capability attribute.
func vfsCaps(revision uint32, effective bool, permitted uint64) []byte {
	magic := revision
	if effective {
		magic |= vfsCapFlagsEffective
	}
	size := vfsCapRevision2Size
	if revision == vfsCapRevision1 {
		size = vfsCapRevision1Size
	}
	b := make([]byte, size)
	binary.LittleEndian.PutUint32(b, magic)
	binary.LittleEndian.PutUint32(b[4:], uint32(permitted))
	if size > vfsCapRevision1Size {
		binary.LittleEndian.PutUint32(b[12:], uint32(permitted>>32))
	}
	return b
}

func TestUnprivilegedWarning(t *testing.T) {
	assert.Contains(t, unprivilegedWarning, "grant nmap cap_net_raw,cap_net_admin,cap_net_bind_service+eip")
}

// Linux file capability masks before and after low-port binding was enabled.
const (
	netAdminRaw = 1<<capNetAdmin | 1<<capNetRaw
	installCaps = netAdminRaw | 1<<capNetBindService
)

func TestParseFileCaps(t *testing.T) {
	caps, err := parseFileCaps(vfsCaps(0x02000000, true, netAdminRaw))
	require.NoError(t, err)
	assert.Equal(t, fileCaps{permitted: netAdminRaw, effective: true}, caps)

	caps, err = parseFileCaps(vfsCaps(vfsCapRevision1, false, netAdminRaw))
	require.NoError(t, err)
	assert.Equal(t, fileCaps{permitted: netAdminRaw}, caps)

	_, err = parseFileCaps([]byte{1, 2})
	require.Error(t, err)
	_, err = parseFileCaps(vfsCaps(0x02000000, true, 0)[:8])
	require.Error(t, err)
}

func TestParseProcStatus(t *testing.T) {
	status := "Name:\tscanorama\nCapInh:\t0000000000000000\nCapBnd:\t000001ffffffffff\n" +
		"CapAmb:\t0000000000002000\nNoNewPrivs:\t1\n"
	caps, err := parseProcStatus(status)
	require.NoError(t, err)
	assert.Equal(t, procCaps{bounding: 0x1ffffffffff, ambient: 0x2000, noNewPrivs: true}, caps)

	_, err = parseProcStatus("Name:\tscanorama\n")
	require.Error(t, err)
	_, err = parseProcStatus("CapBnd:\tzz\n")
	require.Error(t, err)
}

func TestNmapRawSocketAccess(t *testing.T) {
	const allCaps = 0x1ffffffffff
	netRaw := fileCaps{permitted: 1 << capNetRaw, effective: true}
	adminOnly := fileCaps{permitted: 1 << capNetAdmin, effective: true}
	tests := []struct {
		name string
		proc procCaps
		file *fileCaps
		want bool
	}{
		{"setcap install", procCaps{bounding: allCaps}, &netRaw, true},
		{"ambient capability", procCaps{ambient: 1 << capNetRaw}, nil, true},
		{"no file capabilities", procCaps{bounding: allCaps}, nil, false},
		{"other capabilities only", procCaps{bounding: allCaps}, &adminOnly, false},
		{"not effective", procCaps{bounding: allCaps}, &fileCaps{permitted: 1 << capNetRaw}, false},
		{"no_new_privs", procCaps{bounding: allCaps, noNewPrivs: true}, &netRaw, false},
		{"dropped from bounding set", procCaps{bounding: allCaps &^ (1 << capNetRaw)}, &netRaw, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := nmapRawSocketAccess(tt.proc, tt.file, "/usr/bin/nmap")
			assert.Equal(t, tt.want, got.Available)
			assert.NotEmpty(t, got.Reason)
		})
	}
}

func TestNmapCannotStartOutsideBoundingSet(t *testing.T) {
	for _, tc := range []struct {
		name              string
		bounding, ambient uint64
		missing           string
	}{
		{"old unit", netAdminRaw, 0, "CAP_NET_BIND_SERVICE"},
		{"old ambient unit", netAdminRaw, netAdminRaw, "CAP_NET_BIND_SERVICE"},
		{"missing admin", installCaps &^ (1 << capNetAdmin), 0, "CAP_NET_ADMIN"},
		{"missing raw", installCaps &^ (1 << capNetRaw), 0, "CAP_NET_RAW"},
		{"missing both", 1 << capNetRaw, 0, "CAP_NET_BIND_SERVICE, CAP_NET_ADMIN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := procCaps{bounding: tc.bounding, ambient: tc.ambient}
			file := &fileCaps{permitted: installCaps, effective: true}
			got := nmapRawSocketAccess(proc, file, "/usr/bin/nmap")
			assert.False(t, got.Available)
			assert.Contains(t, got.Reason, "cannot start")
			assert.Contains(t, got.Reason, tc.missing)
		})
	}
}

// fakeLinux models the file capabilities granted by the installer.
func fakeLinux() linuxSystem {
	return linuxSystem{
		euid: func() int { return 999 },
		processStatus: func() ([]byte, error) {
			return []byte("CapBnd:\t000001ffffffffff\nCapAmb:\t0000000000000000\nNoNewPrivs:\t0\n"), nil
		},
		lookPath: func(string) (string, error) { return "/usr/bin/nmap", nil },
		fileCaps: func(string) ([]byte, error) {
			return vfsCaps(0x02000000, true, installCaps), nil
		},
	}
}

func TestLinuxRawSocketAccess(t *testing.T) {
	tests := []struct {
		name   string
		change func(*linuxSystem)
		want   bool
		reason string
	}{
		{"setcap install", func(*linuxSystem) {}, true, "has cap_net_raw"},
		{"older install without cap_net_bind_service", func(s *linuxSystem) {
			s.processStatus = func() ([]byte, error) {
				return []byte("CapBnd:\t0000000000003000\nCapAmb:\t0\n"), nil
			}
			s.fileCaps = func(string) ([]byte, error) { return vfsCaps(0x02000000, true, netAdminRaw), nil }
		}, true, "has cap_net_raw"},
		{"root", func(s *linuxSystem) {
			s.euid = func() int { return 0 }
			s.processStatus = func() ([]byte, error) { return nil, os.ErrPermission }
		}, true, "root"},
		{"ambient capability", func(s *linuxSystem) {
			s.processStatus = func() ([]byte, error) {
				return []byte("CapBnd:\t000001ffffffffff\nCapAmb:\t0000000000002000\n"), nil
			}
			s.fileCaps = func(string) ([]byte, error) { return nil, os.ErrNotExist }
		}, true, "ambient"},
		{"no_new_privs", func(s *linuxSystem) {
			s.processStatus = func() ([]byte, error) {
				return []byte("CapBnd:\t000001ffffffffff\nNoNewPrivs:\t1\n"), nil
			}
		}, false, "no_new_privs"},
		{"dropped from the bounding set", func(s *linuxSystem) {
			s.processStatus = func() ([]byte, error) { return []byte("CapBnd:\t000001ffffffdfff\n"), nil }
		}, false, "bounding set"},
		{"xattr without the effective bit", func(s *linuxSystem) {
			s.fileCaps = func(string) ([]byte, error) { return vfsCaps(0x02000000, false, 1<<capNetRaw), nil }
		}, false, "effective flag"},
		{"no xattr", func(s *linuxSystem) {
			s.fileCaps = func(string) ([]byte, error) { return nil, os.ErrNotExist }
		}, false, "no cap_net_raw"},
		{"malformed xattr", func(s *linuxSystem) {
			s.fileCaps = func(string) ([]byte, error) { return []byte{1}, nil }
		}, false, "no cap_net_raw"},
		{"unreadable process status", func(s *linuxSystem) {
			s.processStatus = func() ([]byte, error) { return nil, os.ErrPermission }
		}, false, "cannot read process capabilities"},
		{"malformed process status", func(s *linuxSystem) {
			s.processStatus = func() ([]byte, error) { return []byte("Name:\tscanorama\n"), nil }
		}, false, "cannot read process capabilities"},
		{"nmap missing", func(s *linuxSystem) {
			s.lookPath = func(string) (string, error) { return "", os.ErrNotExist }
		}, false, "nmap not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sys := fakeLinux()
			tt.change(&sys)
			got := linuxRawSocketAccess(sys)
			assert.Equal(t, tt.want, got.Available)
			assert.Contains(t, got.Reason, tt.reason)
		})
	}
}
