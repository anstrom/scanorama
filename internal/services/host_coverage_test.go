package services

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
)

func missingName(cmp string) *db.FilterExpr {
	return &db.FilterExpr{Op: "AND", Conditions: []db.FilterExpr{{Field: "missing", Cmp: cmp, Value: "name"}}}
}

func TestHostService_HostCoverage(t *testing.T) {
	var seen db.HostFilters
	repo := nameOrderRepo(t, &seen)
	repo.hostCoverageFn = func(_ context.Context, f *db.HostFilters) (*db.HostCoverage, error) {
		assert.Equal(t, "up", f.Status)
		return &db.HostCoverage{Total: 6, MissingOS: 3}, nil
	}
	got, err := NewHostService(repo, discardLogger()).HostCoverage(context.Background(), &db.HostFilters{Status: "up"})
	require.NoError(t, err)
	// .10 has no name at all and .9 only a generated one, which is not shown.
	assert.Equal(t, &db.HostCoverage{Total: 6, MissingName: 2, MissingOS: 3}, got)
	assert.Equal(t, "up", seen.Status)
}

func TestHostService_HostCoverage_Errors(t *testing.T) {
	failed := errors.New("connection lost")
	var seen db.HostFilters

	repo := nameOrderRepo(t, &seen)
	repo.hostCoverageFn = func(context.Context, *db.HostFilters) (*db.HostCoverage, error) { return nil, failed }
	_, err := NewHostService(repo, discardLogger()).HostCoverage(context.Background(), nil)
	assert.ErrorIs(t, err, failed)

	repo.hostCoverageFn = func(context.Context, *db.HostFilters) (*db.HostCoverage, error) {
		return &db.HostCoverage{}, nil
	}
	repo.listHostNamesFn = func(context.Context, *db.HostFilters) ([]*db.Host, error) { return nil, failed }
	svc := NewHostService(repo, discardLogger())
	for _, filters := range []*db.HostFilters{nil, {Expr: missingName("is")}} {
		_, err = svc.HostCoverage(context.Background(), filters)
		assert.ErrorIs(t, err, failed)
	}
}

func TestHostService_HostCoverageDetails(t *testing.T) {
	id := uuid.New()
	want := []db.HostCoverageDetail{{HostID: id, OpenPorts: 2}}
	failed := errors.New("connection lost")
	repo := &mockHostRepo{}
	repo.coverageDetailsFn = func(_ context.Context, ids []uuid.UUID) ([]db.HostCoverageDetail, error) {
		if ids[0] != id {
			return nil, failed
		}
		return want, nil
	}
	svc := NewHostService(repo, discardLogger())

	got, err := svc.HostCoverageDetails(context.Background(), []uuid.UUID{id})
	require.NoError(t, err)
	assert.Equal(t, want, got)

	_, err = svc.HostCoverageDetails(context.Background(), []uuid.UUID{uuid.New()})
	assert.ErrorIs(t, err, failed)
}

// Every service method that takes a host filter has to resolve a missing-name
// condition: left alone, it matches nothing.
func TestMissingNameFilterIsResolvedEverywhere(t *testing.T) {
	calls := map[string]func(*testing.T, *mockHostRepo, *db.HostFilters) error{
		"list": func(_ *testing.T, repo *mockHostRepo, f *db.HostFilters) error {
			_, _, err := NewHostService(repo, discardLogger()).ListHosts(context.Background(), f, 0, 10)
			return err
		},
		"list IDs": func(_ *testing.T, repo *mockHostRepo, f *db.HostFilters) error {
			_, err := NewHostService(repo, discardLogger()).ListHostIDs(context.Background(), f, 10)
			return err
		},
		"list by name": func(_ *testing.T, repo *mockHostRepo, f *db.HostFilters) error {
			_, err := NewHostService(repo, discardLogger()).ListHostIDsByName(context.Background(), f)
			return err
		},
		"coverage": func(_ *testing.T, repo *mockHostRepo, f *db.HostFilters) error {
			_, err := NewHostService(repo, discardLogger()).HostCoverage(context.Background(), f)
			return err
		},
		"reclassify": func(t *testing.T, repo *mockHostRepo, f *db.HostFilters) error {
			fake := &fakeReclassifyRepo{listNames: repo.listHostNamesFn}
			r := NewDeviceTypeReclassifier(fake, discardLogger())
			t.Cleanup(r.Stop)
			_, err := r.Start(context.Background(), f)
			if fake.filters != nil {
				_, _ = repo.listHostIDsFn(context.Background(), fake.filters, 0)
			}
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			var seen, final db.HostFilters
			repo := nameOrderRepo(t, &seen)
			all := repo.listHostNamesFn
			firstLookup := true
			repo.listHostNamesFn = func(ctx context.Context, f *db.HostFilters) ([]*db.Host, error) {
				if firstLookup {
					firstLookup = false
					assert.Nil(t, f.Expr, "the names are looked up without the condition on them")
					assert.Equal(t, "up", f.Status, "the other filters still apply")
				} else {
					final = *f
				}
				return all(ctx, f)
			}
			repo.listHostsFn = func(_ context.Context, f *db.HostFilters, _, _ int) ([]*db.Host, int64, error) {
				final = *f
				return nil, 0, nil
			}
			repo.listHostIDsFn = func(_ context.Context, f *db.HostFilters, _ int) ([]uuid.UUID, error) {
				final = *f
				return nil, nil
			}
			repo.hostCoverageFn = func(context.Context, *db.HostFilters) (*db.HostCoverage, error) {
				return &db.HostCoverage{}, nil
			}

			filters := &db.HostFilters{Status: "up", Expr: missingName("is")}
			require.NoError(t, call(t, repo, filters))

			require.NotNil(t, final.Expr)
			sql, args, err := db.TranslateFilterExpr(final.Expr, 1)
			require.NoError(t, err)
			assert.Equal(t, "(h.id = ANY($1::uuid[]))", sql)
			require.Len(t, args, 1)

			repo.listHostNamesFn = func(context.Context, *db.HostFilters) ([]*db.Host, error) {
				return nil, errors.New("connection lost")
			}
			assert.Error(t, call(t, repo, filters))
		})
	}
}

// The hosts counted as nameless have to be the ones the list shows by their
// address under whatever order is saved.
func TestNamelessHostsMatchesEverySavedRankOrder(t *testing.T) {
	var seen db.HostFilters
	hosts, err := nameOrderRepo(t, &seen).listHostNamesFn(context.Background(), &db.HostFilters{})
	require.NoError(t, err)
	mdns, generated := "printer.local", "192-0-2-77.dynamic.example.net"
	hosts = append(hosts,
		&db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.77")}, MDNSName: &mdns},
		&db.Host{ID: uuid.New(), IPAddress: db.IPAddr{IP: net.ParseIP("192.0.2.77")}, PTRNames: []string{generated}},
	)

	reversed := slices.Clone(DefaultIdentityRankOrder)
	slices.Reverse(reversed)
	saved := map[string][]string{
		"default": completeRankOrder(nil), "reversed": reversed, "one source": completeRankOrder([]string{"cert"}),
	}
	for name, order := range saved {
		t.Run(name, func(t *testing.T) {
			shownByAddress := make([]uuid.UUID, 0)
			for _, host := range hosts {
				if HostDisplayName(host, order).Source == SourceIP {
					shownByAddress = append(shownByAddress, host.ID)
				}
			}
			assert.Equal(t, shownByAddress, namelessHosts(hosts))
		})
	}
}
