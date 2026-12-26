//go:build integration

package scanning

import (
	"context"
	"fmt"
	"testing"

	"github.com/Ullaakut/nmap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// With many ports in one state nmap stops listing them and summarizes them in
// <extraports>. A change from a previously open state must still be recorded.
func TestStoreScanResults_FoldedPortsReplaceOpenState(t *testing.T) {
	database := setupTestDB(t)
	ctx := context.Background()
	const address = "10.48.0.140"
	cleanupHost(t, database, address)

	const report = `<nmaprun><host><status state="up" reason="syn-ack"/>
<address addr="%s" addrtype="ipv4"/><ports>%s
</ports></host><runstats><hosts up="1" down="0" total="1"/></runstats></nmaprun>`
	const open22 = `<port protocol="tcp" portid="22"><state state="open" reason="syn-ack"/></port>`
	store := func(body string) {
		var run nmap.Run
		require.NoError(t, nmap.Parse([]byte(fmt.Sprintf(report, address, body)), &run))
		result := &ScanResult{}
		convertNmapResults(&run, result)
		config := &ScanConfig{Targets: []string{address}, Ports: "T:22,8000-8100,U:161-200", ScanType: "connect"}
		require.NoError(t, storeScanResults(ctx, database, config, result, nil))
	}

	store(open22 + `<port protocol="tcp" portid="8080"><state state="open" reason="syn-ack"/></port>
<port protocol="tcp" portid="8090"><state state="open" reason="syn-ack"/></port>`)
	store(open22 + `<port protocol="udp" portid="161"><state state="open" reason="udp-response"/></port>`)
	store(open22 + `<extraports state="closed" count="100">
<extrareasons reason="conn-refused" count="100" proto="tcp" ports="8000-8089,8091-8100"/></extraports>
<extraports state="filtered" count="1">
<extrareasons reason="no-response" count="1" proto="tcp" ports="8090"/></extraports>
<extraports state="open|filtered" count="40">
<extrareasons reason="no-response" count="40" proto="udp" ports="161-200"/></extraports>`)

	// An ACK scan's "unfiltered" says nothing about open or closed.
	store(`<extraports state="unfiltered" count="1">
<extrareasons reason="reset" count="1" proto="tcp" ports="22"/></extraports>`)

	rows, err := database.QueryContext(ctx, `
		SELECT DISTINCT ON (p.port) p.port, p.state FROM port_scans p
		JOIN hosts h ON h.id = p.host_id WHERE h.ip_address = $1
		ORDER BY p.port, p.scanned_at DESC, p.id DESC`, address)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	got := map[int]string{}
	for rows.Next() {
		var port int
		var state string
		require.NoError(t, rows.Scan(&port, &state))
		got[port] = state
	}
	require.NoError(t, rows.Err())

	// The other folded ports were never open and get no row.
	assert.Equal(t, map[int]string{22: "open", 161: "filtered", 8080: "closed", 8090: "filtered"}, got)
}
