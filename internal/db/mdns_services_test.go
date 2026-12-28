package db

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/structured"
)

func TestMDNSReplies(t *testing.T) {
	for _, tc := range []struct{ service, model, other, want string }{
		{"_ipp._tcp", "Printer", "", ""},
		{"_ipp._tcp", "AppleTV6,2", "", ""},
		{"_airplay._tcp", "Receiver", "", ""},
		{"_raop._tcp", "AppleTV6,2", "AppleTV6,2", "AppleTV6,2"},
		{"_airplay._tcp", "Mac17,12", "", "Mac17,12"},
		{"_airplay._tcp", "AppleTV6,2", "AppleTV18,1", ""},
		{"_ipp._tcp", "HP LaserJet", "MacBookPro18,3", "MacBookPro18,3"},
	} {
		var claims []structured.Reply
		for _, r := range mdnsReplies([]MDNSService{{tc.service, 7000, tc.model}, {"_raop._tcp", 7000, tc.other}}) {
			reply, ok := structured.FromFacts(r.Source, r.Facts)
			require.True(t, ok)
			require.False(t, reply.ReportsHardware())
			claims = append(claims, reply)
		}
		projected := projectMDNS(claims)
		require.Equal(t, tc.want, CurrentMDNSModel(projected))
		require.Subset(t, projected, claims, "every service stays visible")
	}
}
