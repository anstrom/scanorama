//go:build integration

package db

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRoonPortDefinitionsDoNotChangeDeviceType(t *testing.T) {
	f := newMigratedRetentionFixture(t)
	id := f.host("192.0.2.60")
	f.exec("UPDATE hosts SET hostname='roon-nas.example', hostname_source='manual' WHERE id=$1", id)
	at := time.Now().Add(-time.Hour)
	for _, port := range []int{22, 3306, 9330} {
		f.listener(id, port, "open", at)
	}
	f.exec(`INSERT INTO port_scans(job_id,host_id,port,protocol,state,scanned_at,origin)
		VALUES($1,$2,$3,'udp',$4,$5,`+originSQL+`)`, f.job("completed", 0, ""), id, 9003, "open", at)
	hosts := NewHostRepository(f.db)
	reclassify := func() *Host {
		t.Helper()
		require.NoError(t, hosts.ReclassifyDeviceType(f.ctx, id))
		host, err := hosts.GetHost(f.ctx, id)
		require.NoError(t, err)
		return host
	}
	require.Equal(t, 2, f.count(`SELECT count(*) FROM port_definitions
	    WHERE (port,protocol) IN ((9330,'tcp'),(9003,'udp'))`))
	withDefinitions := reclassify()
	f.exec(`DELETE FROM port_definitions WHERE (port,protocol) IN ((9330,'tcp'),(9003,'udp'))`)
	withoutDefinitions := reclassify()
	require.Equal(t, strPtr("nas"), withoutDefinitions.DeviceType)
	require.Equal(t, withoutDefinitions.DeviceType, withDefinitions.DeviceType)
	require.Equal(t, withoutDefinitions.DeviceTypeConfidence, withDefinitions.DeviceTypeConfidence)
	require.Equal(t, withoutDefinitions.DeviceTypeEvidence, withDefinitions.DeviceTypeEvidence)
}
