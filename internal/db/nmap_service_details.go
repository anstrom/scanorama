package db

import (
	"slices"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const sourceNmapService = "nmap-service"

// This is a separate, sparse read so the regular service and OS projections
// do not have to sort CPE arrays or examine service history for other hosts.
var nmapServiceDetailsSQL = `
	UNION ALL (
	WITH detailed_hosts AS MATERIALIZED (
		SELECT host_id FROM port_scans WHERE host_id = ANY($1::uuid[])
			AND (service_os IS NOT NULL OR service_cpes IS NOT NULL)
		UNION
		SELECT host_id FROM retained_service_scans WHERE host_id = ANY($1::uuid[])
			AND (service_os IS NOT NULL OR service_cpes IS NOT NULL)
	), latest AS MATERIALIZED (
		SELECT DISTINCT ON (s.host_id,s.port,s.protocol) s.*
		FROM (` + scannedServiceFieldsSQL(
	" AND host_id IN (SELECT host_id FROM detailed_hosts)", ", service_os, service_cpes") + `) s
		JOIN hosts ON hosts.id = s.host_id
		JOIN address_periods held ON held.ip_address = hosts.ip_address
		WHERE ` + originAt("s.origin", "s.protocol", "s.port").inPeriod("held.period").eligible() + `
		ORDER BY s.host_id,s.port,s.protocol,(s.origin).observed_at DESC,s.id DESC
	)
	SELECT s.host_id,s.id,host((s.origin).address),s.port,s.protocol,''::text,'open'::text,
		'` + sourceNmapService + `',(s.origin).observed_at,
		jsonb_build_object('os',COALESCE(s.service_os,''),'cpes',s.service_cpes,
			'product',COALESCE(scan_name.parts[1],s.service_product,''),
			'version',COALESCE(scan_name.parts[2],s.service_version,''))
	FROM latest s
	` + splitScanProductSQL("s.service_product", "s.service_version") + `
	WHERE (s.service_os IS NOT NULL OR s.service_cpes IS NOT NULL)
		AND ` + nmapProductAllowedSQL("s.service_product", "$4") + `)`

type nmapServiceDetails struct {
	EvidenceEndpoint
	OS      string
	Product string
	Version string
	CPEs    []string
}

func (h *resolverHost) addNmapServiceDetails(catalog *identity.Catalog) {
	for i := range h.nmapDetails {
		h.addNmapServiceDetail(&h.nmapDetails[i], catalog)
	}
	h.nmapDetails = nil
}

func (h *resolverHost) addNmapServiceDetail(detail *nmapServiceDetails, catalog *identity.Catalog) {
	endpoint := identity.Endpoint{Address: detail.Address, Transport: detail.Transport, Port: detail.Port}
	add := func(kind productcatalog.Kind, target identity.Target, release identity.Release) {
		if target.ProductID == "" {
			return
		}
		report := identity.Report{Kind: kind, Target: target, Release: release, Endpoint: endpoint,
			Source: detail.Source, ObservedAt: detail.ObservedAt, Strength: identity.StrengthObserved,
			ListenerOS: kind == productcatalog.OS}
		if kind == productcatalog.OS {
			if h.Host.Floating || h.preferSSH(&report) {
				return
			}
		}
		h.add(&report)
	}

	target, release := catalog.NmapServiceOS(detail.OS)
	for _, cpe := range detail.CPEs {
		kind, product, version := catalog.NmapCPEProduct(cpe)
		switch kind {
		case productcatalog.OS:
			if product == target {
				switch {
				case release.Version == "" || version.Version == release.Version:
					target = identity.Target{} // the CPE already contains this statement
				case version.Version == "":
					continue // extra info supplies a more specific statement
				}
			}
			add(kind, product, version)
		case productcatalog.Software:
			if detail.Version == "" && version.Version != "" && detail.matchesSoftware(catalog, product.ProductID) {
				add(kind, product, version)
			}
		}
	}
	add(productcatalog.OS, target, release)
}

// The same distribution from two reads of one listener is one statement.
// Keep the fuller statement, preferring the direct SSH reply on equal detail.
func (h *resolverHost) preferSSH(scan *identity.Report) bool {
	i := slices.IndexFunc(h.Reports, func(r identity.Report) bool {
		return r.ListenerOS && r.Source == "ssh-banner" && r.Endpoint == scan.Endpoint && r.Target == scan.Target
	})
	if i < 0 {
		return false
	}
	version := h.Reports[i].Release.Version
	switch {
	case scan.Release.Version == "" || scan.Release.Version == version:
		return true
	case version == "":
		h.Reports = slices.Delete(h.Reports, i, i+1)
	}
	return false
}

func (d *nmapServiceDetails) matchesSoftware(catalog *identity.Catalog, product string) bool {
	if d.Product == "" {
		return true
	}
	claims := catalog.Recognize(identity.Observation{
		State:    PortStateOpen,
		Subject:  identity.Subject{Address: d.Address, Transport: d.Transport, Port: d.Port},
		Evidence: []identity.Evidence{{Signal: serviceSignal, Name: d.Product}},
	})
	return slices.ContainsFunc(claims, func(claim identity.Claim) bool { return claim.Product == product })
}
