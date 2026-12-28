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
	Declined             bool                             // The operator answered none or unknown.
	ConfirmedID          string
	Model                string
	Current              []productcatalog.Product
	Structured           []structured.Reply `json:"-"`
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
	tx, err := r.database.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("begin host product read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	decisions, bases, err := readProductAnswers(ctx, tx, ids, out)
	if err != nil {
		return nil, fmt.Errorf("read host product answers: %w", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	rows, err := tx.QueryContext(ctx, hostProductHistory, pq.Array(ids),
		now.Add(-r.Policy.ObservationWindow()), now, pq.Array(bases))
	if err != nil {
		return nil, fmt.Errorf("read product history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		catalog, loadErr := loadCatalog()
		if loadErr != nil {
			return nil, loadErr
		}
		err = readHostHistories(rows, catalog.Revision(), func(host uuid.UUID, history []identity.Record) {
			report := IdentityReport{History: history}
			report.recognize(catalog)
			current := identity.Project(report.History, decisions[host], now, r.Policy)
			item := out[host]
			item.Current = acceptedProducts(current, catalog)
			out[host] = item
		})
	} else {
		err = rows.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("read host product observations: %w", err)
	}
	observations, err := r.currentPluginObservations(ctx, tx, ids, now)
	if err != nil {
		return nil, err
	}
	for id, batch := range observations {
		item := out[id]
		item.Structured = structuredReplies(batch)
		out[id] = item
	}
	if err := readCertificateEvidence(ctx, tx, ids, now.Add(-r.Policy.ObservationWindow()), now, out); err != nil {
		return nil, fmt.Errorf("read certificate issuers: %w", err)
	}
	return out, tx.Commit()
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
	decisions map[uuid.UUID][]identity.Decision, bases []string, err error,
) {
	rows, err := tx.QueryContext(ctx, `
		SELECT h.id, h.product_confirmation_id, h.product_confirmation_model, r.decisions,
		       h.product_confirmation_status
		FROM hosts h LEFT JOIN identity_reviews r ON h.id = r.host_id
		WHERE h.id = ANY($1) AND (h.product_confirmation_status IS NOT NULL OR r.host_id IS NOT NULL)`,
		pq.Array(ids))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	decisions = make(map[uuid.UUID][]identity.Decision)
	for rows.Next() {
		var id uuid.UUID
		var product, model, status sql.NullString
		var raw []byte
		if err := rows.Scan(&id, &product, &model, &raw, &status); err != nil {
			return nil, nil, err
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
			return nil, nil, err
		}
		for i := range review {
			d := &review[i]
			if d.Field == "identity" {
				decisions[id] = append(decisions[id], *d)
				bases = append(bases, d.BasisObservation)
			}
		}
	}
	return decisions, bases, rows.Err()
}

// Stream one host at a time in publication order, including prior revisions
// so an empty replacement run can retract an earlier identification.
const hostProductHistory = `
	SELECT o.host_id, o.id, host(o.address), o.port, o.transport, o.virtual_host, o.state,
	       o.observed_at, o.source, o.evidence, coalesce(r.revision,''), coalesce(r.claims,'[]'), c.observed_at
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
		&o.State, &o.ObservedAt, &o.Source, &evidence, &record.Revision, &claims, &closed)
	o.Subject.HostID, o.Subject.Scope = id.String(), "local"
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
// Ignore certificates preceding a host retirement or listener closure.
func readCertificateEvidence(ctx context.Context, tx *sql.Tx, ids []uuid.UUID, since, now time.Time,
	out map[uuid.UUID]HostProducts) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT cert.host_id, COALESCE(cert.issuer,''), cert.port,
 COALESCE(cert.subject_cn,''), cert.sans, hosts.is_vip
 FROM certificates cert JOIN hosts ON hosts.id=cert.host_id
 WHERE cert.host_id=ANY($1::uuid[]) AND cert.scanned_at > $2 AND cert.scanned_at <= $3
 AND NOT hosts.ip_vacated AND (`+noMACConflictSQL+`)
 AND NOT EXISTS (SELECT 1 FROM identity_observations o WHERE o.host_id=cert.host_id
 AND o.observed_at>=cert.scanned_at AND (o.state='retired' OR
 (o.state='closed' AND o.virtual_host='' AND o.transport='tcp' AND o.port=cert.port)))
 AND NOT EXISTS (SELECT 1 FROM identity_port_closures pc WHERE pc.host_id=cert.host_id
 AND pc.transport='tcp' AND pc.port=cert.port AND pc.observed_at>=cert.scanned_at)`, pq.Array(ids), since, now)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id uuid.UUID
		var issuer string
		var cert devicetype.PlatformCertificate
		var port int
		var vip bool
		if err := rows.Scan(&id, &issuer, &port, &cert.Subject, pq.Array(&cert.SANs), &vip); err != nil {
			return err
		}
		item := out[id]
		cert.Port = strconv.Itoa(port) + "/tcp"
		item.PlatformCertificates = append(item.PlatformCertificates, cert)
		if !vip && issuer != "" && !slices.Contains(item.CertIssuers, issuer) {
			item.CertIssuers = append(item.CertIssuers, issuer)
		}
		out[id] = item
	}
	return rows.Err()
}
