//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegularPortScanUpgradeUsesStoredStageAndProbedCount(t *testing.T) {
	database := baselineDatabase(t)
	f := retentionFixture{t: t, ctx: t.Context(), db: database}
	require.NoError(t, migratorBefore(t, database, "022_").Up(f.ctx))
	f.exec(`INSERT INTO hosts(ip_address)
		SELECT '192.0.2.10'::inet + i FROM generate_series(0, 8) i`)
	f.exec(`WITH jobs AS (
		INSERT INTO scan_jobs(status, started_at, completed_at, smart_stage, stage_address,
			address_period, execution_details)
		SELECT 'completed', clock_timestamp(), CASE WHEN j.n <> 1 THEN clock_timestamp() END, j.stage,
			CASE WHEN j.stage IS NOT NULL THEN h.ip_address END,
			CASE WHEN j.stage IS NOT NULL THEN address_period(h.ip_address) END,
			jsonb_build_object('scan_targets', CASE WHEN j.n = 7 THEN jsonb_build_object(host(h.ip_address), false)
				ELSE jsonb_build_array(host(h.ip_address)) END)
		FROM (VALUES (0,'full_tcp'), (1,NULL), (2,NULL), (3,'service_scan'),
			(4,'os_detection'), (5,'port_expansion'), (6,'port_expansion'), (7,NULL), (8,'full_tcp')) j(n,stage)
		JOIN hosts h ON h.ip_address = '192.0.2.10'::inet + j.n
		RETURNING id, execution_details
	)
	INSERT INTO host_scan_timings(job_id, host_id, duration_ms, port_count)
	SELECT j.id, h.id, 1000, CASE h.ip_address WHEN '192.0.2.12' THEN 99 WHEN '192.0.2.18' THEN 1 ELSE 1000 END
	FROM jobs j JOIN hosts h ON j.execution_details->'scan_targets' ? host(h.ip_address)
	WHERE h.ip_address BETWEEN '192.0.2.11' AND '192.0.2.15' OR h.ip_address IN ('192.0.2.17','192.0.2.18')`)
	f.exec(`INSERT INTO port_scans (job_id,host_id,port,protocol,state,origin)
		SELECT j.id,h.id,22,'tcp','closed',
			ROW(h.ip_address,h.mac_address,now(),address_period(h.ip_address))::evidence_origin
		FROM hosts h JOIN scan_jobs j ON j.stage_address=h.ip_address WHERE h.ip_address='192.0.2.16'`)
	f.exec("UPDATE hosts SET ip_vacated=true WHERE ip_address='192.0.2.15'")
	f.exec("UPDATE hosts SET ip_vacated=false WHERE ip_address='192.0.2.15'")

	require.NoError(t, NewMigrator(database.DB).Up(f.ctx))
	var addresses []string
	require.NoError(t, database.SelectContext(f.ctx, &addresses, `SELECT host(ip_address) FROM hosts
		WHERE (regular_port_scan).period = address_period(ip_address) ORDER BY ip_address`))
	require.Equal(t, []string{"192.0.2.11", "192.0.2.16", "192.0.2.18"}, addresses)
}

func TestRegularPortScanUpgradeCombinesResultsAndTiming(t *testing.T) {
	database := baselineDatabase(t)
	f := retentionFixture{t: t, ctx: t.Context(), db: database}
	require.NoError(t, migratorBefore(t, database, "022_").Up(f.ctx))
	f.exec(`INSERT INTO hosts(ip_address)
		SELECT '192.0.2.20'::inet + n FROM generate_series(1, 5) n`)
	f.exec(`INSERT INTO scan_jobs(status, started_at, completed_at, smart_stage, stage_address,
			address_period, execution_details)
		SELECT 'completed', started.at, started.at + interval '1 second', j.stage,
			CASE WHEN j.stage IS NOT NULL THEN h.ip_address END,
			CASE WHEN j.stage IS NOT NULL THEN address_period(h.ip_address) END,
			jsonb_build_object('scan_targets', jsonb_build_array(host(h.ip_address)), 'timing_only', j.timing_only)
		FROM (VALUES (1,'port_expansion',false), (2,'port_expansion',false), (3,NULL,true),
			(4,NULL,false), (5,'port_expansion',false), (5,NULL,true)) j(n,stage,timing_only)
		JOIN hosts h ON h.ip_address = '192.0.2.20'::inet + j.n
		CROSS JOIN LATERAL (SELECT clock_timestamp() + CASE WHEN j.timing_only THEN interval '2 seconds'
			ELSE interval '0 seconds' END AS at) started`)
	f.exec(`INSERT INTO host_scan_timings(job_id, host_id, duration_ms, port_count)
		SELECT j.id, h.id, 1000, 100
		FROM scan_jobs j JOIN hosts h ON j.execution_details->'scan_targets' ? host(h.ip_address)
		WHERE h.ip_address <> '192.0.2.25' OR j.smart_stage IS NULL`)
	f.exec(`INSERT INTO port_scans(job_id, host_id, port, protocol, state, origin)
		SELECT j.id, h.id, 22, 'tcp', CASE WHEN h.ip_address='192.0.2.22' THEN 'open' ELSE 'closed' END,
			ROW(h.ip_address,h.mac_address,j.started_at,address_period(h.ip_address))::evidence_origin
		FROM scan_jobs j JOIN hosts h ON j.execution_details->'scan_targets' ? host(h.ip_address)
		WHERE NOT (j.execution_details->>'timing_only')::boolean`)
	require.NoError(t, NewMigrator(database.DB).Up(f.ctx))

	for _, tc := range []struct {
		ip, name          string
		noOpen, fromPorts bool
	}{
		{"192.0.2.21", "all closed with timing", true, true},
		{"192.0.2.22", "open with timing", false, true},
		{"192.0.2.23", "timing only", false, false},
		{"192.0.2.24", "few closed rows with broad timing", true, true},
		{"192.0.2.25", "older all closed and newer timing only", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var noOpen, rightTime bool
			require.NoError(t, database.QueryRowContext(t.Context(), `SELECT h.regular_port_scan_no_open,
				(regular_port_scan).observed_at = (SELECT CASE WHEN $2 THEN j.started_at ELSE j.completed_at END
					FROM scan_jobs j WHERE j.execution_details->'scan_targets' ? host(h.ip_address)
					ORDER BY j.started_at DESC LIMIT 1)
				FROM hosts h WHERE ip_address=$1`, tc.ip, tc.fromPorts).Scan(&noOpen, &rightTime))
			assert.Equal(t, tc.noOpen, noOpen)
			assert.True(t, rightTime, "coverage should use the latest job's port observation time when available")
		})
	}
}
