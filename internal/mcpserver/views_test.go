package mcpserver

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
	"github.com/anstrom/scanorama/internal/devicetype"
)

// declaredEvidenceSources reads the EvidenceSource constants from the
// devicetype package, so a new one cannot be left out of the test below.
func declaredEvidenceSources(t *testing.T) []devicetype.EvidenceSource {
	t.Helper()
	files, err := filepath.Glob("../devicetype/*.go")
	require.NoError(t, err)
	var out []devicetype.EvidenceSource
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if typ, ok := spec.Type.(*ast.Ident); !ok || typ.Name != "EvidenceSource" {
				for _, id := range spec.Names {
					require.False(t, strings.HasPrefix(id.Name, "Evidence"), "declare %s as an EvidenceSource", id.Name)
				}
				return true
			}
			for _, v := range spec.Values {
				lit, ok := v.(*ast.BasicLit)
				require.True(t, ok, "an evidence source is a string literal")
				s, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				out = append(out, devicetype.EvidenceSource(s))
			}
			return true
		})
	}
	return out
}

// TestEvidenceView_EverySource decides for each evidence source whether its
// detail is plain. A new source fails here until it is added: it may be plain
// only if scanorama generates every part of its detail.
func TestEvidenceView_EverySource(t *testing.T) {
	plain := map[devicetype.EvidenceSource]bool{
		devicetype.EvidenceMACPrefix:    true, // normalized prefix from the built-in list
		devicetype.EvidenceVendor:       true,
		devicetype.EvidencePort:         true,
		devicetype.EvidencePortCategory: true,
		devicetype.EvidenceClosedPort:   true,
		devicetype.EvidenceStructured:   true, // reviewed source and rule IDs only
		devicetype.EvidenceNamePort:     true, // generated text and a validated port key
		devicetype.EvidenceOpenWrt:      true,
		devicetype.EvidenceCertIssuer:   true, // catalog name only

		devicetype.EvidenceOSGuess:        true, // only normalized families
		devicetype.EvidenceOSReport:       false,
		devicetype.EvidenceOSManual:       false,
		devicetype.EvidenceHardwareManual: false,
		devicetype.EvidenceHostname:       false,
		devicetype.EvidenceMDNS:           false,
		devicetype.EvidenceMDNSModel:      false,
		devicetype.EvidenceBanner:         false,
		devicetype.EvidenceSNMPDescr:      false,
		devicetype.EvidenceSNMPOID:        false,
		devicetype.EvidenceHTTPTitle:      false,
		devicetype.EvidenceManualReason:   false,
	}
	sources := declaredEvidenceSources(t)
	require.Len(t, sources, len(plain))
	for _, src := range sources {
		t.Run(string(src), func(t *testing.T) {
			wantPlain, ok := plain[src]
			require.True(t, ok, "decide whether %s is plain or untrusted", src)
			detail, cleaned := "a\nb\u200b", "a b"
			if src == devicetype.EvidenceOSGuess {
				detail, cleaned = "linux", "Linux"
			}
			got := evidenceView(handlers.DeviceTypeEvidenceResponse{
				Source: string(src), Detail: detail, Points: 5,
			})
			want := evidence{Source: string(src), Points: 5}
			if wantPlain {
				want.Detail = cleaned
			} else {
				want.Untrusted = &untrustedEvidence{Detail: cleaned}
			}
			assert.Equal(t, want, got)
		})
	}
}

func TestEvidenceView_UnknownSourceIsUntrusted(t *testing.T) {
	got := evidenceView(handlers.DeviceTypeEvidenceResponse{
		Source: "from_a_newer_server", Detail: strings.Repeat("a", maxUntrustedRunes+1), Points: 1,
	})
	assert.Empty(t, got.Detail)
	require.NotNil(t, got.Untrusted)
	assert.Equal(t, strings.Repeat("a", maxUntrustedRunes)+truncatedMark, got.Untrusted.Detail)
}

func TestPortLabel(t *testing.T) {
	assert.Equal(t, "22/tcp ssh x", portLabel(db.PortInfo{Port: 22, Protocol: "tcp", Service: "ssh\nx\u200b"}))
	assert.Equal(t, "22/tcp", portLabel(db.PortInfo{Port: 22, Protocol: "tcp", Service: "\u200b"}))
}

func TestErrorMessage_IsCleanedAndCapped(t *testing.T) {
	assert.Equal(t, "no host", errorMessage([]byte(`{"error":"Not Found","message":"no\nhost"}`)))
	assert.Equal(t, "Not Found", errorMessage([]byte(`{"error":"Not\tFound"}`)))
	long, capped := strings.Repeat("a", maxErrorRunes+1), strings.Repeat("a", maxErrorRunes)+truncatedMark
	for _, body := range []string{long, `{"message":"` + long + `"}`, `{"error":"` + long + `"}`} {
		assert.Equal(t, capped, errorMessage([]byte(body)))
	}
}

func TestDetail_LeavesOutEmptyVIPAndModel(t *testing.T) {
	blank, reason := " \u200b", "kept from before"
	for name, h := range map[string]*handlers.HostResponse{
		"nothing set":                   {},
		"blank values":                  {IsVIP: true, VIPReason: &blank, MDNSModel: &blank},
		"a reason on a host not marked": {VIPReason: &reason},
	} {
		b, err := json.Marshal(detail(h, nil))
		require.NoError(t, err)
		assert.NotContains(t, string(b), "vip_reason", name)
		assert.NotContains(t, string(b), "mdns_model", name)
		assert.Equal(t, h.IsVIP, strings.Contains(string(b), `"is_vip":true`), name)
		assert.Equal(t, h.IsVIP, strings.Contains(string(b), "is_vip"), name)
	}
}

func TestHardwareView(t *testing.T) {
	confidence := 55
	host := &handlers.HostResponse{
		Hardware: "physical", HardwareConfidence: &confidence, HardwareSource: "inferred",
		HardwareEvidence: []handlers.DeviceTypeEvidenceResponse{{Source: "hostname", Detail: "iPhone", Points: 55}},
	}
	d := detail(host, nil)
	assert.Equal(t, "physical", d.Hardware)
	assert.Equal(t, &confidence, d.HardwareConfidence)
	require.Len(t, d.HardwareEvidence, 1)
	assert.Empty(t, d.HardwareEvidence[0].Detail)
	require.NotNil(t, d.HardwareEvidence[0].Untrusted)
	assert.Equal(t, "iPhone", d.HardwareEvidence[0].Untrusted.Detail)
}

func TestDetailLinkedHostsAreUntrusted(t *testing.T) {
	h := &handlers.HostResponse{LinkedHosts: &[]handlers.HostLink{
		{ID: "peer", IPAddress: "198.51.100.2", DisplayName: "Lab\nconsole"},
	}}
	d := detail(h, nil)
	require.Len(t, d.Untrusted.LinkedHosts, 1)
	assert.Equal(t, "Lab console", d.Untrusted.LinkedHosts[0].DisplayName)
	assert.Equal(t, "Lab\nconsole", (*h.LinkedHosts)[0].DisplayName)
}
