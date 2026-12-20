package services

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/errors"
)

// mockDeviceRepo is a test double for deviceRepository.
type mockDeviceRepo struct {
	correctFn func(context.Context, uuid.UUID, uuid.UUID,
		db.DeviceAddressCorrection, db.DecisionActor) (uuid.UUID, error)
	identifyFn       func(context.Context, uuid.UUID, db.HostIdentification, db.DecisionActor) (uuid.UUID, error)
	previewMergeFn   func(context.Context, uuid.UUID, uuid.UUID) (*db.DeviceMergePreview, error)
	mergeFn          func(context.Context, uuid.UUID, uuid.UUID, db.DeviceMergeRequest, db.DecisionActor) error
	reviewsFn        func(context.Context, int, int) ([]db.AddressReview, int64, error)
	device           *db.Device
	createErr        error
	getErr           error
	deleteErr        error
	acceptFn         func(context.Context, uuid.UUID, db.DecisionActor) error
	dismissFn        func(context.Context, uuid.UUID, db.DecisionActor) error
	assignmentsFn    func(context.Context, uuid.UUID, int, int) ([]db.DeviceAddressAssignment, int64, error)
	observationsFn   func(context.Context, uuid.UUID, int, int) ([]db.DeviceObservation, int64, error)
	serviceHistoryFn func(context.Context, uuid.UUID, int, int) ([]db.DeviceServiceRecord, int64, error)
	decisionsFn      func(context.Context, uuid.UUID, int, int) ([]db.DeviceDecision, int64, error)
}

func (m *mockDeviceRepo) ListDevices(_ context.Context) ([]db.DeviceSummary, error) {
	return make([]db.DeviceSummary, 0), nil
}
func (m *mockDeviceRepo) CreateDevice(_ context.Context, _ db.CreateDeviceInput) (*db.Device, error) {
	return m.device, m.createErr
}
func (m *mockDeviceRepo) GetDevice(_ context.Context, _ uuid.UUID) (*db.Device, error) {
	return m.device, m.getErr
}
func (m *mockDeviceRepo) GetDeviceDetail(_ context.Context, _ uuid.UUID) (*db.DeviceDetail, error) {
	if m.device == nil {
		return nil, m.getErr
	}
	return &db.DeviceDetail{
		Device:     *m.device,
		KnownMACs:  make([]db.DeviceKnownMAC, 0),
		KnownNames: make([]db.DeviceKnownName, 0),
		Hosts:      make([]db.AttachedHostSummary, 0),
	}, nil
}
func (m *mockDeviceRepo) UpdateDevice(_ context.Context, _ uuid.UUID, _ db.UpdateDeviceInput) (*db.Device, error) {
	return m.device, nil
}
func (m *mockDeviceRepo) DeleteDevice(_ context.Context, _ uuid.UUID) error  { return m.deleteErr }
func (m *mockDeviceRepo) AttachHost(_ context.Context, _, _ uuid.UUID) error { return nil }
func (m *mockDeviceRepo) DetachHost(_ context.Context, _, _ uuid.UUID) error { return nil }
func (m *mockDeviceRepo) AcceptSuggestion(ctx context.Context, id uuid.UUID, actor db.DecisionActor) error {
	return m.acceptFn(ctx, id, actor)
}
func (m *mockDeviceRepo) DismissSuggestion(ctx context.Context, id uuid.UUID, actor db.DecisionActor) error {
	return m.dismissFn(ctx, id, actor)
}
func (m *mockDeviceRepo) GetDeviceDecisions(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceDecision, int64, error) {
	return m.decisionsFn(ctx, id, offset, limit)
}

// ── CreateDevice ──────────────────────────────────────────────────────────

func TestDeviceService_CreateDevice_RequiresName(t *testing.T) {
	svc := NewDeviceService(&mockDeviceRepo{}, slog.Default())
	_, err := svc.CreateDevice(context.Background(), db.CreateDeviceInput{Name: ""})
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeValidation))
}

func TestDeviceService_CreateDevice_Success(t *testing.T) {
	id := uuid.New()
	repo := &mockDeviceRepo{device: &db.Device{ID: id, Name: "Router"}}
	svc := NewDeviceService(repo, slog.Default())

	d, err := svc.CreateDevice(context.Background(), db.CreateDeviceInput{Name: "Router"})
	require.NoError(t, err)
	assert.Equal(t, id, d.ID)
}

// ── GetDevice ─────────────────────────────────────────────────────────────

func TestDeviceService_GetDevice_NotFound(t *testing.T) {
	repo := &mockDeviceRepo{getErr: errors.NewScanError(errors.CodeNotFound, "device not found")}
	svc := NewDeviceService(repo, slog.Default())

	_, err := svc.GetDevice(context.Background(), uuid.New())
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
}

// ── DeleteDevice ─────────────────────────────────────────────────────────

