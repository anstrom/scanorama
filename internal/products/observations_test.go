package products

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTimeline(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	host := uuid.New()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first := Observation{
		ObservationRef: ObservationRef{
			ID: uuid.New(), HostID: host, ObservedAt: start, Scope: "office",
			Address: netip.MustParseAddr("192.0.2.5"), Transport: "tcp", Port: 443, PortState: "open",
			VirtualHost: "audio.example",
		},
		Signals: Signals{"http_server": {"WiiM Pro"}},
	}
	other := first
	other.ID, other.VirtualHost = uuid.New(), "storage.example"
	other.Signals = Signals{"os_text": {"Synology DiskStation"}}
	closed := first
	closed.ID, closed.ObservedAt = uuid.New(), start.Add(time.Hour)
	closed.PortState, closed.Signals, closed.VirtualHost = "closed", nil, ""
	moved := first
	moved.ID, moved.ObservedAt = uuid.New(), start.Add(2*time.Hour)
	moved.Address, moved.Port = netip.MustParseAddr("2001:db8::5"), 8443
	reused := first
	reused.ID, reused.ObservedAt, reused.HostID = uuid.New(), start.Add(3*time.Hour), uuid.New()
	reused.Signals = nil

	history, err := catalog.Timeline([]Observation{moved, reused, first, other, closed})
	require.NoError(t, err)
	require.Len(t, history, 5)
	require.Equal(t, "wiim-pro", history[0].ProductID)
	require.Equal(t, "synology-dsm", history[1].ProductID)
	require.Equal(t, closed.ObservationRef, history[2].ObservationRef)
	require.Empty(t, history[2].ProductID)
	require.Equal(t, moved.ObservationRef, history[3].ObservationRef)
	require.Equal(t, "wiim-pro", history[3].ProductID)
	require.Equal(t, reused.HostID, history[4].HostID)
	require.Empty(t, history[4].ProductID)
	require.Equal(t, catalog.RulesHash(), history[0].RulesHash)
	require.NotContains(t, first.Signals, "port")
}

func TestTimelineScope(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	host := Observation{ObservationRef: ObservationRef{
		ID: uuid.New(), HostID: uuid.New(), ObservedAt: time.Now(), Scope: "lab",
		Address: netip.MustParseAddr("192.0.2.7"),
	}, Signals: Signals{"os_text": {"Synology DiskStation"}}}
	history, err := catalog.Timeline([]Observation{host})
	require.NoError(t, err)
	require.Equal(t, "synology-dsm", history[0].ProductID)
	_, err = catalog.Timeline([]Observation{host, host})
	require.ErrorContains(t, err, "duplicate ID")
	for _, change := range []func(*Observation){
		func(o *Observation) { o.Scope = "" },
		func(o *Observation) { o.ObservedAt = time.Time{} },
		func(o *Observation) { o.Transport = "tcp" },
		func(o *Observation) { o.Port = 443 },
		func(o *Observation) { o.Signals = Signals{"port": {"443/tcp"}} },
		func(o *Observation) { o.Port, o.Transport, o.PortState = 443, "udp", "filtered" },
	} {
		bad := host
		change(&bad)
		_, err := catalog.Timeline([]Observation{bad})
		require.Error(t, err)
	}
}

