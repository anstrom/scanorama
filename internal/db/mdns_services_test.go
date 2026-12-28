package db

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/structured"
)

func TestMDNSReplies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []string
		want   string
	}{
		{"consistent", []string{"X", "X", ""}, "X"},
		{"conflicting", []string{"X", "Y", "X"}, ""},
		{"missing", []string{"", ""}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var services []MDNSService
			for _, model := range tc.models {
				services = append(services, MDNSService{Type: "_ipp._tcp", Port: 631, Model: model})
			}
			replies, model := mdnsReplies(services)
			require.Equal(t, tc.want, model)
			for i, s := range services {
				reply, ok := structured.FromFacts(replies[i].Source, replies[i].Facts)
				require.True(t, ok)
				require.False(t, reply.ReportsHardware())
				require.Equal(t, s.Model, reply.Fields["model"])
				require.Equal(t, s.Type, reply.Fields["type"])
				require.Equal(t, "631", reply.Fields["port"])
			}
			n := len(services)
			if tc.want != "" {
				reply, ok := structured.FromFacts(replies[n].Source, replies[n].Facts)
				require.True(t, ok)
				require.True(t, reply.ReportsHardware())
				require.Equal(t, tc.want, reply.Fields["model"])
				n++
			}
			require.Len(t, replies, n)
		})
	}
}
