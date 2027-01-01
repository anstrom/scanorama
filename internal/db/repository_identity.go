package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

var ErrInvalidIdentity = errors.New("invalid product identity change")

type IdentityRepository struct {
	database       *DB
	Policy         identity.Policy
	SupportCatalog func(context.Context) (SupportCatalog, error)
}

// SupportCatalog binds evidence rules and visibility to the same revision
// used for the host inventory. Private decisions stay out of public answers.
type SupportCatalog struct {
	Rules       ResolverRules
	Products    identity.ProductLookup
	Hidden      func(identity.OperatorDecision) bool
	Diagnostics []productcatalog.RuleDiagnostic
}

func (r *IdentityRepository) supportCatalog(ctx context.Context) (SupportCatalog, error) {
	if r.SupportCatalog != nil {
		return r.SupportCatalog(ctx)
	}
	catalog, err := identity.DefaultCatalog()
	if err != nil {
		return SupportCatalog{}, err
	}
	devices, err := identity.DefaultDeviceRecognition()
	return SupportCatalog{Rules: ResolverRules{Catalog: catalog, Devices: devices}, Products: catalog.ProductInfo}, err
}

func NewIdentityRepository(database *DB) *IdentityRepository {
	repo := &IdentityRepository{database: database}
	if database != nil {
		repo.Policy.ObservationMaxAge = database.observationMaxAge
	}
	return repo
}

// IdentityReport holds evidence and support history. Decisions and the current
// answer have their own scoped API and are never inferred from this history.
type IdentityReport struct {
	History  []identity.Observation `json:"history"`
	Findings []identity.Finding     `json:"findings"`
}

// Host optionally records a trusted import and returns the host's history.
func (r *IdentityRepository) Host(ctx context.Context, id uuid.UUID,
	observation *identity.Observation) (*IdentityReport, error) {
	return r.updateSupport(ctx, id, observation, true)
}

// Wait for prior writers before taking the snapshot. A writer can lock
// hosts while changing only observations or decisions, so taking the
// snapshot as part of the locking statement would miss its commit.
func (r *IdentityRepository) updateSupport(ctx context.Context, id uuid.UUID, observation *identity.Observation,
	history bool) (*IdentityReport, error) {
	read, err := r.supportRead(ctx, id, observation)
	if err != nil {
		return nil, err
	}
	// An application timestamp may lead the database clock slightly.
	if observation != nil && observation.ObservedAt.After(read.at) {
		read.at = observation.ObservedAt
	}
	report, version, err := read.supportReport(read.Context(ctx), id, history)
	read.Close()
	if err != nil {
		return nil, err
	}
	if version != nil {
		if err := r.saveCurrentFindings(ctx, id, *version, report); err != nil {
			return nil, err
		}
	}
	return report, nil
}

func (r *IdentityRepository) supportRead(ctx context.Context, id uuid.UUID, observation *identity.Observation) (
	*InventoryRead, error,
) {
	if read := r.database.inventory(ctx); read != nil {
		if observation != nil {
			return nil, ErrInvalidIdentity
		}
		return read, nil
	}
	if err := r.beforeSupport(ctx, id, observation); err != nil {
		return nil, err
	}
	if err := StartInventory(ctx); err != nil {
		return nil, err
	}
	if read := r.database.inventory(ctx); read != nil {
		return read, nil
	}
	// Periodic checks and direct repository callers own their read.
	read := r.PrepareInventory(time.Now)
	err := read.open(ctx)
	return read, err
}

func (r *IdentityRepository) beforeSupport(ctx context.Context, id uuid.UUID, observation *identity.Observation) error {
	if observation == nil {
		// Autocommit releases the lock before the read-only transaction.
		var exists int
		return r.database.QueryRowContext(ctx, "SELECT 1 FROM hosts WHERE id=$1 FOR NO KEY UPDATE", id).Scan(&exists)
	}
	tx, err := r.database.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer rollbackTx(tx)
	var address string
	var vacated bool
	err = tx.QueryRowContext(ctx, "SELECT host(ip_address), ip_vacated FROM hosts WHERE id=$1 FOR UPDATE", id).
		Scan(&address, &vacated)
	if err != nil {
		return err
	}
	if vacated {
		return ErrInvalidIdentity
	}
	if err := importObservation(ctx, tx, id, address, time.Now(), *observation); err != nil {
		return err
	}
	return tx.Commit()
}

// A version is compared only across the short lifetime of one evaluation.
// xmin identifies the findings row even if another writer restores its value.
type supportVersion struct {
	address, findings, decisions string
	vacated                      bool
	period                       int64
}

func readSupportVersion(ctx context.Context, tx *sql.Tx, id uuid.UUID) (supportVersion, error) {
	var v supportVersion
	err := tx.QueryRowContext(ctx, `SELECT host(h.ip_address), h.ip_vacated, COALESCE(p.period, 0),
		COALESCE(f.xmin::text, ''), ARRAY(SELECT decision_id FROM identity_live_decisions
			WHERE host_id = h.id ORDER BY decision_id)::text
		FROM hosts h LEFT JOIN address_periods p ON p.ip_address = h.ip_address
		LEFT JOIN identity_findings f ON f.host_id = h.id WHERE h.id = $1`, id).
		Scan(&v.address, &v.vacated, &v.period, &v.findings, &v.decisions)
	return v, err
}

