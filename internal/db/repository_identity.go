package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/lifecycle"
)

var ErrInvalidIdentity = errors.New("invalid product identity change")

type IdentityRepository struct {
	database *DB
	Policy   identity.Policy
}

func NewIdentityRepository(database *DB) *IdentityRepository {
	repo := &IdentityRepository{database: database}
	if database != nil {
		repo.Policy.ObservationMaxAge = database.observationMaxAge
	}
	return repo
}

type IdentityChange struct {
	Actor    string
	Manual   *identity.Evidence
	Decision *identity.Decision
	Import   *identity.Observation
}

// observes reports whether the change adds an observation.
func (c *IdentityChange) observes() bool { return c != nil && c.Decision == nil }

type IdentityReport struct {
	History   []identity.Record   `json:"history"`
	Decisions []identity.Decision `json:"decisions"`
	Current   []identity.Current  `json:"current"`
	Findings  []identity.Finding  `json:"findings"`
}

// Host serializes publication and operator actions for one host, including across
// API replicas. No provider call is made inside the transaction.
func (r *IdentityRepository) Host(ctx context.Context, id uuid.UUID, change *IdentityChange) (*IdentityReport, error) {
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return nil, err
	}
	tx, err := r.database.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var address string
	var vacated bool
	var pin shownOS
	// An observation needs the stronger lock of evidenceOwner. Taking it here
	// avoids a deadlock between the two.
	lock := " FOR NO KEY UPDATE"
	if change.observes() {
		lock = " FOR UPDATE"
	}
	err = tx.QueryRowContext(ctx, "SELECT host(ip_address), ip_vacated, "+shownOSSQL+
		" FROM hosts WHERE id=$1"+lock, id).
		Scan(append([]any{&address, &vacated}, pin.fields()...)...)
	if err != nil {
		return nil, err
	}
	// Read the active schedule after the host lock. A waiting maintenance run
	// must never replay an older schedule over newer operator findings.
	s, err := activeIdentitySnapshot(ctx, tx)
	if err != nil {
		return nil, err
	}
	result := &IdentityReport{Decisions: []identity.Decision{}, History: []identity.Record{}}
	if err := result.loadReviews(ctx, tx, id); err != nil {
		return nil, err
	}
	// PostgreSQL rounds timestamptz to microseconds. Use the same precision
	// for the observation and projection so a just-saved product cannot
	// appear to be in the future when we read it back.
	now := time.Now().UTC().Truncate(time.Microsecond)
	var manualID string
	if change.observes() {
		if vacated {
			return nil, ErrInvalidIdentity
		}
		manualID, err = change.observe(ctx, tx, id, address, now)
		if err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, "SELECT materialize_identity_closures($1)", id); err != nil {
		return nil, fmt.Errorf("load product listener closures: %w", err)
	}
	if err := result.loadHistory(ctx, tx, id, catalog); err != nil {
		return nil, err
	}
	if err := result.apply(change, manualID, now); err != nil {
		return nil, err
	}
	result.project(catalog, id, pin, now, r.Policy)
	result.evaluate(s, now, r.Policy)
	if err := result.saveReviews(ctx, tx, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func (v *IdentityReport) loadReviews(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	var decisions, findings []byte
	err := tx.QueryRowContext(ctx, "SELECT decisions,findings FROM identity_reviews WHERE host_id=$1", id).
		Scan(&decisions, &findings)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(decisions, &v.Decisions); err != nil {
		return err
	}
	return json.Unmarshal(findings, &v.Findings)
}

func (v *IdentityReport) saveReviews(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	if len(v.Findings) == 0 && len(v.Decisions) == 0 {
		return nil
	}
	decisions, err := json.Marshal(v.Decisions)
	if err != nil {
		return err
	}
	findings, err := json.Marshal(v.Findings)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO identity_reviews(host_id,decisions,findings) VALUES ($1,$2,$3)
 ON CONFLICT(host_id) DO UPDATE SET decisions=excluded.decisions,findings=excluded.findings`,
		id, string(decisions), string(findings))
	return err
}

func (v *IdentityReport) loadHistory(ctx context.Context, tx *sql.Tx, id uuid.UUID, catalog *identity.Catalog) error {
	rows, err := tx.QueryContext(ctx, `SELECT o.id,host(o.address),o.port,o.transport,o.virtual_host,o.state,
 o.observed_at,o.source,o.evidence,coalesce(r.revision,''),coalesce(r.claims,'[]'), `+productPortStatus+`
 FROM identity_observations o LEFT JOIN identity_runs r ON o.id=r.observation_id
 WHERE o.host_id=$1 AND o.state <> 'collected' ORDER BY o.observed_at,o.id,r.published`, id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var record identity.Record
		var evidence, claims []byte
		o := &record.Observation
		o.Subject = identity.Subject{HostID: id.String(), Scope: identityScope}
		err = rows.Scan(&o.ID, &o.Subject.Address, &o.Subject.Port, &o.Subject.Transport, &o.Subject.VirtualHost,
			&o.State, &o.ObservedAt, &o.Source, &evidence, &record.Revision, &claims, &record.PortCurrent)
		if err != nil {
			return err
		}
		// Use the same location as JSON-published timestamps on re-read.
		o.ObservedAt = o.ObservedAt.UTC()
		if err := json.Unmarshal(evidence, &o.Evidence); err != nil {
			return err
		}
		if o.Evidence == nil {
			o.Evidence = make([]identity.Evidence, 0)
		}
		if err := json.Unmarshal(claims, &record.Claims); err != nil {
			return err
		}
		v.History = append(v.History, record)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return v.publish(ctx, tx, catalog)
}

func (v *IdentityReport) publish(ctx context.Context, tx *sql.Tx, catalog *identity.Catalog) error {
	for _, i := range v.recognize(catalog) {
		run := &v.History[i]
		data, err := json.Marshal(run.Claims)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO identity_runs(observation_id,revision,claims) VALUES ($1,$2,$3)`,
			run.Observation.ID, run.Revision, string(data))
		if err != nil {
			return err
		}
	}
	return nil
}

