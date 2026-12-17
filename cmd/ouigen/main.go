// Command ouigen builds the embedded OUI snapshot (internal/oui/oui.tsv.gz)
// from a directory of IEEE registry CSVs, as installed by Debian's
// ieee-data package. Run it through `make oui IEEE_DATA_DIR=...`.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/anstrom/scanorama/internal/oui"
)

func main() {
	dir := flag.String("dir", "", "directory holding oui.csv, mam.csv, oui36.csv, iab.csv")
	out := flag.String("out", "internal/oui/oui.tsv.gz", "snapshot file to write")
	source := flag.String("source", "", "source description recorded in the header, e.g. 'ieee-data 20260625'")
	flag.Parse()
	if *dir == "" || *source == "" {
		fmt.Fprintln(os.Stderr, "usage: ouigen -dir DIR -source 'ieee-data VERSION' [-out FILE]")
		os.Exit(2)
	}
	if err := run(*dir, *out, *source); err != nil {
		fmt.Fprintln(os.Stderr, "ouigen:", err)
		os.Exit(1)
	}
}

func run(dir, out, source string) error {
	t, err := oui.LoadDir(dir)
	if err != nil {
		return fmt.Errorf("load %s: %w", dir, err)
	}
	f, err := os.Create(out) // #nosec G304 -- developer-supplied path
	if err != nil {
		return fmt.Errorf("create %s: %w", out, err)
	}
	if err := t.WriteSnapshot(f, source); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", out, err)
	}
	fmt.Printf("wrote %d entries to %s\n", t.Len(), out)
	return nil
}
