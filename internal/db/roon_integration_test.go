//go:build integration

package db

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
	"github.com/anstrom/scanorama/internal/enrichment/plugins/roon"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func TestRoonServerInventory(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip, product = "192.0.2.59", "roon-server"
	id := f.host(ip)
	ids := []uuid.UUID{id}
	p := roon.Plugin()
	hosts := NewHostRepository(f.db)
	at := time.Now().Add(-time.Hour)
	for _, port := range []int{3306, 5432, 9330} {
		f.listener(id, port, "open", at)
	}
	reclassify := func() *string {
		t.Helper()
		require.NoError(t, hosts.ReclassifyDeviceType(f.ctx, id))
		host, err := hosts.GetHost(f.ctx, id)
		require.NoError(t, err)
		return host.DeviceType
	}
	beforeType := reclassify()
	require.Equal(t, strPtr("server"), beforeType)
	before := f.resolve(id)
	plan := func(want bool) {
		t.Helper()
		known, err := NewSmartScanRepository(f.db).Knowledge(f.ctx, ids)
		require.NoError(t, err)
		host, err := hosts.GetHost(f.ctx, id)
		require.NoError(t, err)
		req := ScanRequest{Stage: StageIdentify, Now: time.Now()}
		next := DecideScan(req, host, known[id], known[id].History, false)
		assert.Equal(t, want, next.Variant == p.ID)
		facts, err := hosts.ProbeEvidence(f.ctx, ids)
		require.NoError(t, err)
		assert.Equal(t, want, p.Matches(facts[id]))
	}
	plan(true)

	o := f.reply(id, ip)
	o.Source = p.ID
	o.Target.Endpoint = netip.AddrPortFrom(o.Target.Endpoint.Addr(), p.UDPPort)
	o.ObservedAt = o.ObservedAt.Add(-time.Minute)
	packet := []byte("SOOD\x02R\x0aservice_id\x00\x2400720724-5143-4a9b-abac-0e50cba674bb" +
		"\x0fdisplay_version\x00\x1b2.0 (build 1234) production")
	values, err := p.Decode(f.ctx, o.Target, packet)
	require.NoError(t, err)
	o.Facts = nil
	for _, value := range values {
		out, ok := capability.Lookup(value.Capability)
		require.True(t, ok)
		o.Facts = append(o.Facts, capability.StoredFact{Source: value.Capability, ParserRef: out.ParserRef,
			Value: value.Text})
	}
	f.storeReply(o, true)
	plan(false)
	assert.Equal(t, beforeType, reclassify())

	got := f.resolve(id)
	assert.Equal(t, before.Identity.Hardware, got.Identity.Hardware)
	assert.Equal(t, before.Identity.OS, got.Identity.OS)
	require.Len(t, got.Identity.Software, 1)
	a := got.Identity.Software[0]
	assert.Equal(t, identity.AnswerAccepted, a.State)
	assert.Equal(t, strPtr(product), a.ProductID)
	assert.Equal(t, strPtr("2.0"), a.Version)
	assert.Equal(t, strPtr("1234"), a.Build)
	assert.Equal(t, &identity.AnswerEvidence{
		State: identity.EvidenceFresh, Source: p.ID, ObservedAt: o.ObservedAt,
	}, a.Evidence)
	assert.Equal(t, identity.EndpointScope(identity.Endpoint{Address: ip, Transport: ProtocolUDP, Port: 9003}), a.Scope)
	counts, err := hosts.ProductCounts(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, counts[product])
	members, err := hosts.hostsForProduct(f.ctx, product)
	require.NoError(t, err)
	assert.Equal(t, ids, members)

	f.exec(`UPDATE identity_observations SET observed_at=now()-interval '8 days'
	    WHERE host_id=$1 AND source=$2`, id, p.ID)
	plan(true)
	choice := identity.OperatorDecision{
		Action: identity.ActionSelect, Kind: productcatalog.Software, Scope: a.Scope,
		Target: identity.Target{ProductID: product},
	}
	selected := f.choose(id, choice)
	plan(true)
	assert.Equal(t, strPtr("2.0"), f.resolve(id).Identity.Software[0].Version)
	choice.Release.Version, choice.Supersedes = "3.0", []string{selected.ID}
	selected = f.choose(id, choice)
	plan(false)
	assert.Equal(t, strPtr("3.0"), f.resolve(id).Identity.Software[0].Version)
	choice.Action, choice.Release, choice.Supersedes = identity.ActionReject, identity.Release{}, []string{selected.ID}
	rejected := f.choose(id, choice)
	plan(false)
	assert.Len(t, f.resolve(id).Identity.Software[0].Rejected, 1)
	counts, err = hosts.ProductCounts(f.ctx)
	require.NoError(t, err)
	assert.Zero(t, counts[product])
	f.choose(id, identity.OperatorDecision{Action: identity.ActionRevoke, Supersedes: []string{rejected.ID}})
	plan(true)

	closedAt := time.Now().Add(-time.Second)
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
		VALUES($1,$2,$3,'udp',$4,$5,`+originSQL+`)`, f.job("completed", 0, ""), id, p.UDPPort, "closed", closedAt)
	assert.Empty(t, f.resolve(id).Identity.Software)
}