// supportReport reads the schedule, current evidence and history together.
// The same code evaluates every periodic check, including decision-only hosts.
func (v *InventoryRead) supportReport(ctx context.Context, id uuid.UUID, history bool) (
	*IdentityReport, *supportVersion, error,
) {
	if err := v.loadCatalog(ctx); err != nil {
		return nil, nil, err
	}
	tx := v.tx.Tx
	page, err := v.repo.readResolverInputs(ctx, tx, []uuid.UUID{id}, v.at, v.catalog.Rules)
	if err != nil {
		return nil, nil, err
	}
	input := page.Hosts[id]
	if input == nil {
		return nil, nil, sql.ErrNoRows
	}
	result := &IdentityReport{}
	if err := result.loadFindings(ctx, tx, id); err != nil {
		return nil, nil, err
	}
	if history {
		if err := result.loadHistory(ctx, tx, id); err != nil {
			return nil, nil, err
		}
	}
	if v.catalog.Hidden != nil {
		input.Decisions = slices.DeleteFunc(input.Decisions, v.catalog.Hidden)
	}
	previous := result.Findings
	result.Findings = page.Resolver(v.catalog.Products).Findings(input, page.At, id.String(), previous)
	// Reconciliation appends events and never edits existing ones. Return
	// the fresh CheckedAt without rewriting the row for a clock tick alone.
	if slices.EqualFunc(previous, result.Findings, func(a, b identity.Finding) bool {
		return a.ID == b.ID && a.State == b.State && len(a.Events) == len(b.Events)
	}) {
		return result, nil, nil
	}
	version, err := readSupportVersion(ctx, tx, id)
	return result, &version, err
}

func (r *IdentityRepository) saveCurrentFindings(ctx context.Context, id uuid.UUID, seen supportVersion,
	report *IdentityReport) error {
	tx, err := r.database.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer rollbackTx(tx)
	var exists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM hosts WHERE id=$1 FOR NO KEY UPDATE", id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Read again *after* acquiring the lock. A lost race leaves the
	// response intact and the next evaluation will use the new inputs.
	current, err := readSupportVersion(ctx, tx, id)
	if err != nil || current != seen {
		return err
	}
	if err := report.saveFindings(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (v *IdentityReport) loadFindings(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	var data []byte
	err := tx.QueryRowContext(ctx, "SELECT findings FROM identity_findings WHERE host_id=$1", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &v.Findings)
}

func (v *IdentityReport) saveFindings(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	if len(v.Findings) == 0 {
		return nil
	}
	data, err := json.Marshal(v.Findings)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO identity_findings(host_id,findings) VALUES ($1,$2)
 ON CONFLICT(host_id) DO UPDATE SET findings=excluded.findings`, id, string(data))
	return err
}

func (v *IdentityReport) loadHistory(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,host(address),port,transport,virtual_host,
 state,observed_at,source,evidence
 FROM identity_observations WHERE host_id=$1 AND state <> 'collected' ORDER BY observed_at,id`, id)
	if err != nil {
		return err
	}
	defer closeRows(rows)
	v.History = make([]identity.Observation, 0)
	for rows.Next() {
		o := identity.Observation{Subject: identity.Subject{HostID: id.String(), Scope: identityScope}}
		var evidence []byte
		err = rows.Scan(&o.ID, &o.Subject.Address, &o.Subject.Port, &o.Subject.Transport, &o.Subject.VirtualHost,
			&o.State, &o.ObservedAt, &o.Source, &evidence)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(evidence, &o.Evidence); err != nil {
			return err
		}
		if o.Source == SourcePortScan {
			o.Evidence = slices.DeleteFunc(o.Evidence, func(item identity.Evidence) bool {
				return item.Signal == serviceSignal && identity.IgnoreNmapProduct(item.Name)
			})
		}
		if o.Evidence == nil {
			o.Evidence = []identity.Evidence{}
		}
		o.ObservedAt = o.ObservedAt.UTC()
		v.History = append(v.History, o)
	}
	return rows.Err()
}

func importObservation(ctx context.Context, tx *sql.Tx, id uuid.UUID, address string, now time.Time,
	o identity.Observation) error {
	o.ObservedAt = o.ObservedAt.UTC().Truncate(time.Microsecond)
	if o.Subject.Address != address || o.ObservedAt.After(now) || o.ObservedAt.IsZero() {
		return ErrInvalidIdentity
	}
	o.Source = identity.ImportSource
	if o.Evidence == nil {
		o.Evidence = make([]identity.Evidence, 0)
	}
	b, err := json.Marshal(o.Evidence)
	if err != nil {
		return err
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
		return err
	}
	_, err = tx.ExecContext(ctx, `SELECT record_port_state(
 ROW(address,NULL,observed_at,period)::evidence_origin, port, transport, state, NULL, id)
 FROM identity_observations WHERE id=$1 AND period IS NOT NULL`, observation)
	return err
}
