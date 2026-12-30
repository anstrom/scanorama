package handlers

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"os"

	"github.com/anstrom/scanorama/internal/db"
)

// exportTable binds the two wire formats to the same fallible row iterator.
type exportTable[T, J any] struct {
	rows   iter.Seq2[T, error]
	header []string
	csv    func(T) []string
	json   func(T) J
}

func exportPageRows[T any](page func(int) ([]T, int64, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for offset := 0; ; offset += exportPageSize {
			items, _, err := page(offset)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			for i := range items {
				if !yield(items[i], nil) {
					return
				}
			}
			if len(items) < exportPageSize {
				return
			}
		}
	}
}

// Finish the private spool before sending any status or data. A slow
// client must never pin a snapshot or an inventory-sized buffer.
func (table exportTable[T, J]) download(w http.ResponseWriter, r *http.Request, logger *slog.Logger,
	format string, create func(string, string) (*os.File, error)) {
	file, err := create("", "scanorama-export-*")
	if err == nil {
		// Unlink immediately where possible, including on a canceled request.
		unlinked := os.Remove(file.Name()) == nil
		defer func() {
			_ = file.Close()
			if !unlinked {
				_ = os.Remove(file.Name())
			}
		}()
		if format == exportFormatCSV {
			err = table.writeCSV(file)
		} else {
			err = table.writeJSON(file)
		}
		if err == nil {
			_, err = file.Seek(0, io.SeekStart)
		}
	}
	db.EndInventory(r.Context())
	if err == nil {
		err = r.Context().Err()
	}
	if err != nil {
		w.Header().Del("Content-Disposition")
		w.Header().Del("Content-Type")
		handleInternalError(w, r, logger, err, "export failed")
		return
	}
	if _, err := io.Copy(w, file); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (table exportTable[T, J]) writeCSV(w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(table.header); err != nil {
		return err
	}
	for row, err := range table.rows {
		if err != nil {
			return err
		}
		if err := cw.Write(table.csv(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func (table exportTable[T, J]) writeJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	if _, err := io.WriteString(w, "["); err != nil {
		return err
	}
	first := true
	for row, err := range table.rows {
		if err != nil {
			return err
		}
		if !first {
			if _, err := io.WriteString(w, ","); err != nil {
				return err
			}
		}
		first = false
		if err := enc.Encode(table.json(row)); err != nil {
			return err
		}
	}
	_, err := io.WriteString(w, "]")
	return err
}
