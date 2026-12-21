package services

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	apierrors "github.com/anstrom/scanorama/internal/errors"
)

type fakeSettingsReader struct {
	bools map[string]bool
	ints  map[string]int
	err   error
}

func (f *fakeSettingsReader) GetBoolSetting(_ context.Context, key string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	v, ok := f.bools[key]
	if !ok {
		return false, apierrors.ErrNotFoundWithID("setting", key)
	}
	return v, nil
}

func (f *fakeSettingsReader) GetIntSetting(_ context.Context, key string) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	v, ok := f.ints[key]
	if !ok {
		return 0, apierrors.ErrNotFoundWithID("setting", key)
	}
	return v, nil
}

func newPostDiscoveryTestSvc(
	hosts map[string]*db.Host,
	settings smartScanSettingsReader,
	jobs *fakeScanJobs,
) (*SmartScanService, *[]uuid.UUID, *mockSmartHostRepo) {
	byID := make(map[uuid.UUID]*db.Host, len(hosts))
	for _, h := range hosts {
		byID[h.ID] = h
	}
	hostRepo := &mockSmartHostRepo{
		getHostFn: func(_ context.Context, id uuid.UUID) (*db.Host, error) {
			if h, ok := byID[id]; ok {
				return h, nil
			}
			return nil, apierrors.ErrNotFoundWithID("host", id.String())
		},
	}
	var enriched []uuid.UUID
	svc := &SmartScanService{
		logger:       discardLogger(),
		hostRepo:     hostRepo,
		scanRepo:     &mockSmartScanRepo{createScanFn: jobs.createScan},
		dispatcher:   stubEnqueuer{},
		settingsRepo: settings,
		hasOpenPortsFn: func(context.Context, uuid.UUID) (bool, error) {
			return false, nil
		},
		hasServicesFn: func(context.Context, uuid.UUID) (bool, error) {
			return false, nil
		},
		stageTakenFn: jobs.taken,
		hostByIPFn: func(_ context.Context, ip db.IPAddr) (*db.Host, error) {
			if h, ok := hosts[ip.String()]; ok {
				return h, nil
			}
			return nil, apierrors.ErrNotFoundWithID("host", ip.String())
		},
		tier0EnrichFn: func(_ context.Context, _ *db.DB, hs []*db.Host) {
			for _, h := range hs {
				enriched = append(enriched, h.ID)
			}
		},
	}
	return svc, &enriched, hostRepo
}

func TestOnHostsDiscovered_Tier0OnlyWhenAutoScanDisabled(t *testing.T) {
	h := hostUp("10.10.0.1")
	jobs := &fakeScanJobs{}
	settings := &fakeSettingsReader{
		bools: map[string]bool{
			SettingAutoEnrichNewHosts: true,
			SettingAutoScanNewHosts:   false,
		},
	}
	svc, enriched, hostRepo := newPostDiscoveryTestSvc(map[string]*db.Host{"10.10.0.1": h}, settings, jobs)

	svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP("10.10.0.1")})

	assert.Equal(t, []uuid.UUID{h.ID}, *enriched)
	assert.Equal(t, []uuid.UUID{h.ID}, hostRepo.refreshedDeviceTypes)
	assert.Empty(t, jobs.queued(), "auto-scan disabled must queue zero scans")
}

func TestOnHostsDiscovered_EnrichesAndQueuesAutoScanWhenEnabled(t *testing.T) {
	h := hostUp("10.10.0.2")
	jobs := &fakeScanJobs{}
	settings := &fakeSettingsReader{
		bools: map[string]bool{
			SettingAutoEnrichNewHosts: true,
			SettingAutoScanNewHosts:   true,
		},
		ints: map[string]int{
			SettingAutoScanMaxHosts: 10,
		},
	}
	svc, enriched, _ := newPostDiscoveryTestSvc(map[string]*db.Host{"10.10.0.2": h}, settings, jobs)

	svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP("10.10.0.2")})

	assert.Equal(t, []uuid.UUID{h.ID}, *enriched)
	assert.Equal(t, []string{"Smart Scan: 10.10.0.2 [os_detection]"}, jobs.queued())
}

