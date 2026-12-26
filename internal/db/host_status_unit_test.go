// Package db contains unit tests for host status model changes.
package db

import (
	"context"
	"fmt"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestMarkGoneHosts_Unit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	runID := uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")

	t.Run("marks missing up hosts as gone", func(t *testing.T) {
		t.Parallel()
		db, mock := newMockDB(t)
		repo := NewHostRepository(db)

		// Arg order: $1=up, $2=gone, $3=cidr, $4=discovered IPs, $5=run ID, $6=excluded CIDRs, $7=min misses.
		mock.ExpectExec(`WITH updated AS`).
			WithArgs(
				HostStatusUp,
				HostStatusGone,
				"192.168.1.0/24",
				pq.Array([]string{"192.168.1.1", "192.168.1.2"}),
				runID,
				pq.Array([]string{}),
				1,
			).
			WillReturnResult(sqlmock.NewResult(0, 3))

		n, err := repo.MarkGoneHosts(ctx, "192.168.1.0/24", []string{"192.168.1.1", "192.168.1.2"}, nil, runID, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 3 {
			t.Errorf("got %d gone hosts, want 3", n)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
	})

	t.Run("also increments timeout_count for already-gone hosts", func(t *testing.T) {
		t.Parallel()
		db, mock := newMockDB(t)
		repo := NewHostRepository(db)

		// With an empty discovered list every host in the CIDR that is either
		// "up" or "gone" gets its timeout_count bumped. The result count
		// represents total rows touched (2 newly-gone + 5 already-gone = 7).
		mock.ExpectExec(`WITH updated AS`).
			WithArgs(
				HostStatusUp,
				HostStatusGone,
				"10.0.0.0/8",
				pq.Array([]string{}),
				runID,
				pq.Array([]string{}),
				1,
			).
			WillReturnResult(sqlmock.NewResult(0, 7))

		n, err := repo.MarkGoneHosts(ctx, "10.0.0.0/8", []string{}, nil, runID, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 7 {
			t.Errorf("got %d, want 7", n)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
	})

	t.Run("empty discovered list marks all up hosts gone", func(t *testing.T) {
		t.Parallel()
		db, mock := newMockDB(t)
		repo := NewHostRepository(db)

		mock.ExpectExec(`WITH updated AS`).
			WithArgs(
				HostStatusUp,
				HostStatusGone,
				"10.0.0.0/8",
				pq.Array([]string{}),
				runID,
				pq.Array([]string{}),
				1,
			).
			WillReturnResult(sqlmock.NewResult(0, 10))

		n, err := repo.MarkGoneHosts(ctx, "10.0.0.0/8", []string{}, nil, runID, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 10 {
			t.Errorf("got %d gone hosts, want 10", n)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
	})

	t.Run("zero rows affected returns 0 without error", func(t *testing.T) {
		t.Parallel()
		db, mock := newMockDB(t)
		repo := NewHostRepository(db)

		mock.ExpectExec(`WITH updated AS`).
			WithArgs(
				HostStatusUp,
				HostStatusGone,
				"172.16.0.0/12",
				pq.Array([]string{"172.16.0.1"}),
				runID,
				pq.Array([]string{}),
				1,
			).
			WillReturnResult(sqlmock.NewResult(0, 0))

		n, err := repo.MarkGoneHosts(ctx, "172.16.0.0/12", []string{"172.16.0.1"}, nil, runID, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 0 {
			t.Errorf("got %d, want 0", n)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
	})

	t.Run("leaves excluded hosts alone", func(t *testing.T) {
		t.Parallel()
		db, mock := newMockDB(t)
		repo := NewHostRepository(db)

		mock.ExpectExec(`AND NOT \(ip_address <<= ANY\(\$6::cidr\[\]\)\)`).
			WithArgs(
				HostStatusUp,
				HostStatusGone,
				"10.0.1.0/24",
				pq.Array([]string{"10.0.1.1"}),
				runID,
				pq.Array([]string{"10.0.1.250/32", "10.0.1.128/28"}),
				1,
			).
			WillReturnResult(sqlmock.NewResult(0, 1))

		n, err := repo.MarkGoneHosts(ctx, "10.0.1.0/24", []string{"10.0.1.1"},
			[]string{"10.0.1.250/32", "10.0.1.128/28"}, runID, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 1 {
			t.Errorf("got %d, want 1", n)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
	})

	t.Run("propagates database error", func(t *testing.T) {
		t.Parallel()
		db, mock := newMockDB(t)
		repo := NewHostRepository(db)

		mock.ExpectExec(`WITH updated AS`).
			WillReturnError(fmt.Errorf("connection reset"))

		_, err := repo.MarkGoneHosts(ctx, "192.168.0.0/16", []string{"192.168.0.1"}, nil, runID, 1)
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
	})
}