func TestDeviceService_DeleteDevice_NotFound(t *testing.T) {
	repo := &mockDeviceRepo{deleteErr: errors.NewScanError(errors.CodeNotFound, "device not found")}
	svc := NewDeviceService(repo, slog.Default())

	err := svc.DeleteDevice(context.Background(), uuid.New())
	require.Error(t, err)
	assert.True(t, errors.IsCode(err, errors.CodeNotFound))
}

// ── ListDevices ───────────────────────────────────────────────────────────

func TestDeviceService_ListDevices_ReturnsList(t *testing.T) {
	svc := NewDeviceService(&mockDeviceRepo{}, slog.Default())
	result, err := svc.ListDevices(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, result) // never nil — must serialize as []
}

func TestDeviceService_Decisions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := uuid.New()
	actor := db.DecisionActor{Kind: "api_key", Name: "Pat", APIKeyID: uuid.NewString()}
	check := func(gotCtx context.Context, gotID uuid.UUID, gotActor db.DecisionActor) {
		t.Helper()
		assert.Equal(t, ctx, gotCtx)
		assert.Equal(t, id, gotID)
		assert.Equal(t, actor, gotActor)
	}
	var decisionErr error
	var actions []string
	repo := &mockDeviceRepo{
		acceptFn: func(ctx context.Context, id uuid.UUID, actor db.DecisionActor) error {
			check(ctx, id, actor)
			actions = append(actions, "accept")
			return decisionErr
		},
		dismissFn: func(ctx context.Context, id uuid.UUID, actor db.DecisionActor) error {
			check(ctx, id, actor)
			actions = append(actions, "dismiss")
			return decisionErr
		},
	}
	svc := NewDeviceService(repo, slog.Default())
	require.NoError(t, svc.AcceptSuggestion(ctx, id, actor))
	require.NoError(t, svc.DismissSuggestion(ctx, id, actor))
	decisionErr = errors.ErrConflictWithReason("suggestion", "different decision")
	assert.ErrorIs(t, svc.AcceptSuggestion(ctx, id, actor), decisionErr)
	assert.ErrorIs(t, svc.DismissSuggestion(ctx, id, actor), decisionErr)
	assert.Equal(t, []string{"accept", "dismiss", "accept", "dismiss"}, actions)
}

