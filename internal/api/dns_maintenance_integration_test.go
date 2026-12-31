//go:build integration

package api

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/db"
	internaldns "github.com/anstrom/scanorama/internal/dns"
	"github.com/anstrom/scanorama/internal/enrichment"
)

func TestDNSMaintenanceNamesAndClassifiesHost(t *testing.T) {
	a := newHostProductAPI(t)
	ctx := t.Context()
	const ip, name = "192.0.2.156", "lab-apple-watch.example.test"
	id := a.addHost(t, ip)
	const manualIP, conflictIP = "192.0.2.157", "192.0.2.158"
	manual, conflict := a.addHost(t, manualIP), a.addHost(t, conflictIP)
	const retainedIP, retainedName = "192.0.2.159", "retained.example.test"
	retained := a.addHost(t, retainedIP)
	a.reverseAnswer(t, retainedIP, retainedName)
	a.exec(t, `UPDATE dns_cache SET resolved_value='', last_error='test resolver failure'
		WHERE lookup_key=$1`, retainedIP)
	a.reverseAnswer(t, manualIP, "manual-ptr.example.test")
	a.exec(t, `UPDATE hosts SET hostname='typed-name', hostname_source='manual' WHERE id=$1`, manual)
	a.reverseAnswer(t, conflictIP, "conflict-ptr.example.test")
	a.exec(t, `INSERT INTO host_mac_conflicts (host_id, reported_mac) VALUES ($1, '02:00:5e:00:53:01')`, conflict)
	a.exec(t, `SELECT record_port_state(
		ROW(ip_address, mac_address, $2::timestamptz, address_period(ip_address))::evidence_origin,
		62078, 'tcp', 'open', NULL, gen_random_uuid()) FROM hosts WHERE id=$1`, id, time.Now())
	a.exec(t, `INSERT INTO dns_cache (direction, lookup_key, resolved_value, resolved_at, ttl_seconds)
		VALUES ('reverse', $1, '', now() - interval '1 hour', 60)`, ip)

	lookups := 0
	a.srv.dnsResolver = internaldns.New(a.database, internaldns.WithLookupAddrFn(
		func(_ context.Context, address string) ([]string, error) {
			assert.Equal(t, ip, address)
			lookups++
			return []string{name}, nil
		}),
		internaldns.WithLookupHostFn(func(context.Context, string) ([]string, error) {
			return []string{ip}, nil
		}))
	hosts := db.NewHostRepository(a.database)
	records := db.NewDNSRepository(a.database)
	enricher := enrichment.NewDNSEnricher(a.srv.dnsResolver, records, hosts).
		WithNetResolver(&net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("test only supplies PTR and address records")
		}})
	after := uuid.Nil
	require.NoError(t, a.srv.refreshDNS(ctx, hosts, enricher, &after))
	assert.Equal(t, 1, lookups)
	host, err := hosts.GetHost(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, host.Hostname)
	assert.Equal(t, name, *host.Hostname)
	require.NotNil(t, host.HostnameSource)
	assert.Equal(t, db.HostnameSourcePTR, *host.HostnameSource)
	require.NotNil(t, host.DeviceType)
	assert.Equal(t, "wearable", *host.DeviceType)
	manualHost, err := hosts.GetHost(ctx, manual)
	require.NoError(t, err)
	assert.Equal(t, new("typed-name"), manualHost.Hostname)
	conflictedHost, err := hosts.GetHost(ctx, conflict)
	require.NoError(t, err)
	assert.Nil(t, conflictedHost.Hostname)
	retainedHost, err := hosts.GetHost(ctx, retained)
	require.NoError(t, err)
	assert.Equal(t, new(retainedName), retainedHost.Hostname)

	answers, err := records.ListDNSRecords(ctx, id)
	require.NoError(t, err)
	for _, answer := range answers {
		if answer.RecordType == "PTR" {
			assert.Equal(t, name, answer.Value)
			return
		}
	}
	t.Fatal("refresh did not store a PTR record")
}
