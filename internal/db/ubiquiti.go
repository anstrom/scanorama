package db

import (
	"encoding/json"

	"github.com/anstrom/scanorama/internal/ubnt"
)

// Load only discovery data written by the UDP probe. A subsequent confirmed
// closure retires it even when a later scan reports open|filtered.
const ubiquitiJoin = `
	LEFT JOIN port_banners ud
		ON ud.host_id = h.id AND ud.protocol = 'udp' AND ud.port = 10001
		AND ud.service = '` + ubnt.Service + `' AND NOT ud.service_guessed
		AND NOT h.ip_vacated AND NOT h.is_vip
		AND NOT EXISTS (
			SELECT 1 FROM identity_port_closures c
			WHERE c.host_id = h.id AND c.address = h.ip_address AND c.transport = 'udp'
			  AND c.port = 10001 AND c.observed_at >= ud.scanned_at
		)
`

const ubiquitiColumns = `ud.raw_banner, host(h.ip_address), COALESCE(h.mac_address::text, '')`

type ubiquitiObservation struct {
	raw     []byte
	ip, mac string
}

// Ignore malformed or stale observations without breaking the rest of the page.
func (o *ubiquitiObservation) device() ubnt.Device {
	var d ubnt.Device
	if len(o.raw) == 0 || json.Unmarshal(o.raw, &d) != nil || d.Address.String() != o.ip ||
		d.MAC == "" || (o.mac != "" && o.mac != d.MAC) {
		return ubnt.Device{}
	}
	return d
}
