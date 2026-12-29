package services

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
)

// benchmarkRules uses every limit: 500 entries with 10 rules, two of them
// regular expressions.
func benchmarkRules() []evidencerules.LocalRule {
	const rules = `
product: {kind: %[2]s, id: local-product-%[1]d, name: Product %[1]d, vendor: Vendor}
rules:
  - {signal: http_title, operator: regex, pattern: '(?i)^(acme|vendor) (web|admin) (panel|console) %[1]d$'}
  - {signal: hostname, operator: regex, pattern: '^(cam|nas|sensor)-?%[1]d-[0-9]+([.][a-z0-9-]+)*$'}
  - {signal: http_title, operator: exact, pattern: Product %[1]d}
  - {signal: http_title, operator: contains, pattern: Panel %[1]d}
  - {signal: hostname, operator: prefix, pattern: product%[1]d-}
  - {signal: service_banner, operator: contains, pattern: Product/%[1]d}
  - {signal: os_text, operator: prefix, pattern: Vendor OS %[1]d.}
  - {signal: port, operator: exact, pattern: 1%04[1]d/tcp}
  - {signal: mdns_service, operator: exact, pattern: _product%[1]d._tcp}
  - {signal: mac_vendor, operator: exact, pattern: Vendor %[1]d}
`
	entries := make([]evidencerules.LocalRule, 0, 500)
	for i := range cap(entries) {
		entries = append(entries, evidencerules.LocalRule{
			ID:   fmt.Sprintf("local-product-%d", i),
			YAML: fmt.Sprintf(rules, i, []string{"hardware", "os", "software"}[i%3]),
		})
	}
	return entries
}

// benchmarkInventory gives each host a name, an OS and four open ports.
func benchmarkInventory(hosts int) *sampleInventory {
	inventory := &sampleInventory{hosts: make(map[uuid.UUID]HostRuleEvidence)}
	for i := range hosts {
		observe := func(id string, port int, signals evidencerules.Signals) evidencerules.Observation {
			o := evidencerules.Observation{
				ID: id, Subject: identity.Subject{Scope: "local", Address: "192.0.2.1"},
				ObservedAt: sampleNow, Source: "bench",
				Signals: signals,
			}
			if port != 0 {
				o.Subject.Transport, o.Subject.Port = "tcp", port
			}
			return o
		}
		inventory.add(HostRuleEvidence{
			Names: []string{fmt.Sprintf("host-%d.example", i)},
			Observations: []evidencerules.Observation{
				observe("host", 0, evidencerules.Signals{
					evidencerules.SignalHostname:    {fmt.Sprintf("sensor-%d-1.example", i%700)},
					evidencerules.SignalOSText:      {fmt.Sprintf("Vendor OS %d.4", i%700)},
					evidencerules.SignalMACVendor:   {"Vendor"},
					evidencerules.SignalMDNSService: {"_http._tcp", "_ssh._tcp", "_printer._tcp"},
				}),
				observe("open", 8080, evidencerules.Signals{evidencerules.SignalPort: {"8080/tcp"}}),
				observe("ssh", 22, evidencerules.Signals{evidencerules.SignalServiceBanner: {"SSH-2.0-OpenSSH_9.6p1"}}),
				observe("web", 80, evidencerules.Signals{
					evidencerules.SignalHTTPTitle: {fmt.Sprintf("Product %d", i%700)},
				}),
				observe("tls", 443, evidencerules.Signals{evidencerules.SignalHTTPTitle: {"Vendor admin console 7"}}),
				observe("app", 8080, evidencerules.Signals{evidencerules.SignalServiceBanner: {"Product/12.2 ready"}}),
			},
		})
	}
	return inventory
}

func BenchmarkLocalRulePreview(b *testing.B) {
	store, err := evidencerules.OpenStore(b.TempDir(), "")
	require.NoError(b, err)
	rules := benchmarkRules()
	preview, err := store.Preview(store.Snapshot().Revision, rules)
	require.NoError(b, err)
	require.NoError(b, store.Save(preview))
	service := NewLocalRuleService(store, benchmarkInventory(5000))
	service.now = func() time.Time { return sampleNow }
	rules[0].YAML = strings.Replace(rules[0].YAML, "Product 0", "Product zero", 1)
	b.ReportAllocs()
	for b.Loop() {
		service.previews = localRulePreviews{}
		_, err := service.Preview(b.Context(), "bench", LocalRuleRequest{
			Revision: store.Snapshot().Revision, Action: LocalRuleUpsert, Rule: &rules[0],
		})
		require.NoError(b, err)
	}
}
