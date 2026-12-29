package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
	"github.com/anstrom/scanorama/internal/structured"
)

// HostProducts keeps an operator's answer separate from current inventory.
// Structured replies are internal inputs only. Host summaries expose the source ID.
type HostProducts struct {
	PlatformCertificates []devicetype.PlatformCertificate `json:"-"`
	CertIssuers          []string                         `json:"-"`
	// CertDNSNames are the names of the host's current certificates that DNS
	// resolves to it. Names of other stored certificates may name the host, but
	// do not identify its product.
	CertDNSNames []string `json:"-"`
	MDNSName     string   `json:"-"` // The eligible one (see evidenceAt.eligible).
	OSFamily     string   `json:"-"` // The eligible detected one, also if the operator's differs.
	Declined     bool     // The operator answered none or unknown.
	ConfirmedID  string
	Model        string
	Current      []productcatalog.Product
	Structured   []structured.Reply `json:"-"`
}

// HostProducts reads one page at a consistent point in time. Unlike Host it
// takes no host locks, publishes no runs and does not reconcile findings.
func (r *IdentityRepository) HostProducts(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]HostProducts, error) {
	return r.hostProducts(ctx, ids, identity.DefaultCatalog)
}

func (r *IdentityRepository) hostProducts(ctx context.Context, ids []uuid.UUID,
	loadCatalog func() (*identity.Catalog, error),
) (map[uuid.UUID]HostProducts, error) {
	out := make(map[uuid.UUID]HostProducts, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	tx, err := r.database.beginSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin host product read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	decisions, pins, bases, err := readProductAnswers(ctx, tx, ids, out)
	if err != nil {
		return nil, fmt.Errorf("read host product answers: %w", err)
	}
	window := newEvidenceWindow(time.Now(), r.Policy)
	rows, err := tx.QueryContext(ctx, hostProductHistory, pq.Array(ids),
		window.since, window.until, pq.Array(bases))
	if err != nil {
		return nil, fmt.Errorf("read product history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	project := func(catalog *identity.Catalog, host uuid.UUID, history []identity.Record) {
		report := IdentityReport{History: history, Decisions: decisions[host]}
		report.recognize(catalog)
		report.project(catalog, host, pins[host], window.until, r.Policy)
		item := out[host]
		item.Current = acceptedProducts(report.Current, catalog)
		out[host] = item
	}
	if rows.Next() {
		catalog, loadErr := loadCatalog()
		if loadErr != nil {
			return nil, loadErr
		}
		err = readHostHistories(rows, catalog.Revision(), func(host uuid.UUID, history []identity.Record) {
			project(catalog, host, history)
			delete(pins, host)
		})
	} else {
		err = rows.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("read host product observations: %w", err)
	}
	// A pinned OS needs no observation.
	if len(pins) > 0 {
		catalog, loadErr := loadCatalog()
		if loadErr != nil {
			return nil, loadErr
		}
		for host := range pins {
			project(catalog, host, nil)
		}
	}
	observations, err := currentPluginObservations(ctx, tx, ids, window)
	if err != nil {
		return nil, err
	}
	for id, batch := range observations {
		item := out[id]
		item.Structured = structuredReplies(batch)
		out[id] = item
	}
	if err := readCertificateEvidence(ctx, tx, ids, window, out); err != nil {
		return nil, fmt.Errorf("read certificate evidence: %w", err)
	}
	if err := readHostValues(ctx, tx, ids, window, out); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// readHostValues adds what hosts told about themselves without a port.
func readHostValues(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]HostProducts,
) error {
	err := readMDNSNames(ctx, q, ids, window, func(id uuid.UUID, name string, _ time.Time) {
		item := out[id]
		item.MDNSName = name
		out[id] = item
	})
	if err != nil {
		return err
	}
	return readOSFamilies(ctx, q, ids, window, out)
}

var currentOSFamiliesSQL = `SELECT hosts.id, os.family FROM hosts ` + currentOS + `
	WHERE hosts.id = ANY($1::uuid[]) AND os.family <> ''`

func readOSFamilies(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]HostProducts,
) error {
	rows, err := q.QueryContext(ctx, currentOSFamiliesSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read detected os families", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var family string
		if err := rows.Scan(&id, &family); err != nil {
			return fmt.Errorf("scan detected os family: %w", err)
		}
		item := out[id]
		item.OSFamily = family
		out[id] = item
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate detected os families: %w", err)
	}
	return nil
}

var currentMDNSNamesSQL = `SELECT hosts.id, mdns.name, mdns.observed_at FROM hosts ` + currentMDNSName + `
	WHERE hosts.id = ANY($1::uuid[]) AND mdns.name IS NOT NULL`

// readMDNSNames calls emit for every host with an eligible mDNS name.
func readMDNSNames(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	emit func(host uuid.UUID, name string, observedAt time.Time),
) error {
	rows, err := q.QueryContext(ctx, currentMDNSNamesSQL, pq.Array(ids), window.since, window.until)
	if err != nil {
		return sanitizeDBError("read mDNS names", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id uuid.UUID
		var name string
		var observedAt time.Time
		if err := rows.Scan(&id, &name, &observedAt); err != nil {
			return fmt.Errorf("scan mDNS name: %w", err)
		}
		emit(id, name, observedAt.UTC())
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate mDNS names: %w", err)
	}
	return nil
}

// readHostHistories starts with rows positioned on the first history row.
func readHostHistories(rows *sql.Rows, revision string, emit func(uuid.UUID, []identity.Record)) error {
	var host uuid.UUID
	var history []identity.Record
	for more := true; more; more = rows.Next() {
		id, record, closed, err := readProductRecord(rows)
		if err != nil {
			return err
		}
		if id != host {
			if len(history) > 0 {
				emit(host, history)
				history = nil
			}
			host = id
		}
		// A late open report may have arrived after its listener closed,
		// before materialize_identity_closures has run. Cover all routes.
		if closed.Valid && (len(history) == 0 || history[len(history)-1].Observation.ID != record.Observation.ID) {
			subject := record.Observation.Subject
			subject.VirtualHost = ""
			history = append(history, identity.Record{Revision: revision, Observation: identity.Observation{
				Subject: subject, State: "closed", ObservedAt: closed.Time,
			}})
		}
		history = append(history, record)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(history) > 0 {
		emit(host, history)
	}
	return nil
}

// An identity decision follows its subject even when its original observation
// expires. Retain those bases alongside the bounded freshness window.
func readProductAnswers(ctx context.Context, tx *sql.Tx, ids []uuid.UUID, out map[uuid.UUID]HostProducts) (
	decisions map[uuid.UUID][]identity.Decision, pins map[uuid.UUID]shownOS, bases []string, err error,
) {
	rows, err := tx.QueryContext(ctx, `
		SELECT h.id, h.product_confirmation_id, h.product_confirmation_model, r.decisions,
		       h.product_confirmation_status, `+shownOSSQL+`
		FROM hosts h LEFT JOIN identity_reviews r ON h.id = r.host_id
		WHERE h.id = ANY($1)
		  AND (h.product_confirmation_status IS NOT NULL OR r.host_id IS NOT NULL OR `+osPinnedSQL+`)`,
		pq.Array(ids))
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	decisions, pins = make(map[uuid.UUID][]identity.Decision), make(map[uuid.UUID]shownOS)
	for rows.Next() {
		var id uuid.UUID
		var product, model, status sql.NullString
		var raw []byte
		var pin shownOS
		if err := rows.Scan(append([]any{&id, &product, &model, &raw, &status}, pin.fields()...)...); err != nil {
			return nil, nil, nil, err
		}
		if pin.set {
			pins[id] = pin
		}
		if status.Valid {
			out[id] = HostProducts{
				ConfirmedID: product.String, Model: model.String, Declined: status.String != ProductConfirmed,
			}
		}
		if raw == nil {
			continue
		}
		var review []identity.Decision
		if err := json.Unmarshal(raw, &review); err != nil {
			return nil, nil, nil, err
		}
		for i := range review {
			d := &review[i]
			if d.Field == "identity" {
				decisions[id] = append(decisions[id], *d)
				bases = append(bases, d.BasisObservation)
			}
		}
	}
	return decisions, pins, bases, rows.Err()
}

// The legacy projection has closure times but no periods. For a report
// whose period we know, check ownership and the listener. A pending MAC
// dispute does not close a port. Project applies its own age limit. A virtual host's
// own closure applies to that route alone and never changes address_ports.
const productPortStatus = `CASE WHEN o.state = 'open' AND o.period IS NOT NULL THEN
	EXISTS (SELECT FROM hosts
		JOIN address_periods held ON held.ip_address = hosts.ip_address
		LEFT JOIN address_ports p ON p.ip_address = held.ip_address AND p.period = held.period
			AND p.port = o.port AND p.transport = o.transport
		WHERE hosts.id = o.host_id AND NOT hosts.ip_vacated AND hosts.ip_address = o.address
		AND held.period = o.period AND (p.closed_at >= o.observed_at) IS NOT TRUE
		AND (hosts.is_vip OR (hosts.mac_address <> o.observed_mac) IS NOT TRUE))
	AND (o.virtual_host = '' OR NOT EXISTS (
		SELECT FROM identity_observations v
		WHERE v.host_id = o.host_id AND v.address = o.address AND v.period = o.period
		AND v.port = o.port AND v.transport = o.transport AND v.virtual_host = o.virtual_host
		AND v.state = 'closed' AND v.observed_at >= o.observed_at))
	END`

// Stream one host at a time in publication order, including prior revisions
// so an empty replacement run can retract an earlier identification.
const hostProductHistory = `
	SELECT o.host_id, o.id, host(o.address), o.port, o.transport, o.virtual_host, o.state,
	       o.observed_at, o.source, o.evidence, coalesce(r.revision,''), coalesce(r.claims,'[]'), c.observed_at,
	       ` + productPortStatus + `
	FROM identity_observations o
	LEFT JOIN identity_runs r ON o.id = r.observation_id
	LEFT JOIN identity_port_closures c ON o.state = 'open' AND o.host_id = c.host_id AND o.address = c.address
	     AND o.port = c.port AND o.transport = c.transport AND c.observed_at >= o.observed_at
	WHERE o.host_id = ANY($1) AND o.state <> 'collected'
	  AND ((o.observed_at > $2 AND o.observed_at <= $3) OR o.id = ANY($4))
	ORDER BY o.host_id, o.observed_at, o.id, r.published`

func readProductRecord(rows *sql.Rows) (uuid.UUID, identity.Record, sql.NullTime, error) {
	var id uuid.UUID
	var record identity.Record
	var closed sql.NullTime
	var evidence, claims []byte
	o := &record.Observation
	err := rows.Scan(&id, &o.ID, &o.Subject.Address, &o.Subject.Port, &o.Subject.Transport, &o.Subject.VirtualHost,
		&o.State, &o.ObservedAt, &o.Source, &evidence, &record.Revision, &claims, &closed, &record.PortCurrent)
	o.Subject.HostID, o.Subject.Scope = id.String(), identityScope
	if err == nil {
		err = json.Unmarshal(evidence, &o.Evidence)
	}
	if err == nil {
		err = json.Unmarshal(claims, &record.Claims)
	}
	return id, record, closed, err
}

func acceptedProducts(current []identity.Current, catalog *identity.Catalog) []productcatalog.Product {
	seen := make(map[string]bool)
	out := make([]productcatalog.Product, 0)
	for i := range current {
		claim := &current[i]
		if claim.State != "accepted" || seen[claim.Product] {
			continue
		}
		if p, ok := catalog.Product(claim.Product); ok {
			out = append(out, p)
			seen[p.ID] = true
		}
	}
	return out
}

// VIPs can expose platform services but do not inherit issuer brands.
func readCertificateEvidence(ctx context.Context, tx *sql.Tx, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]HostProducts) error {
	return readCurrentCertificates(ctx, tx, ids, window, func(id uuid.UUID, vip bool, cert *CurrentCertificate) {
		item := out[id]
		item.PlatformCertificates = append(item.PlatformCertificates, devicetype.PlatformCertificate{
			Port: strconv.Itoa(cert.Port) + "/tcp", Subject: cert.SubjectCN, SANs: cert.SANs,
		})
		item.CertDNSNames = append(item.CertDNSNames, cert.DNSNames...)
		if !vip && cert.Issuer != "" && !slices.Contains(item.CertIssuers, cert.Issuer) {
			item.CertIssuers = append(item.CertIssuers, cert.Issuer)
		}
		out[id] = item
	})
}
