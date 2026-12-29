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
	Rules    ResolverRules
	Products identity.ProductLookup
	Hidden   func(identity.OperatorDecision) bool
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

// Serialize changes to the findings of a host with imports, decisions and
// merges. Read the active schedule after the lock, even for periodic checks.
func (r *IdentityRepository) updateSupport(ctx context.Context, id uuid.UUID, observation *identity.Observation,
	history bool) (*IdentityReport, error) {
	catalog, err := r.supportCatalog(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := r.database.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	lock := " FOR NO KEY UPDATE"
	if observation != nil {
		lock = " FOR UPDATE"
	}
	var address string
	var vacated bool
	err = tx.QueryRowContext(ctx, "SELECT host(ip_address), ip_vacated FROM hosts WHERE id=$1"+lock, id).
		Scan(&address, &vacated)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if observation != nil {
		if vacated {
			return nil, ErrInvalidIdentity
		}
		if err := importObservation(ctx, tx, id, address, now, *observation); err != nil {
			return nil, err
		}
	}
	page, err := r.readResolverInputs(ctx, tx, []uuid.UUID{id}, now, catalog.Rules)
	if err != nil {
		return nil, err
	}
	result := &IdentityReport{}
	if err := result.loadFindings(ctx, tx, id); err != nil {
		return nil, err
	}
	input := page.Hosts[id]
	if catalog.Hidden != nil {
		input.Decisions = slices.DeleteFunc(input.Decisions, catalog.Hidden)
	}
	resolver := page.Resolver(catalog.Products)
	result.Findings = resolver.Findings(input, page.At, id.String(), result.Findings)
	if err := result.saveFindings(ctx, tx, id); err != nil {
		return nil, err
	}
	if history {
		if err := result.loadHistory(ctx, tx, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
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
	o.Source = "inventory-import"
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
