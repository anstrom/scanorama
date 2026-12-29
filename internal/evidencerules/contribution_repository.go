package evidencerules

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
)

const (
	maxRepositoryEntries = 10000
	maxPathBytes         = 512
	maxPathDepth         = 32
	executable           = 0o111
	legacyCatalog        = "internal/products"
)

var (
	errOutsideDraft = errors.New("files outside the scoped catalog and bundled rule data changed")
	errLegacyDraft  = errors.New("internal/products changed; use internal/identity/assets/catalog " +
		"and internal/evidencerules for public contributions")
	errRepositoryLimit = errors.New("checkout exceeds 10000 files and directories")
	errEmptyDirectory  = errors.New("the checkout has an empty directory or a submodule")
	errPathLimit       = errors.New("checkout path exceeds 512 bytes or 32 levels")
)

// checkRepository compares every file outside the draft paths against the
// trusted checkout, including additions, removals and executable mode changes.
// Only the top-level Git metadata is ignored.
func checkRepository(trusted, candidate fs.FS) error {
	original, err := repositoryFiles(trusted)
	if err != nil {
		return err
	}
	proposed, err := repositoryFiles(candidate)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(proposed)) {
		before := original[name]
		delete(original, name)
		if draftDataPath(name) || sameRepositoryFile(trusted, candidate, name, before, proposed[name]) {
			continue
		}
		return outsideDraft(name)
	}
	for _, name := range slices.Sorted(maps.Keys(original)) {
		if !draftDataPath(name) {
			return outsideDraft(name)
		}
	}
	return nil
}

func outsideDraft(name string) error {
	if name == legacyCatalog || strings.HasPrefix(name, legacyCatalog+"/") {
		return errLegacyDraft
	}
	return errOutsideDraft
}

func draftDataPath(name string) bool {
	if path.Ext(name) != ".yaml" {
		return false
	}
	switch path.Dir(name) {
	case catalogRoot + "/hardware", catalogRoot + "/os", catalogRoot + "/software",
		packageRoot + "/rules", packageRoot + "/shared", packageRoot + "/fixtures/contributions":
		return true
	default:
		return false
	}
}

func repositoryFiles(repo fs.FS) (map[string]fs.FileInfo, error) {
	files := make(map[string]fs.FileInfo)
	emptyDirs := make(map[string]bool)
	count := 0
	err := fs.WalkDir(boundedCheckout{repo}, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return checkoutWalkError(err)
		}
		return visitCheckoutEntry(name, entry, files, emptyDirs, &count)
	})
	if err != nil {
		return nil, err
	}
	if len(emptyDirs) > 0 || len(files) == 0 {
		return nil, errEmptyDirectory
	}
	return files, nil
}

func checkoutWalkError(err error) error {
	if errors.Is(err, errRepositoryLimit) {
		return errRepositoryLimit
	}
	return errors.New("cannot read checkout")
}

func visitCheckoutEntry(
	name string, entry fs.DirEntry, files map[string]fs.FileInfo, emptyDirs map[string]bool, count *int,
) error {
	if !entry.IsDir() && !entry.Type().IsRegular() {
		return errors.New("checkouts must contain only regular files and directories (no symlinks)")
	}
	if name == ".git" {
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	}
	if err := checkPathLimits(name); err != nil {
		return err
	}
	*count++
	if *count > maxRepositoryEntries {
		return errRepositoryLimit
	}
	if entry.IsDir() {
		if name != "." {
			emptyDirs[name] = true
		}
		return nil
	}
	info, err := entry.Info()
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("cannot read regular checkout file")
	}
	files[name] = info
	markAncestorsNonEmpty(emptyDirs, name)
	return nil
}

func checkPathLimits(name string) error {
	if name == "." {
		return nil
	}
	if len(name) > maxPathBytes || strings.Count(name, "/")+1 > maxPathDepth {
		return errPathLimit
	}
	return nil
}

func markAncestorsNonEmpty(emptyDirs map[string]bool, name string) {
	for dir := path.Dir(name); dir != "." && dir != "/" && emptyDirs[dir]; dir = path.Dir(dir) {
		delete(emptyDirs, dir)
	}
}

type boundedCheckout struct{ fs.FS }

// ReadDir caps the allocation that WalkDir would otherwise make before
// visiting the first entry in a candidate directory.
func (repo boundedCheckout) ReadDir(name string) ([]fs.DirEntry, error) {
	file, err := repo.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	dir, ok := file.(fs.ReadDirFile)
	if !ok {
		return nil, fs.ErrInvalid
	}
	entries, err := dir.ReadDir(maxRepositoryEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxRepositoryEntries {
		return nil, errRepositoryLimit
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func sameRepositoryFile(trusted, candidate fs.FS, name string, before, after fs.FileInfo) bool {
	if before == nil || after.Size() != before.Size() ||
		after.Mode()&executable != before.Mode()&executable {
		return false
	}
	original, err := checkoutFileHash(trusted, name, before.Size())
	if err != nil {
		return false
	}
	proposed, err := checkoutFileHash(candidate, name, before.Size())
	return err == nil && proposed == original
}

func checkoutFileHash(repo fs.FS, name string, size int64) (string, error) {
	file, err := repo.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, size+1))
	if err != nil || n != size {
		return "", fs.ErrInvalid
	}
	return string(h.Sum(nil)), nil
}
