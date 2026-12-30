//go:build integration

package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/anstrom/scanorama/internal/db"
)

// A certificate stops identifying the host when its port closes, in the host list
// and detail alike. It stays listed, and counts again once it is read again.
func TestHostProductObsoleteCertificate(t *testing.T) {
	a := newHostProductAPI(t)
	const ip = "192.0.2.91"
	id := a.addHost(t, ip)
	a.exec(t, "UPDATE hosts SET device_type='printer' WHERE id=$1", id)
	path := "/hosts/" + id.String()
	observe := func() {
		t.Helper()
		name := "HPI123ABC"
		a.observeCertificate(t, ip, &db.Certificate{
			HostID: id, Port: 443, SubjectCN: &name, Issuer: &name,
		})
	}
	check := func(want string) {
		t.Helper()
		detail := a.requestProductJSON(t, http.MethodGet, path, nil)
		assert.Len(t, detail["certificates"], 1, "the certificate stays available for inspection")
		var expected []string
		if want != "" {
			expected = []string{want}
		}
		assert.ElementsMatch(t, expected, suggestionIDs(a.checkHardware(t, id)))
	}

	observe()
	check("hp-printers")
	a.addPort(t, id, "filtered", "", "", time.Now())
	check("hp-printers")
	a.addPort(t, id, "closed", "", "", time.Now())
	check("")
	a.addPort(t, id, "open", "", "", time.Now())
	check("")
	observe()
	check("hp-printers")
}
