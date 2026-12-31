package nmapexec

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestXMLByteReferences(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"hex", "M&#xc3;&#xa4;rk", "Märk"},
		{"decimal", "M&#195;&#164;rk", "Märk"},
		{"C1 byte", "&#xC3;&#x85;", "Å"},
		{"three and four bytes", "&#xe6;&#156;&#x88;&#240;&#x9f;&#153;&#130;", "月🙂"},
		{"invalid run", "&#xc3;&#xa4;&#xff;", "Ã¤ÿ"},
		{"Latin-1", "Caf&#233;", "Café"},
		{"literal Unicode", "MÃ\u00a0123 Â® Labs", "MÃ\u00a0123 Â® Labs"},
		{"mixed", "月&#xc3;&#xa4;β", "月äβ"},
		{"decode once", "M&#xc3;&#x83;&#xc2;&#xa0;123", "MÃ\u00a0123"},
		{"other references", "&#x2603;&#xc3;&#xa4;&#38;&#195;&#164;", "☃ä&ä"},
		{"escaped reference", "&amp;#xc3;&amp;#xa4;", "&#xc3;&#xa4;"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `<nmaprun><host><address vendor="` + tc.raw + `"/></host></nmaprun>`
			run, err := Parse([]byte(raw))
			require.NoError(t, err)
			assert.Equal(t, tc.want, run.Hosts[0].Addresses[0].Vendor)
			report, err := io.ReadAll(run.ToReader())
			require.NoError(t, err)
			assert.Equal(t, raw, string(report))
		})
	}
}

func TestScriptBytes(t *testing.T) {
	report := `<nmaprun><host><hostscript><script output="&#xff;&#xc3;&#xa4;">
		<elem><![CDATA[&#xc3;&#xa4;]]></elem>
		<elem>&#xc3;&#xa4;</elem>
	</script></hostscript></host></nmaprun>`
	run, err := Parse([]byte(report))
	require.NoError(t, err)
	script := run.Hosts[0].HostScripts[0]
	assert.Equal(t, "ÿÃ¤", script.Output)
	assert.Equal(t, "<![CDATA[&#xc3;&#xa4;]]>", strings.TrimSpace(script.Elements[0].Value))
	assert.Equal(t, "ä", script.Elements[1].Value)
}

func TestResultTextEncoding(t *testing.T) {
	report := []byte(`<nmaprun><host>
		<address addrtype="mac" vendor="M&#xc3;&#xa4;rk Labs"/>
		<os><osmatch name="Bl&#xc3;&#xa5; OS"><osclass vendor="M&#xc3;&#xa4;rk"
			osfamily="Bl&#xc3;&#xa5;" osgen="&#xce;&#xb2;" type="caf&#xc3;&#xa9;"/></osmatch></os>
		<ports><port><service hostname="bl&#xc3;&#xa5;" extrainfo="&#xe6;&#x9c;&#x88;"/></port></ports>
		<hostscript><script output="B&#xc3;&#xbc;ro">
			<table><table><elem key="note">Caf&#xc3;&#xa9;</elem></table></table>
		</script></hostscript></host></nmaprun>`)
	run, _, err := parseResult(t.Context(), report, nil, nil)
	require.NoError(t, err)
	h := run.Hosts[0]
	assert.Equal(t, "Märk Labs", h.Addresses[0].Vendor)
	assert.Equal(t, "Blå OS", h.OS.Matches[0].Name)
	c := h.OS.Matches[0].Classes[0]
	assert.Equal(t, "Märk", c.Vendor)
	assert.Equal(t, "Blå", c.Family)
	assert.Equal(t, "β", c.OSGeneration)
	assert.Equal(t, "café", c.Type)
	assert.Equal(t, "blå", h.Ports[0].Service.Hostname)
	assert.Equal(t, "月", h.Ports[0].Service.ExtraInfo)
	assert.Equal(t, "Büro", h.HostScripts[0].Output)
	assert.Equal(t, "Café", h.HostScripts[0].Tables[0].Tables[0].Elements[0].Value)
	raw, err := io.ReadAll(run.ToReader())
	require.NoError(t, err)
	assert.Equal(t, report, raw, "forward the original XML")
}

func TestParseRejectsInvalidXML(t *testing.T) {
	tests := map[string]string{
		"empty":      "",
		"cut off":    "<nmaprun><host>",
		"broken":     `<nmaprun scanner="a & b"/>`,
		"wrong root": "<html/>",
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			result, err := Parse([]byte(raw))
			require.ErrorContains(t, err, "parse nmap XML")
			require.Nil(t, result)
		})
	}
}
