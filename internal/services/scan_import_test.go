package services

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/scanning"
)

func validImportInput() ImportScanInput {
	return ImportScanInput{
		Name:     "Remote scan from laptop",
		Targets:  []string{"10.0.5.0/24"},
		Ports:    "22,80",
		ScanType: "syn",
		Report:   []byte("<nmaprun/>"),
		Snapshot: "731:740:735",
	}
}

// importRecorder stands in for the database import: it records what
// ImportScan asks for and whether the results were stored.
type importRecorder struct {
	id       uuid.UUID
	err      error
	storeErr error

	cfg      *scanning.ScanConfig
	report   []byte
	snapshot string
	stored   chan struct{}
}

func newImportRecorder() *importRecorder {
	return &importRecorder{id: uuid.New(), stored: make(chan struct{})}
}

func (r *importRecorder) importer() scanImporter {
	return func(_ context.Context, cfg *scanning.ScanConfig, report []byte, snapshot string) (
		uuid.UUID, func(context.Context) error, error,
	) {
		r.cfg, r.report, r.snapshot = cfg, report, snapshot
		if r.err != nil {
			return uuid.Nil, nil, r.err
		}
		return r.id, func(context.Context) error {
			close(r.stored)
			return r.storeErr
		}, nil
	}
}

func TestScanService_ImportScan_CreatesARemoteScanAndStoresItsResults(t *testing.T) {
	rec := newImportRecorder()
	running := &db.Scan{ID: rec.id, Status: "running"}
	svc := newTestScanService(&mockScanRepo{
		getScan: func(_ context.Context, id uuid.UUID) (*db.Scan, error) {
			assert.Equal(t, rec.id, id)
			return running, nil
		},
	})
	svc.importScan = rec.importer()
	input := validImportInput()
	input.OSDetection = true

	got, err := svc.ImportScan(context.Background(), input)

	require.NoError(t, err)
	assert.Same(t, running, got)
	assert.Equal(t, &scanning.ScanConfig{
		Targets: []string{"10.0.5.0/24"}, Ports: "22,80", ScanType: "syn", OSDetection: true,
		Source: db.ScanSourceRemote, Name: "Remote scan from laptop",
	}, rec.cfg)
	assert.Equal(t, input.Report, rec.report)
	assert.Equal(t, "731:740:735", rec.snapshot, "the scanner's snapshot goes to the import as sent")

	svc.importsInFlight.Wait()
	select {
	case <-rec.stored:
	default:
		t.Fatal("the results were not stored")
	}
}

func TestScanService_ImportScan_NamesAnUnnamedScanAfterItsTargets(t *testing.T) {
	rec := newImportRecorder()
	svc := newTestScanService(&mockScanRepo{})
	svc.importScan = rec.importer()
	input := validImportInput()
	input.Name = ""
	input.Targets = []string{"10.0.5.1", "10.0.5.2"}

	_, err := svc.ImportScan(context.Background(), input)
	svc.importsInFlight.Wait()

	require.NoError(t, err)
	assert.Equal(t, "Remote scan of 10.0.5.1, 10.0.5.2", rec.cfg.Name)
}

func TestScanService_ImportScan_AcceptsNmapsDefaultPorts(t *testing.T) {
	rec := newImportRecorder()
	svc := newTestScanService(&mockScanRepo{})
	svc.importScan = rec.importer()
	input := validImportInput()
	input.Ports = ""

	_, err := svc.ImportScan(context.Background(), input)
	svc.importsInFlight.Wait()

	require.NoError(t, err)
	assert.Empty(t, rec.cfg.Ports)
}

func TestScanService_ImportScan_RejectsInvalidInput(t *testing.T) {
	for name, change := range map[string]func(*ImportScanInput){
		"oversized IPv6":    func(in *ImportScanInput) { in.Targets = []string{"192.0.2.1", "2001:db8::/64"} },
		"no targets":        func(in *ImportScanInput) { in.Targets = nil },
		"target is a flag":  func(in *ImportScanInput) { in.Targets = []string{"--script=evil"} },
		"network too large": func(in *ImportScanInput) { in.Targets = []string{"10.0.0.0/8"} },
		"unknown scan type": func(in *ImportScanInput) { in.ScanType = "xmas" },
		"bad ports":         func(in *ImportScanInput) { in.Ports = "22;80" },
		"empty report":      func(in *ImportScanInput) { in.Report = nil },
		"no snapshot":       func(in *ImportScanInput) { in.Snapshot = "" },
		"name too long":     func(in *ImportScanInput) { in.Name = strings.Repeat("n", MaxScanNameLength+1) },
	} {
		t.Run(name, func(t *testing.T) {
			rec := newImportRecorder()
			svc := newTestScanService(&mockScanRepo{})
			svc.importScan = rec.importer()
			input := validImportInput()
			change(&input)

			_, err := svc.ImportScan(context.Background(), input)

			require.Error(t, err)
			assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
			assert.Nil(t, rec.cfg, "nothing is imported")
		})
	}
}

func TestScanService_ImportScan_KeepsTheValidationErrorOfABadReport(t *testing.T) {
	rec := newImportRecorder()
	rec.err = errors.NewScanError(errors.CodeValidation, "the report is not nmap XML")
	svc := newTestScanService(&mockScanRepo{})
	svc.importScan = rec.importer()

	_, err := svc.ImportScan(context.Background(), validImportInput())

	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation), "got %v", err)
	assert.Contains(t, err.Error(), "not nmap XML")
}

