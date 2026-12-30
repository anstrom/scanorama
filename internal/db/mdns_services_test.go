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
		for _, r := range mdnsReplies([]MDNSService{
			{Type: tc.service, Port: 7000, Model: tc.model}, {Type: "_raop._tcp", Port: 7000, Model: tc.other},
		}) {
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

func TestMDNSListing(t *testing.T) {
	for _, bad := range []MDNSService{{Type: "_ipp._tcp"}, {Type: "bad"}, {Type: "_lab._tcp", Model: "Model"}} {
		require.Nil(t, mdnsReplies([]MDNSService{bad}))
	}
	replies := mdnsReplies([]MDNSService{{Type: "_lab._udp"}, {Type: "_lab._tcp"}})
	require.Len(t, replies, 1)
	require.Equal(t, "mdns.types", replies[0].Source)
	facts := replies[0].Facts
	require.Equal(t, []string{"_lab._tcp", "_lab._udp"}, listedTypes(facts))
	facts[0].Value = "_ipp._tcp"
	facts[1].Value = "bad"
	require.Empty(t, listedTypes(facts))
}
