//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolverPageReadOnly(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	host, empty, omitted := f.host("192.0.2.1"), f.host("192.0.2.2"), f.host("192.0.2.3")
	d := hardwareChoice("Lab speaker")
	f.choose(host, d)
	f.choose(omitted, d)
	f.exec(`INSERT INTO identity_observations(host_id,address,observed_at,source,evidence,port,transport,state,period)
 SELECT id,ip_address,now(),'port-scan','[{"signal":"service","name":"GitLab"}]',p,'tcp','open',
 address_period(ip_address)
 FROM hosts CROSS JOIN unnest(ARRAY[80,443]) p WHERE id=$1`, host)
	rules := defaultRules(t)
	page, err := NewIdentityRepository(f.db).ResolverInputs(f.ctx, []uuid.UUID{empty, host}, time.Now(), rules)
	require.NoError(t, err)
	assert.NotContains(t, page.Hosts, omitted)
	require.Contains(t, page.Hosts, empty)
	got := page.Resolver(rules.Catalog.ProductInfo).Resolve(page.Hosts[host], page.At).Identity
	require.Equal(t, "Lab speaker", *got.Hardware.Label)
	require.Len(t, got.Software, 2)
	assert.Equal(t, 80, got.Software[0].Scope.Port)
	assert.Equal(t, 443, got.Software[1].Scope.Port)
	assert.Zero(t, f.count("SELECT count(*) FROM identity_findings"))
	assert.Equal(t, 2, f.count("SELECT count(*) FROM identity_decisions"))
}