func TestOnHostsDiscovered_RespectsExclusionsAndIgnoredHosts(t *testing.T) {
	okHost := hostUp("10.10.0.10")
	excludedHost := hostUp("10.10.0.11")
	ignoredHost := hostUp("10.10.0.12")
	ignoredHost.IgnoreScanning = true
	goneHost := hostUp("10.10.0.13")
	goneHost.Status = hostStatusGone

	hosts := map[string]*db.Host{
		"10.10.0.10": okHost,
		"10.10.0.11": excludedHost,
		"10.10.0.12": ignoredHost,
		"10.10.0.13": goneHost,
	}
	jobs := &fakeScanJobs{}
	settings := &fakeSettingsReader{
		bools: map[string]bool{
			SettingAutoEnrichNewHosts: true,
			SettingAutoScanNewHosts:   true,
		},
	}
	svc, enriched, _ := newPostDiscoveryTestSvc(hosts, settings, jobs)
	svc.exclusionsFn = func(_ context.Context, _ []string) (db.ExclusionList, error) {
		return db.ParseExclusionList([]string{"10.10.0.11/32"}), nil
	}

	svc.OnHostsDiscovered(nil, []net.IP{
		net.ParseIP("10.10.0.10"),
		net.ParseIP("10.10.0.11"),
		net.ParseIP("10.10.0.12"),
		net.ParseIP("10.10.0.13"),
	})

	assert.Equal(t, []uuid.UUID{okHost.ID}, *enriched)
	assert.Equal(t, []string{"Smart Scan: 10.10.0.10 [os_detection]"}, jobs.queued())
}

func TestOnHostsDiscovered_EnforcesMaxHostsCap(t *testing.T) {
	h1 := hostUp("10.10.0.21")
	h2 := hostUp("10.10.0.22")
	h3 := hostUp("10.10.0.23")
	hosts := map[string]*db.Host{
		"10.10.0.21": h1,
		"10.10.0.22": h2,
		"10.10.0.23": h3,
	}
	jobs := &fakeScanJobs{}
	settings := &fakeSettingsReader{
		bools: map[string]bool{
			SettingAutoEnrichNewHosts: false,
			SettingAutoScanNewHosts:   true,
		},
		ints: map[string]int{
			SettingAutoScanMaxHosts: 2,
		},
	}
	svc, enriched, _ := newPostDiscoveryTestSvc(hosts, settings, jobs)

	svc.OnHostsDiscovered(nil, []net.IP{
		net.ParseIP("10.10.0.21"),
		net.ParseIP("10.10.0.22"),
		net.ParseIP("10.10.0.23"),
	})

	assert.Empty(t, *enriched, "Tier 0 disabled must not run enricher")
	require.Len(t, jobs.queued(), 2)
}

func TestOnHostsDiscovered_FailsClosedOnExclusionErrorAndSafeOnSettingsError(t *testing.T) {
	h := hostUp("10.10.0.30")

	t.Run("exclusion lookup error aborts enrichment and scanning", func(t *testing.T) {
		jobs := &fakeScanJobs{}
		svc, enriched, _ := newPostDiscoveryTestSvc(
			map[string]*db.Host{"10.10.0.30": h},
			&fakeSettingsReader{bools: map[string]bool{SettingAutoScanNewHosts: true}},
			jobs,
		)
		svc.exclusionsFn = func(context.Context, []string) (db.ExclusionList, error) {
			return nil, errors.New("db unavailable")
		}
		svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP("10.10.0.30")})
		assert.Empty(t, *enriched)
		assert.Empty(t, jobs.queued())
	})

	t.Run("settings DB error keeps auto-scan off", func(t *testing.T) {
		jobs := &fakeScanJobs{}
		svc, enriched, _ := newPostDiscoveryTestSvc(
			map[string]*db.Host{"10.10.0.30": h},
			&fakeSettingsReader{err: errors.New("db down")},
			jobs,
		)
		svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP("10.10.0.30")})
		assert.Equal(t, []uuid.UUID{h.ID}, *enriched, "Tier 0 defaults to true")
		assert.Empty(t, jobs.queued(), "auto-scan defaults to false on error")
	})
}

