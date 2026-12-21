package azuredns

import (
	"fmt"
	"net/netip"
	"strings"
)

// Record is one resource record, with a canonical owner name and TTL in seconds.
type Record struct {
	FQDN  string
	Type  string
	Value string
	TTL   uint32
}

// encoding/json matches field names case-insensitively, including the public
// API's ARecords and TTL and the private API's aRecords and ttl.
type recordSet struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Properties struct {
		TTL uint32 `json:"ttl"`
		A   []struct {
			Address string `json:"ipv4Address"`
		} `json:"aRecords"`
		AAAA []struct {
			Address string `json:"ipv6Address"`
		} `json:"aaaaRecords"`
		CNAME struct {
			Target string `json:"cname"`
		} `json:"cnameRecord"`
		TXT []struct {
			Value []string `json:"value"`
		} `json:"txtRecords"`
		SRV []struct {
			Priority uint16 `json:"priority"`
			Weight   uint16 `json:"weight"`
			Port     uint16 `json:"port"`
			Target   string `json:"target"`
		} `json:"srvRecords"`
		SOA struct {
			Serial *int64 `json:"serialNumber"`
		} `json:"soaRecord"`
	} `json:"properties"`
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(name), "."))
}

func (r *Result) appendSet(zone string, set *recordSet) {
	name := normalizeName(set.Name)
	if name == "" {
		return
	}
	fqdn := zone
	if name != "@" {
		fqdn = name + "." + zone
	}
	kind := strings.ToUpper(set.Type[strings.LastIndexByte(set.Type, '/')+1:])
	p := &set.Properties
	add := func(value string) {
		r.Records = append(r.Records, Record{FQDN: fqdn, Type: kind, Value: value, TTL: p.TTL})
	}

	switch kind {
	case "A":
		for _, a := range p.A {
			addAddress(a.Address, netip.Addr.Is4, add)
		}
	case "AAAA":
		for _, a := range p.AAAA {
			addAddress(a.Address, netip.Addr.Is6, add)
		}
	case "CNAME":
		if target := normalizeName(p.CNAME.Target); target != "" {
			add(target)
		}
	case "TXT":
		for _, txt := range p.TXT {
			add(strings.Join(txt.Value, ""))
		}
	case "SRV":
		for _, srv := range p.SRV {
			target := srvTarget(srv.Target)
			if target != "" {
				add(fmt.Sprintf("%d %d %d %s", srv.Priority, srv.Weight, srv.Port, target))
			}
		}
	case "SOA":
		r.Serial = p.SOA.Serial
	}
}

func srvTarget(name string) string {
	if name == "." {
		return "." // RFC 2782: the service is unavailable.
	}
	return normalizeName(name)
}

func addAddress(address string, matches func(netip.Addr) bool, add func(string)) {
	ip, err := netip.ParseAddr(address)
	if err == nil && matches(ip) && ip.Zone() == "" {
		add(ip.String())
	}
}