func TestNetworkMap(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	// Stand-ins for two independently recognizable applications behind
	// one ingress. Their titles identify neither Kubernetes nor a node.
	for _, app := range []string{"radio", "photos"} {
		rule := privateProduct("local-"+app, app)
		catalog, err = catalog.WithDefinition("products/"+rule.ID+".yaml", []byte(rule.YAML))
		require.NoError(t, err)
	}
	host := func(ip string) Observation {
		return Observation{ObservationRef: ObservationRef{
			ID: uuid.New(), HostID: uuid.New(), Scope: "office",
			Address: netip.MustParseAddr(ip), ObservedAt: time.Now(),
		}}
	}
	endpoint := func(o Observation, name string, signals Signals) Observation {
		o.ID, o.Port, o.Transport, o.PortState = uuid.New(), 443, "tcp", "open"
		o.VirtualHost, o.Signals = name, signals
		return o
	}
	lookup := func(o Observation) AddressKey {
		return AddressKey{Scope: o.Scope, Address: o.Address, HostID: o.HostID}
	}
	speaker := host("192.0.2.10")
	guest := host("192.0.2.11")
	guest.Signals = Signals{"mac_vendor": {"VMware, Inc."}}
	ingress := host("192.0.2.12")
	reassigned := host("192.0.2.12")
	otherSite := ingress
	otherSite.ID, otherSite.Scope = uuid.New(), "home"
	network, err := catalog.MapNetwork([]Observation{
		guest, reassigned, otherSite,
		endpoint(speaker, "", Signals{"tls_product": {"WiiM Pro"}}),
		endpoint(ingress, "radio.example", Signals{"http_title": {"radio"}}),
		endpoint(ingress, "photos.example", Signals{"http_title": {"photos"}}),
	})
	require.NoError(t, err)
	require.Len(t, network, 5)
	require.Empty(t, network[lookup(guest)].Endpoints)
	require.Empty(t, network[lookup(guest)].Host[0].ProductID)
	require.Empty(t, network[lookup(reassigned)].Endpoints)
	require.Empty(t, network[lookup(otherSite)].Endpoints)
	listener := Endpoint{Transport: "tcp", Port: 443}
	require.Equal(t, "wiim-pro", network[lookup(speaker)].Endpoints[listener][0].ProductID)
	shared := network[lookup(ingress)]
	require.Empty(t, shared.Host)
	require.Len(t, shared.Endpoints, 2)
	for _, app := range []string{"radio", "photos"} {
		listener.VirtualHost = app + ".example"
		require.Equal(t, "local-"+app, shared.Endpoints[listener][0].ProductID)
	}
}

func TestGitLabApplicationServer(t *testing.T) {
	catalog, err := LoadEmbedded()
	require.NoError(t, err)
	rule := privateProduct("gitlab", "GitLab Demo")
	catalog, err = catalog.WithDefinition("products/gitlab.yaml", []byte(rule.YAML))
	require.NoError(t, err)
	key := AddressKey{Scope: "lab", Address: netip.MustParseAddr("192.0.2.20"), HostID: uuid.New()}
	ref := ObservationRef{
		ID: uuid.New(), HostID: key.HostID, Scope: key.Scope, Address: key.Address, ObservedAt: time.Now(),
	}
	host := Observation{ObservationRef: ref, Context: HostContext{
		Source: "operator", Form: "virtual-machine", Roles: []string{"application-server"},
	}}
	web := Observation{ObservationRef: ref, Signals: Signals{"http_title": {"GitLab Demo"}}}
	web.ID, web.Port, web.Transport, web.PortState = uuid.New(), 443, "tcp", "open"
	ssh := Observation{ObservationRef: ref, Signals: Signals{"service_banner": {"SSH-2.0-Example"}}}
	ssh.ID, ssh.Port, ssh.Transport, ssh.PortState = uuid.New(), 22, "tcp", "open"
	network, err := catalog.MapNetwork([]Observation{host, web, ssh})
	require.NoError(t, err)
	view := network[key]
	require.Len(t, view.Host, 1)
	host.Context.Roles[0] = "changed"
	require.Equal(t, "virtual-machine", view.Host[0].Context.Form)
	require.Equal(t, []string{"application-server"}, view.Host[0].Context.Roles)
	require.Equal(t, "gitlab", view.Endpoints[Endpoint{Transport: "tcp", Port: 443}][0].ProductID)
	require.Empty(t, view.Endpoints[Endpoint{Transport: "tcp", Port: 22}][0].ProductID)
	require.Empty(t, view.Host[0].ProductID)

	web.Context = host.Context
	_, err = catalog.MapNetwork([]Observation{web})
	require.ErrorContains(t, err, "host context")
}
