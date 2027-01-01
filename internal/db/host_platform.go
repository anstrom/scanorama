package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/anstrom/scanorama/internal/devicetype"
	"github.com/anstrom/scanorama/internal/structured"
)

// HostPlatform contains current evidence for hardware form and service display.
type HostPlatform struct {
	PlatformCertificates  []devicetype.PlatformCertificate `json:"-"`
	CertIssuers           []string                         `json:"-"`
	UnrecognizedMDNSTypes []string                         `json:"-"`
	MDNSName              string                           `json:"-"` // The eligible one (see evidenceAt.eligible).
	DeviceName            DeviceReportedName               `json:"-"`
	Structured            []structured.Reply               `json:"-"`
}

// HostPlatform reads a page of current evidence in one snapshot.
func (r *IdentityRepository) HostPlatform(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]HostPlatform, error) {
	out := make(map[uuid.UUID]HostPlatform, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if v := r.database.inventory(ctx); v != nil {
		return r.readPlatform(ctx, v.tx.Tx, ids, out)
	}
	tx, err := r.database.beginSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin host platform read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	out, err = r.readPlatform(ctx, tx, ids, out)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

func (r *IdentityRepository) readPlatform(ctx context.Context, tx *sql.Tx, ids []uuid.UUID,
	out map[uuid.UUID]HostPlatform) (map[uuid.UUID]HostPlatform, error) {
	window := newEvidenceWindow(InventoryTime(ctx), r.Policy)
	observations, err := readObservations(ctx, tx, pq.Array(ids), window, currentPluginSQL, out)
	if err != nil {
		return nil, err
	}
	for id, batch := range observations {
		item := out[id]
		item.Structured = structuredReplies(batch)
		item.DeviceName = deviceReportedName(batch)
		out[id] = item
	}
	if err := readCertificateEvidence(ctx, tx, ids, window, out); err != nil {
		return nil, fmt.Errorf("read certificate evidence: %w", err)
	}
	if err := readHostValues(ctx, tx, ids, window, out); err != nil {
		return nil, err
	}
	return out, nil
}

// readHostValues adds what hosts told about themselves without a port.
func readHostValues(ctx context.Context, q rowsQueryer, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]HostPlatform,
) error {
	err := readMDNSNames(ctx, q, ids, window, func(id uuid.UUID, name string, _ time.Time) {
		item := out[id]
		item.MDNSName = name
		out[id] = item
	})
	return err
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

// VIPs can expose platform services but do not inherit issuer brands.
func readCertificateEvidence(ctx context.Context, tx *sql.Tx, ids []uuid.UUID, window evidenceWindow,
	out map[uuid.UUID]HostPlatform) error {
	return readCurrentCertificates(ctx, tx, ids, window, func(id uuid.UUID, vip bool, cert *CurrentCertificate) {
		item := out[id]
		item.PlatformCertificates = append(item.PlatformCertificates, devicetype.PlatformCertificate{
			Port: strconv.Itoa(cert.Port) + "/tcp", Subject: cert.SubjectCN, SANs: cert.SANs,
		})
		if !vip && cert.Issuer != "" && !slices.Contains(item.CertIssuers, cert.Issuer) {
			item.CertIssuers = append(item.CertIssuers, cert.Issuer)
		}
		out[id] = item
	})
}
