//go:build integration

package db

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSmartStageUpgrade(t *testing.T) {
	database := baselineDatabase(t)
	f := retentionFixture{t: t, ctx: t.Context(), db: database}
	require.NoError(t, baselineOnly(t, database).Up(f.ctx))
	f.host("192.0.2.1")
	f.host("192.0.2.2")
	f.exec(`INSERT INTO scan_jobs(id, status, created_at, execution_details)
		SELECT gen_random_uuid(), 'pending', clock_timestamp(), jsonb_build_object(
			'name', 'Smart Scan: ' || ip || ' [' || stage || ']', 'ports', ports,
			'scan_targets', jsonb_build_array(ip))
		FROM (VALUES ('192.0.2.1','device_identification','T:80,U:161'),
		             ('192.0.2.1','unifi_model','10001'),
		             ('192.0.2.1','manual','80'),
		             ('192.0.2.2','os_detection','443')) jobs(ip,stage,ports)`)
	f.exec("DELETE FROM hosts WHERE ip_address='192.0.2.2'")
	f.host("192.0.2.2")
	require.NoError(t, NewMigrator(database.DB).Up(f.ctx))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM scan_jobs WHERE smart_stage='device_identification'
		AND stage_variant='full' AND stage_address='192.0.2.1' AND address_period=0 AND stage_ports='T:80,U:161'`))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM scan_jobs WHERE smart_stage='device_identification'
		AND stage_variant='ubiquiti.discovery' AND stage_ports='10001'`))
	require.Equal(t, 1, f.count("SELECT count(*) FROM scan_jobs WHERE smart_stage IS NULL"))
	require.Equal(t, 1, f.count(`SELECT count(*) FROM scan_jobs WHERE smart_stage='os_detection'
		AND address_period IS NULL`))
}