// recognize projects missing runs in memory, preserving prior publications.
// Only the full identity report persists the returned new run indices.
func (v *IdentityReport) recognize(catalog *identity.Catalog) []int {
	var pending []int
	history := v.History
	v.History = make([]identity.Record, 0, len(history))
	for i := range history {
		r := &history[i]
		if r.Revision != "" {
			v.History = append(v.History, *r)
		}
		if r.Revision == catalog.Revision() || (i+1 < len(history) && history[i+1].Observation.ID == r.Observation.ID) {
			continue
		}
		run := identity.Record{Observation: r.Observation, Revision: catalog.Revision(), PortCurrent: r.PortCurrent,
			Claims: catalog.Recognize(r.Observation)}
		if run.Claims == nil {
			run.Claims = []identity.Claim{}
		}
		pending = append(pending, len(v.History))
		v.History = append(v.History, run)
	}
	return pending
}

func (c *IdentityChange) observe(ctx context.Context, tx *sql.Tx, id uuid.UUID,
	address string, now time.Time) (string, error) {
	var o identity.Observation
	switch {
	case c.Manual != nil:
		e := *c.Manual
		e.Signal = "manual"
		o = identity.Observation{Source: "operator", ObservedAt: now, Evidence: []identity.Evidence{e}}
	case c.Import != nil:
		o = *c.Import
		// Before anything compares it: PostgreSQL would round it, up as well.
		o.ObservedAt = o.ObservedAt.UTC().Truncate(time.Microsecond)
		if o.Subject.Address != address || o.ObservedAt.After(now) || o.ObservedAt.IsZero() {
			return "", ErrInvalidIdentity
		}
		o.Source = "inventory-import"
	default:
		return "", ErrInvalidIdentity
	}
	if o.Evidence == nil {
		o.Evidence = make([]identity.Evidence, 0)
	}
	b, err := json.Marshal(o.Evidence)
	if err != nil {
		return "", err
	}
	// It has no snapshot: only its time can tell the period of the address. One that
	// cannot be told, or is not the host's, stays in the history without a period.
	var observation string
	err = tx.QueryRowContext(ctx, `WITH held AS (
  SELECT (origin).period FROM evidence_owner($2,NULL,$3,$1,NULL)
 ) INSERT INTO identity_observations
 (host_id,address,observed_at,port,transport,virtual_host,state,source,evidence,period)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,(SELECT period FROM held)) RETURNING id`, id, address, o.ObservedAt,
		o.Subject.Port, o.Subject.Transport, o.Subject.VirtualHost, o.State, o.Source, string(b)).Scan(&observation)
	if err != nil || o.Subject.Port == 0 || o.Subject.VirtualHost != "" {
		return observation, err
	}
	_, err = tx.ExecContext(ctx, `SELECT record_port_state(
 ROW(address,NULL,observed_at,period)::evidence_origin, port, transport, state, NULL, id)
 FROM identity_observations WHERE id=$1 AND period IS NOT NULL`, observation)
	return observation, err
}

