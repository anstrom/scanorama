//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/identity"
)

func TestHostProductsReadOnlyPage(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	device, empty, omitted := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("192.0.2.3")
	const model = "Phantom I 108 dB"
	repo := NewHostRepository(f.db)
	for _, id := range []uuid.UUID{device, omitted} {
		_, err := repo.SetHostProductConfirmation(f.ctx, id, HostProductConfirmation{
			Status: ProductConfirmed, ProductID: "devialet", Model: model, Reason: "private",
		})
		require.NoError(t, err)
	}
	_, err := repo.SetHostProductConfirmation(f.ctx, empty, HostProductConfirmation{Status: ProductUnknown})
	require.NoError(t, err)
	f.exec(`INSERT INTO identity_observations(host_id,address,observed_at,source,evidence)
		VALUES ($1,'192.0.2.1',now(),'inventory-import',
		'[{"signal":"hardware","name":"iPhone 15"},{"signal":"os","name":"Debian"}]')`, device)
	f.exec(`INSERT INTO identity_observations(host_id,address,observed_at,source,evidence,port,transport,state)
		SELECT $1,'192.0.2.1',now(),'port-scan','[{"signal":"service","name":"GitLab"}]',p,'tcp','open'
		FROM unnest(ARRAY[80,443]) p`, device)
	page, err := NewIdentityRepository(f.db).HostProducts(f.ctx, []uuid.UUID{empty, device})
	require.NoError(t, err)
	assert.Equal(t, HostProducts{Declined: true}, page[empty])
	assert.NotContains(t, page, omitted)
	item := page[device]
	assert.Equal(t, "devialet", item.ConfirmedID)
	assert.Equal(t, model, item.Model)
	names := make([]string, len(item.Current))
	for i := range item.Current {
		names[i] = item.Current[i].Name
	}
	assert.ElementsMatch(t, []string{"GitLab", "Debian", "iPhone 15"}, names)
	assert.Zero(t, f.count("SELECT count(*) FROM identity_runs"))
	assert.Zero(t, f.count("SELECT count(*) FROM identity_reviews"))
}

func TestHostProductsFilterInactive(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	late, disputed, stale := f.host("192.0.2.4"), f.host("192.0.2.5"), f.host("192.0.2.6")
	rejected, withdrawn := f.host("192.0.2.7"), f.host("192.0.2.8")
	f.port(f.job("completed", 1, ""), late, 443, "closed", "")
	f.exec(`INSERT INTO identity_observations
		(host_id,address,observed_at,source,evidence,port,transport,state,virtual_host)
		VALUES ($1,'192.0.2.4',now()-interval '2 hours','inventory-import',
		'[{"signal":"imported-application","name":"GitLab"}]',443,'tcp','open','git.example')`, late)
	f.exec(`INSERT INTO identity_observations(host_id,address,observed_at,source,evidence,state)
		VALUES ($1,'192.0.2.5',now(),'inventory-import',
			'[{"signal":"os","name":"Debian"},{"signal":"os","name":"Ubuntu"}]',''),
			($2,'192.0.2.6',now()-interval '2 days','host-os','[{"signal":"os","name":"Ubuntu"}]',''),
			($3,'192.0.2.8',now(),'host-os','[{"signal":"os","name":"Debian"}]','withdrawn')`,
		disputed, stale, withdrawn)
	// A rejection follows its subject even after the observation expires.
	old := uuid.New()
	f.exec(`INSERT INTO identity_observations(id,host_id,address,observed_at,source,evidence)
		VALUES ($1,$2,'192.0.2.7',now()-interval '2 days','host-os','[{"signal":"os","name":"Debian"}]'),
			(uuid_generate_v4(),$2,'192.0.2.7',now(),'host-os','[{"signal":"os","name":"Debian"}]')`, old, rejected)
	f.exec(`INSERT INTO identity_reviews(host_id,decisions) VALUES ($1, jsonb_build_array(jsonb_build_object(
		'basis_observation',$2::text,'product','debian','component','os','field','identity','verdict','rejected')))`,
		rejected, old)
	repo := NewIdentityRepository(f.db)
	repo.Policy.ObservationMaxAge = 24 * time.Hour
	ids := []uuid.UUID{late, disputed, stale, rejected, withdrawn}
	page, err := repo.HostProducts(f.ctx, ids)
	require.NoError(t, err)
	for _, id := range ids {
		assert.Empty(t, page[id].Current, "host %s", id)
	}
	assert.Zero(t, f.count("SELECT count(*) FROM identity_observations WHERE state='closed'"))
	assert.Zero(t, f.count("SELECT count(*) FROM identity_runs"))
	// Reopening a listener restores its current application.
	f.exec(`INSERT INTO identity_observations
		(host_id,address,observed_at,source,evidence,port,transport,state,virtual_host)
		SELECT host_id,address,now(),source,evidence,port,transport,state,virtual_host
		FROM identity_observations WHERE host_id=$1`, late)
	page, err = repo.HostProducts(f.ctx, ids)
	require.NoError(t, err)
	require.Len(t, page[late].Current, 1)
	assert.Equal(t, "gitlab", page[late].Current[0].ID)
}

func TestHostProductsApplyDecisions(t *testing.T) {
	f := newRetentionFixture(t).migrate()
	host := f.host("192.0.2.9")
	repo := NewIdentityRepository(f.db)
	_, err := repo.Host(f.ctx, host, &IdentityChange{Actor: "operator", Manual: &identity.Evidence{Name: "debian"}})
	require.NoError(t, err)
	page, err := repo.HostProducts(f.ctx, []uuid.UUID{host})
	require.NoError(t, err)
	require.Len(t, page[host].Current, 1)
	assert.Equal(t, "debian", page[host].Current[0].ID)
}