func TestDeviceService_GetDeviceDecisions(t *testing.T) {
	ctx := context.Background()
	host := uuid.New()
	expected := []db.DeviceDecision{{SuggestionID: uuid.New(), Action: "merge"}}
	var repoErr error
	repo := &mockDeviceRepo{decisionsFn: func(
		gotCtx context.Context, id uuid.UUID, offset, limit int,
	) ([]db.DeviceDecision, int64, error) {
		assert.Equal(t, ctx, gotCtx)
		assert.Equal(t, host, id)
		assert.Equal(t, 5, offset)
		assert.Equal(t, 5, limit)
		if repoErr != nil {
			return nil, 0, repoErr
		}
		return expected, 6, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	decisions, total, err := svc.GetDeviceDecisions(ctx, host, 5, 5)
	require.NoError(t, err)
	assert.Equal(t, expected, decisions)
	assert.Equal(t, int64(6), total)
	repoErr = errors.ErrNotFoundWithID("host", host.String())
	_, _, err = svc.GetDeviceDecisions(ctx, host, 5, 5)
	assert.ErrorIs(t, err, repoErr)
}

func (m *mockDeviceRepo) GetDeviceAssignments(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceAddressAssignment, int64, error) {
	return m.assignmentsFn(ctx, id, offset, limit)
}

func TestDeviceServiceAssignments(t *testing.T) {
	want := uuid.New()
	link := db.DeviceAddressAssignment{ID: uuid.New()}
	repo := &mockDeviceRepo{assignmentsFn: func(ctx context.Context, id uuid.UUID, offset, limit int) (
		[]db.DeviceAddressAssignment, int64, error,
	) {
		assert.Equal(t, t.Context(), ctx)
		assert.Equal(t, want, id)
		assert.Equal(t, 5, offset)
		assert.Equal(t, 5, limit)
		return []db.DeviceAddressAssignment{link}, 6, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	rows, total, err := svc.GetDeviceAssignments(t.Context(), want, 5, 5)
	require.NoError(t, err)
	assert.EqualValues(t, 6, total)
	assert.Equal(t, []db.DeviceAddressAssignment{link}, rows)
	repo.assignmentsFn = func(context.Context, uuid.UUID, int, int) ([]db.DeviceAddressAssignment, int64, error) {
		return nil, 0, errors.ErrNotFoundWithID("device", want.String())
	}
	_, _, err = svc.GetDeviceAssignments(t.Context(), want, 0, 5)
	assert.True(t, errors.IsNotFound(err))
}

func (m *mockDeviceRepo) GetDeviceObservations(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceObservation, int64, error) {
	return m.observationsFn(ctx, id, offset, limit)
}

func TestDeviceServiceObservations(t *testing.T) {
	want := uuid.New()
	row := db.DeviceObservation{HostID: uuid.New()}
	repo := &mockDeviceRepo{observationsFn: func(ctx context.Context, id uuid.UUID, offset, limit int) (
		[]db.DeviceObservation, int64, error,
	) {
		assert.Equal(t, t.Context(), ctx)
		assert.Equal(t, want, id)
		assert.Equal(t, 5, offset)
		assert.Equal(t, 5, limit)
		return []db.DeviceObservation{row}, 6, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	rows, total, err := svc.GetDeviceObservations(t.Context(), want, 5, 5)
	require.NoError(t, err)
	assert.EqualValues(t, 6, total)
	assert.Equal(t, []db.DeviceObservation{row}, rows)
	repo.observationsFn = func(context.Context, uuid.UUID, int, int) ([]db.DeviceObservation, int64, error) {
		return nil, 0, errors.ErrNotFoundWithID("device", want.String())
	}
	_, _, err = svc.GetDeviceObservations(t.Context(), want, 0, 5)
	assert.True(t, errors.IsNotFound(err))
}

func (m *mockDeviceRepo) ListAddressReviews(ctx context.Context, offset, limit int) ([]db.AddressReview, int64, error) {
	return m.reviewsFn(ctx, offset, limit)
}

func TestDeviceServiceListAddressReviews(t *testing.T) {
	want := []db.AddressReview{{IPAddress: "192.0.2.10"}}
	repo := &mockDeviceRepo{reviewsFn: func(ctx context.Context, offset, limit int) ([]db.AddressReview, int64, error) {
		assert.Equal(t, t.Context(), ctx)
		assert.Equal(t, 5, offset)
		assert.Equal(t, 5, limit)
		return want, 6, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	rows, total, err := svc.ListAddressReviews(t.Context(), 5, 5)
	require.NoError(t, err)
	assert.Equal(t, want, rows)
	assert.EqualValues(t, 6, total)
	repo.reviewsFn = func(context.Context, int, int) ([]db.AddressReview, int64, error) {
		return nil, 0, assert.AnError
	}
	_, _, err = svc.ListAddressReviews(t.Context(), 0, 5)
	require.ErrorIs(t, err, assert.AnError)
}

func (m *mockDeviceRepo) GetDeviceServiceHistory(
	ctx context.Context, id uuid.UUID, offset, limit int,
) ([]db.DeviceServiceRecord, int64, error) {
	return m.serviceHistoryFn(ctx, id, offset, limit)
}

func TestDeviceServiceHistoryPage(t *testing.T) {
	want := uuid.New()
	row := db.DeviceServiceRecord{HostID: uuid.New()}
	repo := &mockDeviceRepo{serviceHistoryFn: func(ctx context.Context, id uuid.UUID, offset, limit int) (
		[]db.DeviceServiceRecord, int64, error,
	) {
		assert.Equal(t, t.Context(), ctx)
		assert.Equal(t, want, id)
		assert.Equal(t, 5, offset)
		assert.Equal(t, 5, limit)
		return []db.DeviceServiceRecord{row}, 6, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	rows, total, err := svc.GetDeviceServiceHistory(t.Context(), want, 5, 5)
	require.NoError(t, err)
	assert.EqualValues(t, 6, total)
	assert.Equal(t, []db.DeviceServiceRecord{row}, rows)
	repo.serviceHistoryFn = func(context.Context, uuid.UUID, int, int) ([]db.DeviceServiceRecord, int64, error) {
		return nil, 0, errors.ErrNotFoundWithID("device", want.String())
	}
	_, _, err = svc.GetDeviceServiceHistory(t.Context(), want, 0, 5)
	assert.True(t, errors.IsNotFound(err))
}

func (m *mockDeviceRepo) CorrectDeviceAddress(ctx context.Context, source, host uuid.UUID,
	change db.DeviceAddressCorrection, actor db.DecisionActor) (uuid.UUID, error) {
	return m.correctFn(ctx, source, host, change, actor)
}

func TestDeviceServiceCorrectAddress(t *testing.T) {
	source, host, target := uuid.New(), uuid.New(), uuid.New()
	input := db.DeviceAddressCorrection{AssignmentID: uuid.New(), IdentityRevision: new(int64),
		TargetDeviceID: &target, Reason: "Reassign"}
	actor := db.DecisionActor{Kind: "config_key"}
	repo := &mockDeviceRepo{correctFn: func(ctx context.Context, s, h uuid.UUID, c db.DeviceAddressCorrection,
		a db.DecisionActor) (uuid.UUID, error) {
		assert.Equal(t, t.Context(), ctx)
		assert.Equal(t, source, s)
		assert.Equal(t, host, h)
		assert.Equal(t, input, c)
		assert.Equal(t, actor, a)
		return target, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	got, err := svc.CorrectDeviceAddress(t.Context(), source, host, input, actor)
	require.NoError(t, err)
	assert.Equal(t, target, got)
	repo.correctFn = func(context.Context, uuid.UUID, uuid.UUID,
		db.DeviceAddressCorrection, db.DecisionActor) (uuid.UUID, error) {
		return uuid.Nil, errors.ErrConflictWithReason("assignment", "changed")
	}
	_, err = svc.CorrectDeviceAddress(t.Context(), source, host, input, actor)
	assert.True(t, errors.IsConflict(err))
}

func (m *mockDeviceRepo) IdentifyHost(ctx context.Context, host uuid.UUID,
	change db.HostIdentification, actor db.DecisionActor) (uuid.UUID, error) {
	return m.identifyFn(ctx, host, change, actor)
}

func TestDeviceServiceIdentifyHost(t *testing.T) {
	host, target := uuid.New(), uuid.New()
	input := db.HostIdentification{IdentityRevision: new(int64), TargetDeviceID: &target, Reason: "Verified"}
	actor := db.DecisionActor{Kind: "config_key"}
	repo := &mockDeviceRepo{identifyFn: func(ctx context.Context, h uuid.UUID, c db.HostIdentification,
		a db.DecisionActor) (uuid.UUID, error) {
		assert.Equal(t, t.Context(), ctx)
		assert.Equal(t, host, h)
		assert.Equal(t, input, c)
		assert.Equal(t, actor, a)
		return target, nil
	}}
	svc := NewDeviceService(repo, slog.Default())
	got, err := svc.IdentifyHost(t.Context(), host, input, actor)
	require.NoError(t, err)
	assert.Equal(t, target, got)
	repo.identifyFn = func(context.Context, uuid.UUID, db.HostIdentification, db.DecisionActor) (uuid.UUID, error) {
		return uuid.Nil, errors.ErrConflictWithReason("host", "changed")
	}
	_, err = svc.IdentifyHost(t.Context(), host, input, actor)
	assert.True(t, errors.IsConflict(err))
}

func (m *mockDeviceRepo) PreviewDeviceMerge(
	ctx context.Context, source, target uuid.UUID,
) (*db.DeviceMergePreview, error) {
	return m.previewMergeFn(ctx, source, target)
}

func (m *mockDeviceRepo) MergeDevices(ctx context.Context, source, target uuid.UUID,
	change db.DeviceMergeRequest, actor db.DecisionActor) error {
	return m.mergeFn(ctx, source, target, change, actor)
}

func TestDeviceServiceMerge(t *testing.T) {
	source, target := uuid.New(), uuid.New()
	preview := &db.DeviceMergePreview{EvidenceVersion: strings.Repeat("a", 64)}
	change := db.DeviceMergeRequest{EvidenceVersion: preview.EvidenceVersion, Reason: "Same laptop"}
	actor := db.DecisionActor{Kind: "config_key"}
	repo := &mockDeviceRepo{
		previewMergeFn: func(ctx context.Context, s, d uuid.UUID) (*db.DeviceMergePreview, error) {
			assert.Equal(t, t.Context(), ctx)
			assert.Equal(t, []uuid.UUID{source, target}, []uuid.UUID{s, d})
			return preview, nil
		},
		mergeFn: func(ctx context.Context, s, d uuid.UUID, c db.DeviceMergeRequest, a db.DecisionActor) error {
			assert.Equal(t, t.Context(), ctx)
			assert.Equal(t, []uuid.UUID{source, target}, []uuid.UUID{s, d})
			assert.Equal(t, change, c)
			assert.Equal(t, actor, a)
			return nil
		},
	}
	svc := NewDeviceService(repo, slog.Default())
	got, err := svc.PreviewDeviceMerge(t.Context(), source, target)
	require.NoError(t, err)
	assert.Same(t, preview, got)
	require.NoError(t, svc.MergeDevices(t.Context(), source, target, change, actor))

	repo.previewMergeFn = func(context.Context, uuid.UUID, uuid.UUID) (*db.DeviceMergePreview, error) {
		return nil, errors.ErrNotFoundWithID("device", target.String())
	}
	_, err = svc.PreviewDeviceMerge(t.Context(), source, target)
	assert.True(t, errors.IsNotFound(err))
	repo.mergeFn = func(context.Context, uuid.UUID, uuid.UUID, db.DeviceMergeRequest, db.DecisionActor) error {
		return errors.ErrConflictWithReason("device merge", "devices changed, review again")
	}
	assert.True(t, errors.IsConflict(svc.MergeDevices(t.Context(), source, target, change, actor)))
}
