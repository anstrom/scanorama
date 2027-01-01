package roon

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/enrichment/probe"
)

func TestTrigger(t *testing.T) {
	tcp := probe.Endpoint{Protocol: "tcp", Port: serverPort}
	udp := probe.Endpoint{Protocol: "udp", Port: discoveryPort}
	ports := []probe.Endpoint{tcp}
	due := map[string]time.Duration{source: refreshInterval}
	fresh := map[string]time.Duration{source: refreshInterval - time.Second}
	decisions := func(d probe.SoftwareDecision) map[probe.Endpoint][]probe.SoftwareDecision {
		return map[probe.Endpoint][]probe.SoftwareDecision{udp: {d}}
	}
	rejected := decisions(probe.SoftwareDecision{ProductID: productID, Rejected: true})
	old := map[string]time.Duration{source: refreshMaxAge + time.Second}
	p := Plugin()
	for _, tt := range []struct {
		name     string
		evidence probe.Evidence
		want     bool
	}{
		{"no evidence", probe.Evidence{}, false},
		{"stored open discovery port alone", probe.Evidence{Ports: []probe.Endpoint{udp}}, false},
		{"wrong transport", probe.Evidence{Ports: []probe.Endpoint{{Protocol: "udp", Port: serverPort}}}, false},
		{"open server port", probe.Evidence{Ports: ports}, true},
		{"local open", probe.Evidence{State: probe.Open}, true},
		{"local open or filtered", probe.Evidence{State: probe.OpenOrFiltered}, true},
		{"fresh reply", probe.Evidence{Ports: ports, ReplyAge: fresh}, false},
		{"fresh reply during a local scan", probe.Evidence{State: probe.Open, ReplyAge: fresh}, false},
		{"reply seven days old", probe.Evidence{ReplyAge: due}, true},
		{"old reply only", probe.Evidence{ReplyAge: old}, false},
		{"old reply and open server port", probe.Evidence{ReplyAge: old, Ports: ports}, true},
		{"old reply and local scan", probe.Evidence{ReplyAge: old, State: probe.OpenOrFiltered}, true},
		{"rejected", probe.Evidence{Ports: ports, ReplyAge: due, SoftwareDecisions: rejected}, false},
		{"local rejection", probe.Evidence{State: probe.OpenOrFiltered, SoftwareDecisions: rejected}, false},
		{"versionless choice", probe.Evidence{ReplyAge: due,
			SoftwareDecisions: decisions(probe.SoftwareDecision{ProductID: productID})}, true},
		{"choice with version", probe.Evidence{ReplyAge: due,
			SoftwareDecisions: decisions(probe.SoftwareDecision{ProductID: productID, HasVersion: true})}, false},
		{"other product chosen", probe.Evidence{ReplyAge: due,
			SoftwareDecisions: decisions(probe.SoftwareDecision{ProductID: "plex"})}, false},
		{"other product rejected", probe.Evidence{ReplyAge: due,
			SoftwareDecisions: decisions(probe.SoftwareDecision{ProductID: "plex", Rejected: true})}, true},
	} {
		t.Run(tt.name, func(t *testing.T) { assert.Equal(t, tt.want, p.Matches(tt.evidence)) })
	}
}
