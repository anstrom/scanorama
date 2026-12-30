package api

import (
	"context"
	"net/http"
	"time"

	"github.com/anstrom/scanorama/internal/api/handlers"
	"github.com/anstrom/scanorama/internal/db"
)

// Only inventory reads opt in. Authentication runs before this handler,
// and the connection returns to the pool before the first response byte.
func (s *Server) inventory(next http.HandlerFunc) http.HandlerFunc {
	return s.deferredInventory(func(w http.ResponseWriter, r *http.Request) {
		if err := db.StartInventory(r.Context()); err != nil {
			handlers.InventoryError(w, r, s.logger, err)
			return
		}
		next(w, r)
	})
}

type inventoryWriter struct {
	http.ResponseWriter
	read *db.InventoryRead
}

// Unwrap preserves ResponseController support, including the extended
// write deadline for a filtered batch.
func (w inventoryWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w inventoryWriter) WriteHeader(status int) {
	w.read.Close()
	w.ResponseWriter.WriteHeader(status)
}

func (w inventoryWriter) Write(b []byte) (int, error) {
	w.read.Close()
	return w.ResponseWriter.Write(b)
}

// Edits and bulk actions have a read phase. Do not reserve a
// connection while reading the body, validating or performing the edit.
func (s *Server) deferredInventory(next http.HandlerFunc) http.HandlerFunc {
	if s.database == nil || s.database.DB == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		read := s.prepareInventory()
		defer read.Close()
		next(inventoryWriter{w, read}, r.WithContext(read.Context(r.Context())))
	}
}

// Give snapshot acquisition, paging, encoding and the download a single
// deadline. A server configured for a longer transfer keeps its budget.
func (s *Server) inventoryExport(next http.HandlerFunc) http.HandlerFunc {
	const minimum = 2 * time.Minute
	serve := s.inventory(next)
	return func(w http.ResponseWriter, r *http.Request) {
		deadline := time.Now().Add(max(minimum, s.config.API.WriteTimeout))
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		serve(w, r.WithContext(ctx))
	}
}