func TestOnHostsDiscovered_ShortCircuitsWhenBothSettingsDisabled(t *testing.T) {
	lookedUp := false
	jobs := &fakeScanJobs{}
	svc, _, _ := newPostDiscoveryTestSvc(
		map[string]*db.Host{},
		&fakeSettingsReader{bools: map[string]bool{
			SettingAutoEnrichNewHosts: false,
			SettingAutoScanNewHosts:   false,
		}},
		jobs,
	)
	svc.hostByIPFn = func(context.Context, db.IPAddr) (*db.Host, error) {
		lookedUp = true
		return nil, errors.New("should not be called")
	}

	svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP("10.10.0.40")})
	assert.False(t, lookedUp)
	assert.Empty(t, jobs.queued())
}

func TestOnHostsDiscovered_RechecksEligibilityAfterEnrichment(t *testing.T) {
	deletedHost := hostUp("10.10.0.51")
	ignoredDuringEnrich := hostUp("10.10.0.52")
	excludedDuringEnrich := hostUp("10.10.0.53")
	stillValid := hostUp("10.10.0.54")

	hosts := map[string]*db.Host{
		"10.10.0.51": deletedHost,
		"10.10.0.52": ignoredDuringEnrich,
		"10.10.0.53": excludedDuringEnrich,
		"10.10.0.54": stillValid,
	}
	jobs := &fakeScanJobs{}
	settings := &fakeSettingsReader{bools: map[string]bool{
		SettingAutoEnrichNewHosts: true,
		SettingAutoScanNewHosts:   true,
	}}
	svc, _, hostRepo := newPostDiscoveryTestSvc(hosts, settings, jobs)

	exclusionsCall := 0
	svc.exclusionsFn = func(_ context.Context, _ []string) (db.ExclusionList, error) {
		exclusionsCall++
		if exclusionsCall == 1 {
			return nil, nil
		}
		// Exclusion added while Tier 0 ran.
		return db.ParseExclusionList([]string{"10.10.0.53/32"}), nil
	}

	svc.tier0EnrichFn = func(_ context.Context, _ *db.DB, _ []*db.Host) {
		// Mutate state during Tier 0 enrichment.
		ignoredDuringEnrich.IgnoreScanning = true
	}
	hostRepo.getHostFn = func(_ context.Context, id uuid.UUID) (*db.Host, error) {
		if id == deletedHost.ID {
			return nil, apierrors.ErrNotFoundWithID("host", id.String())
		}
		for _, h := range hosts {
			if h.ID == id {
				return h, nil
			}
		}
		return nil, apierrors.ErrNotFoundWithID("host", id.String())
	}

	svc.OnHostsDiscovered(nil, []net.IP{
		net.ParseIP("10.10.0.51"),
		net.ParseIP("10.10.0.52"),
		net.ParseIP("10.10.0.53"),
		net.ParseIP("10.10.0.54"),
	})

	assert.Equal(t, []string{"Smart Scan: 10.10.0.54 [os_detection]"}, jobs.queued())
}

func TestOnHostsDiscovered_ConcurrentCallbacksDeduplicate(t *testing.T) {
	h := hostUp("10.10.0.60")
	jobs := &fakeScanJobs{}
	settings := &fakeSettingsReader{bools: map[string]bool{
		SettingAutoEnrichNewHosts: false,
		SettingAutoScanNewHosts:   true,
	}}
	svc, _, _ := newPostDiscoveryTestSvc(map[string]*db.Host{"10.10.0.60": h}, settings, jobs)

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.OnHostsDiscovered(nil, []net.IP{net.ParseIP("10.10.0.60")})
		}()
	}
	wg.Wait()

	assert.Equal(t, []string{"Smart Scan: 10.10.0.60 [os_detection]"}, jobs.queued())
}
