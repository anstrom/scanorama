//go:build integration

package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegularPortCoverageFollowsStoredResultsAndOwnership(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.73"
	id := f.host(ip)
	jobs := NewScanRepository(f.db)
	ports := NewPortScanRepository(f.db)
	stage := func(at time.Time) uuid.UUID {
		t.Helper()
		job := uuid.New()
		f.exec("INSERT INTO scan_jobs(id,status,started_at) VALUES($1,'running',now())", job)
		held, err := ports.StoreRegularScan(f.ctx, id, ip, f.read(at), nil, job, RegularPortScanMinPorts)
		require.NoError(t, err)
		require.True(t, held)
		return job
	}
	check := func(need bool) {
		t.Helper()
		knowledge, err := NewSmartScanRepository(f.db).Knowledge(f.ctx, []uuid.UUID{id})
		require.NoError(t, err)
		assert.Equal(t, need, knowledge[id].NeedsRegularPortScan)
	}

	zero := uuid.New()
	f.exec(`INSERT INTO scan_jobs(id,status,started_at,smart_stage,stage_address,address_period)
		VALUES ($1,'running',now(),'port_expansion',$2,address_period($2))`, zero, ip)
	held, err := ports.StoreRegularScan(f.ctx, id, ip, f.read(time.Now()), nil, zero, 0)
	require.NoError(t, err)
	require.True(t, held)
	require.NoError(t, jobs.CompleteScan(f.ctx, zero))
	check(true)

	now := time.Now().UTC().Truncate(time.Microsecond)
	newer, older := stage(now), stage(now.Add(-time.Second))
	check(false)
	require.NoError(t, jobs.CompleteScan(f.ctx, older))
	require.NoError(t, jobs.CompleteScan(f.ctx, newer))
	var at time.Time
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		"SELECT (regular_port_scan).observed_at FROM hosts WHERE id=$1", id).Scan(&at))
	assert.True(t, now.Equal(at), "an older report keeps the newer coverage")

	inFlight := stage(now)
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", id)
	f.exec("UPDATE hosts SET ip_vacated=false WHERE id=$1", id)
	require.NoError(t, jobs.CompleteScan(f.ctx, inFlight))
	check(true)
	failed := stage(time.Now())
	require.NoError(t, jobs.StopScan(f.ctx, failed))
	require.Error(t, jobs.CompleteScan(f.ctx, failed))
	check(false)

	f.exec(`INSERT INTO host_mac_conflicts(host_id,reported_mac,first_seen,last_seen)
		VALUES($1,'02:00:00:00:00:01',now(),now())`, id)
	check(true)
	f.exec("UPDATE hosts SET is_vip=true WHERE id=$1", id)
	check(false)
}

func TestRegularPortCoverageDoesNotBlockScanCompletion(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.74"
	id := f.host(ip)
	job := f.job("running", 0, "")
	ports := NewPortScanRepository(f.db)
	held, err := ports.StoreRegularScan(f.ctx, id, ip, f.read(time.Now()), nil, job, RegularPortScanMinPorts)
	require.NoError(t, err)
	require.True(t, held)

	read := f.read(time.Now())
	tx, err := f.db.BeginTxx(f.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, origin, held, err := lockEvidenceOwner(f.ctx, tx, id, ip, read)
	require.NoError(t, err)
	require.True(t, held)
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	require.NoError(t, NewScanRepository(f.db).CompleteScan(ctx, job))
	require.NoError(t, recordRegularScan(ctx, tx, id, origin, job, RegularPortScanMinPorts, true))
	require.NoError(t, tx.Commit())
}

func TestRegularPortCoverageSurvivesMergeDuringCompletion(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	const ip = "192.0.2.75"
	source := f.host(ip)
	survivor := f.host("192.0.2.76")
	f.exec("UPDATE hosts SET ip_vacated=true WHERE id=$1", survivor)
	job := f.job("running", 0, "")
	held, err := NewPortScanRepository(f.db).StoreRegularScan(f.ctx, source, ip, f.read(time.Now()),
		nil, job, RegularPortScanMinPorts)
	require.NoError(t, err)
	require.True(t, held)
	tx, err := f.db.BeginTxx(f.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, mergeHostsTx(f.ctx, tx, survivor, source))
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	require.NoError(t, NewScanRepository(f.db).CompleteScan(ctx, job))
	require.NoError(t, tx.Commit())
	knowledge, err := NewSmartScanRepository(f.db).Knowledge(f.ctx, []uuid.UUID{survivor})
	require.NoError(t, err)
	require.Contains(t, knowledge, survivor)
	assert.False(t, knowledge[survivor].NeedsRegularPortScan)
}
