// Command productcatalog validates descriptive catalogs and builds isolated
// metadata previews from local Recog checkouts. It never updates the live catalog.
package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	dirMode        = 0o700
	fileMode       = 0o600
	maxMemberBytes = 8 << 20
)

var gitRevision = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")

func main() {
	log.SetFlags(0)
	args := os.Args[1:]
	switch {
	case len(args) == 2 && args[0] == "validate":
		if err := validate(args[1]); err != nil {
			log.Fatal(err)
		}
	case len(args) == 2 && args[0] == "preview":
		if err := generate(os.Stdin, args[1]); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatal("usage: productcatalog validate DIR | productcatalog preview NEW_DIR < recog.tar")
	}
}

func validate(dir string) error {
	products, err := productcatalog.Load(os.DirFS(dir))
	if err != nil {
		return err
	}
	counts := make(map[productcatalog.Kind]int)
	for i := range products {
		counts[products[i].Kind]++
	}
	fmt.Printf("Validated %d products (%d hardware, %d os, %d software)\n",
		len(products), counts[productcatalog.Hardware], counts[productcatalog.OS], counts[productcatalog.Software])
	return nil
}

// Read git archive's commit ID and selected data files without unpacking paths.
func generate(archive io.Reader, out string) error {
	var revision string
	items := make(metadataIndex)
	notices := make(map[string][]byte)
	tr := tar.NewReader(archive)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			revision = h.PAXRecords["comment"]
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxMemberBytes {
			return fmt.Errorf("oversize archive member %s", h.Name)
		}
		switch h.Name {
		case "LICENSE", "COPYING":
			notices[h.Name], err = io.ReadAll(tr)
		default:
			if path.Dir(h.Name) == "xml" && path.Ext(h.Name) == ".xml" {
				err = items.readXML(tr)
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
	return finishPreview(items, notices, revision, out)
}

func finishPreview(items metadataIndex, notices map[string][]byte, revision, out string) error {
	if !gitRevision.MatchString(revision) {
		return errors.New("expected a git archive with a commit ID")
	}
	if len(notices["LICENSE"]) == 0 || len(notices["COPYING"]) == 0 || len(items) == 0 {
		return errors.New("expected Recog metadata and both copyright notices")
	}
	products, skipped := items.candidates(revision)
	if len(products) == 0 {
		return errors.New("no unambiguous product IDs")
	}
	if len(skipped) > 0 {
		notices["skipped.txt"] = []byte(strings.Join(skipped, "\n") + "\n")
	}
	if err := writePreview(out, products, notices); err != nil {
		return err
	}
	fmt.Printf("Recog %s: %d distinct identities, %d held for ID review\n", revision, len(items), len(skipped))
	return validate(filepath.Join(out, "catalog"))
}

func writePreview(out string, products []productcatalog.Product, notices map[string][]byte) error {
	// A fresh output directory prevents stale entries from contaminating a preview.
	if err := os.Mkdir(out, dirMode); err != nil {
		return err
	}
	root, err := os.OpenRoot(out)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	// Archive member names are never used as output paths.
	for _, name := range []string{"LICENSE", "COPYING", "skipped.txt"} {
		data, ok := notices[name]
		if !ok {
			continue
		}
		if err := root.WriteFile(name, data, fileMode); err != nil {
			return err
		}
	}
	for i := range products {
		p := &products[i]
		var data bytes.Buffer
		encoder := yaml.NewEncoder(&data)
		encoder.SetIndent(2)
		if err := encoder.Encode(p); err != nil {
			return err
		}
		if err := encoder.Close(); err != nil {
			return err
		}
		file := filepath.Join("catalog", p.Path())
		if err := root.MkdirAll(filepath.Dir(file), dirMode); err != nil {
			return err
		}
		if err := root.WriteFile(file, data.Bytes(), fileMode); err != nil {
			return err
		}
	}
	return nil
}
