package nmapexec

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCombineReportsRetainsTimestamps(t *testing.T) {
	v4, err := Parse([]byte(`<nmaprun start="1767225600">
        <host starttime="1767225601" endtime="1767225602"><address addr="192.0.2.1" addrtype="ipv4"/></host>
        <runstats><finished time="1767225603"/><hosts up="1" total="1"/></runstats></nmaprun>`))
	require.NoError(t, err)
	v6, err := Parse([]byte(`<nmaprun start="1767225604">
        <host starttime="1767225605" endtime="1767225606"><address addr="2001:db8::1" addrtype="ipv6"/></host>
        <runstats><finished time="1767225607"/><hosts up="1" total="1"/></runstats></nmaprun>`))
	require.NoError(t, err)

	output, err := CombineReports([]*Report{v4, v6}, nil)
	require.NoError(t, err)
	combined, err := Parse(output)
	require.NoError(t, err)
	require.Len(t, combined.Hosts, 2)
	require.Equal(t, time.Time(v4.Start), time.Time(combined.Start))
	require.Equal(t, time.Time(v6.Stats.Finished.Time), time.Time(combined.Stats.Finished.Time))
	require.Equal(t, time.Time(v4.Hosts[0].EndTime), time.Time(combined.Hosts[0].EndTime))
	require.Equal(t, time.Time(v6.Hosts[0].EndTime), time.Time(combined.Hosts[1].EndTime))
}