func TestScanService_ImportScan_ReportsAStorageFailure(t *testing.T) {
	rec := newImportRecorder()
	rec.err = stderrors.New("connection refused")
	svc := newTestScanService(&mockScanRepo{})
	svc.importScan = rec.importer()

	_, err := svc.ImportScan(context.Background(), validImportInput())

	require.Error(t, err)
	assert.False(t, errors.IsCode(err, errors.CodeValidation))
	assert.Contains(t, err.Error(), "failed to import scan")
}

// A scan whose results fail to store is marked failed by the store itself;
// the service must survive it.
func TestScanService_ImportScan_SurvivesAFailedStore(t *testing.T) {
	rec := newImportRecorder()
	rec.storeErr = stderrors.New("disk full")
	svc := newTestScanService(&mockScanRepo{})
	svc.importScan = rec.importer()

	_, err := svc.ImportScan(context.Background(), validImportInput())
	svc.importsInFlight.Wait()

	require.NoError(t, err)
}

// A panic while storing must not leave the scan running for good.
func TestScanService_ImportScan_MarksTheScanFailedWhenStoringPanics(t *testing.T) {
	id := uuid.New()
	failed := make(chan string, 1)
	svc := newTestScanService(&mockScanRepo{
		stopScan: func(_ context.Context, gotID uuid.UUID, msg ...string) error {
			assert.Equal(t, id, gotID)
			failed <- strings.Join(msg, "")
			return nil
		},
	})
	svc.importScan = func(context.Context, *scanning.ScanConfig, []byte, string) (
		uuid.UUID, func(context.Context) error, error,
	) {
		return id, func(context.Context) error { panic("nil map") }, nil
	}

	_, err := svc.ImportScan(context.Background(), validImportInput())
	require.NoError(t, err)
	require.NoError(t, svc.WaitForImports(context.Background()))

	select {
	case reason := <-failed:
		assert.Equal(t, importPanicMessage, reason)
	default:
		t.Fatal("the scan was not marked failed")
	}
}

func TestScanService_ImportScan_UnavailableWithoutADatabase(t *testing.T) {
	svc := newTestScanService(&mockScanRepo{})

	_, err := svc.ImportScan(context.Background(), validImportInput())

	require.ErrorIs(t, err, ErrScanImportUnavailable)
}

// The scan exists once its job is created. Failing the request because it
// could not be read back would have the scanner send the report again.
func TestScanService_ImportScan_ReturnsTheScanWhenItCannotBeReadBack(t *testing.T) {
	rec := newImportRecorder()
	svc := newTestScanService(&mockScanRepo{
		getScan: func(context.Context, uuid.UUID) (*db.Scan, error) {
			return nil, stderrors.New("connection reset")
		},
	})
	svc.importScan = rec.importer()

	got, err := svc.ImportScan(context.Background(), validImportInput())

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, rec.id, got.ID)
	assert.Equal(t, "Remote scan from laptop", got.Name)
	assert.Equal(t, []string{"10.0.5.0/24"}, got.Targets)
	assert.Equal(t, "running", got.Status)
	require.NotNil(t, got.Source)
	assert.Equal(t, db.ScanSourceRemote, *got.Source)

	require.NoError(t, svc.WaitForImports(context.Background()))
	select {
	case <-rec.stored:
	default:
		t.Fatal("the results were not stored")
	}
}

func TestScanService_WaitForImports_ReturnsAtOnceWithNothingToStore(t *testing.T) {
	svc := newTestScanService(&mockScanRepo{})

	assert.NoError(t, svc.WaitForImports(context.Background()))
}

// A server that stops before the results are stored stops the storing, so
// the scan ends failed instead of staying running.
func TestScanService_WaitForImports_StopsAStoreThatOutlastsTheWait(t *testing.T) {
	stopped := make(chan error, 1)
	svc := newTestScanService(&mockScanRepo{})
	svc.importScan = func(context.Context, *scanning.ScanConfig, []byte, string) (
		uuid.UUID, func(context.Context) error, error,
	) {
		return uuid.New(), func(ctx context.Context) error {
			<-ctx.Done()
			stopped <- ctx.Err()
			return ctx.Err()
		}, nil
	}
	_, err := svc.ImportScan(context.Background(), validImportInput())
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err = svc.WaitForImports(ctx)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	select {
	case storeErr := <-stopped:
		assert.ErrorIs(t, storeErr, context.Canceled)
	default:
		t.Fatal("WaitForImports returned while the store was still running")
	}
}

func TestTruncateScanName(t *testing.T) {
	assert.Equal(t, "short", truncateScanName("short"))

	long := strings.Repeat("a", MaxScanNameLength-1) + "é" + "tail"
	got := truncateScanName(long)
	assert.Equal(t, strings.Repeat("a", MaxScanNameLength-1), got, "a character is never cut in half")
}

func TestScanService_ImportSnapshot_ReturnsTheDatabasesSnapshot(t *testing.T) {
	svc := newTestScanService(&mockScanRepo{})
	svc.importSnapshot = func(context.Context) (string, error) { return "731:740:735", nil }

	got, err := svc.ImportSnapshot(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "731:740:735", got)
}

func TestScanService_ImportSnapshot_ReportsAFailure(t *testing.T) {
	svc := newTestScanService(&mockScanRepo{})
	svc.importSnapshot = func(context.Context) (string, error) { return "", stderrors.New("connection reset") }

	_, err := svc.ImportSnapshot(context.Background())

	require.ErrorContains(t, err, "connection reset")
	assert.NotErrorIs(t, err, ErrScanImportUnavailable)
}

func TestScanService_ImportSnapshot_UnavailableWithoutADatabase(t *testing.T) {
	svc := newTestScanService(&mockScanRepo{})

	_, err := svc.ImportSnapshot(context.Background())

	assert.ErrorIs(t, err, ErrScanImportUnavailable)
}
