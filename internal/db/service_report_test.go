package db

import (
	"testing"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReportProductKeysAndVersions(t *testing.T) {
	r := &PortRead{EvidenceEndpoint: EvidenceEndpoint{Address: "192.0.2.1", Transport: "tcp", Port: 80}}
	scope := identity.EndpointScope(identity.Endpoint{Address: r.Address, Transport: r.Transport, Port: r.Port})
	rows := make(reportRows)
	id := uuid.New()
	add := func(product *string, label, version string) {
		shown := &identity.Shown{Label: label, Target: &identity.ShownTarget{ProductID: product}}
		a := identity.SoftwareAnswer{Answer: identity.Answer{Scope: scope, Shown: shown, ProductID: product},
			Version: &version}
		key, name, v := shownServiceProduct(
			identity.Endpoint{Address: r.Address, Port: r.Port, Transport: r.Transport},
			[]identity.SoftwareAnswer{a}, nil,
		)
		rows.add(ReportGroup{Key: key, Name: name}, id, ReportEndpoint{Version: v})
	}
	first, second := "sample-one", "sample-two"
	add(&first, "Sample", "1.9")
	add(&first, "Sample", "1.11")
	add(&first, "Sample", "1.9")
	add(&second, "Sample", "1.10")
	add(nil, "Example", "")
	add(nil, "Example", "")
	f := ReportFilters{SortBy: ReportVersion, SortOrder: "desc"}
	g, _, err := rows.page(f, 0, 25)
	require.NoError(t, err)
	require.Len(t, g, 3)
	assert.Equal(t, []string{"1.11", "1.9"}, g[0].Versions)
	assert.Equal(t, 1, g[0].HostCount)
	assert.Equal(t, []string{"1.10"}, g[1].Versions)
	assert.Equal(t, []string{}, g[2].Versions)
	f.Search = "1.9"
	g, _, err = rows.page(f, 0, 25)
	require.NoError(t, err)
	assert.Len(t, g, 1)
}

func TestReportRedirectTarget(t *testing.T) {
	for target, want := range map[string]string{
		"":                          "",
		"/login":                    "",
		"http://192.0.2.1/login":    "",
		"http://192.0.2.1:80/login": "",
		"//192.0.2.1/login":         "",
		"https://192.0.2.1/":        "https://192.0.2.1/",
		"http://192.0.2.1:8080/":    "http://192.0.2.1:8080/",
		"//site.example/a":          "//site.example/a",
		"HTTPS://site.example/#top": "https://site.example/",
		"https://:443/path":         "",
		"javascript://site.example": "",
		"mailto:a@site.example":     "",
		"http://[::1":               "",
		"https://user:pass@site.example/a?token=hidden": "https://site.example/a",
	} {
		r := &PortRead{EvidenceEndpoint: EvidenceEndpoint{Address: "192.0.2.1", Port: 80}, HTTPRedirect: target}
		assert.Equal(t, want, reportRedirect(r), target)
	}
}