func (v *IdentityReport) apply(c *IdentityChange, manualID string, now time.Time) error {
	if c == nil || c.Import != nil {
		return nil
	}
	if c.Decision != nil {
		return v.decide(*c.Decision, c.Actor, now)
	}
	for i := range v.History {
		r := &v.History[i]
		if r.Observation.ID != manualID || len(r.Claims) != 1 {
			continue
		}
		claim := &r.Claims[0]
		d := identity.Decision{BasisObservation: manualID, Product: claim.Product, Component: claim.Component,
			Field: "identity", Verdict: "confirmed"}
		if err := v.replaceHostSelection(&d, c.Actor, now); err != nil {
			return err
		}
		if err := v.decide(d, c.Actor, now); err != nil {
			return err
		}
		if claim.Version != "" {
			const versionField = "version"
			d.Field, d.Value, d.Supersedes = versionField, claim.Version, ""
			return v.decide(d, c.Actor, now)
		}
		return nil
	}
	return ErrInvalidIdentity
}

// A manual selection supersedes the previous host selection in that
// exclusive slot. Never revoke a route decision or unrelated software.
func (v *IdentityReport) replaceHostSelection(next *identity.Decision, actor string, now time.Time) error {
	hosts := make(map[string]bool)
	for i := range v.History {
		o := &v.History[i].Observation
		hosts[o.ID] = o.Subject.Port == 0
	}
	seen := make(map[string]bool)
	for i := len(v.Decisions) - 1; i >= 0; i-- {
		d := v.Decisions[i]
		if !hosts[d.BasisObservation] || d.Field != next.Field || d.Component != next.Component || seen[d.Product] {
			continue
		}
		seen[d.Product] = true
		if d.Product == next.Product {
			next.Supersedes = d.ID
			continue
		}
		if d.Component != "" && d.Verdict == "confirmed" {
			d.Verdict, d.Supersedes = "revoked", d.ID
			if err := v.decide(d, actor, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *IdentityReport) decide(d identity.Decision, actor string, now time.Time) error {
	d.ID, d.Actor, d.DecidedAt = uuid.NewString(), actor, now
	if err := identity.ValidateDecision(v.History, v.Decisions, d); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidIdentity, err)
	}
	v.Decisions = append(v.Decisions, d)
	return nil
}

// project derives the current answers from the history, the decisions and the OS
// that an operator pinned.
func (v *IdentityReport) project(catalog *identity.Catalog, id uuid.UUID, pin shownOS, now time.Time,
	policy identity.Policy) {
	v.Current = identity.Project(v.History, v.Decisions, now, policy)
	if pin.set {
		v.Current = catalog.PinOS(v.Current, identity.Subject{HostID: id.String(), Scope: identityScope}, pin.OS)
	}
}

func (v *IdentityReport) evaluate(snapshot lifecycle.Snapshot, now time.Time, policy identity.Policy) {
	cache := make(map[lifecycle.Input]lifecycle.Result)
	for i := range v.Current {
		c := &v.Current[i]
		if c.State != "accepted" || c.Reason != "" {
			reason := c.Reason
			if reason == "" {
				reason = c.State
			}
			c.Assessment = lifecycle.Result{Product: c.Product, CheckedAt: now, Status: lifecycle.Unknown,
				Reason: reason}
			continue
		}
		in := lifecycle.Input{Product: c.Product, Version: c.Version, Build: c.Build, Edition: c.Edition,
			PackageSource: c.PackageSource}
		if _, ok := cache[in]; !ok {
			cache[in] = lifecycle.Evaluate(snapshot, in, now, policy.SnapshotMaxAge)
		}
		c.Assessment = cache[in]
	}
	v.Findings = identity.Reconcile(v.Findings, v.Current, now)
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
