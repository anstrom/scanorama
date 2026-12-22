package products

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

const (
	// AdminCatalogDir is the default administrator-managed catalog directory.
	AdminCatalogDir = "/etc/scanorama/products.d"
	localDirName    = "products.d"
	stateName       = "catalog.json"
	lockName        = ".catalog.lock"
	privateDirMode  = 0o700
	privateFileMode = 0o600
	storeFormat     = 1
)

var errPrivateDirMode = errors.New("private catalog directory must be service-owned with mode 0700")
var errMissingRules = errors.New("catalog requires an explicit rules array")

type savedCatalog struct {
	Format     int          `json:"format"`
	Generation uint64       `json:"generation"`
	Rules      []LocalRule  `json:"rules"`
	Previous   *[]LocalRule `json:"previous,omitempty"`
}

type adminCatalog struct {
	Rules []LocalRule `json:"rules"`
}

func readAdmin(dir string) ([]byte, error) {
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(stateName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func decodeJSON(data []byte, target any) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("expected a catalog JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode catalog JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("expected one catalog JSON document")
	}
	return nil
}

func openPrivateRoot(dir string) (*os.Root, error) {
	if err := os.Mkdir(dir, privateDirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create private catalog directory: %w", err)
	}
	return openExistingPrivate(dir)
}

func openExistingPrivate(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect private catalog directory: %w", err)
	}
	if !info.IsDir() || info.Mode().Perm() != privateDirMode || !ownedByService(info) {
		return nil, errPrivateDirMode
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open private catalog directory: %w", err)
	}
	return root, nil
}

func ownedByService(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

func checkPrivateFile(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != privateFileMode || !ownedByService(info) {
		return fmt.Errorf("%s must be a service-owned regular file with mode 0600", name)
	}
	return nil
}

func readPrivate(root *os.Root) (savedCatalog, []byte, error) {
	state := savedCatalog{Format: storeFormat}
	if err := checkPrivateFile(root, stateName); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return state, nil, nil
		}
		return savedCatalog{}, nil, err
	}
	data, err := root.ReadFile(stateName)
	if err != nil {
		return savedCatalog{}, nil, err
	}
	state = savedCatalog{}
	if err := decodeJSON(data, &state); err != nil {
		return savedCatalog{}, data, err
	}
	if state.Format != storeFormat || state.Generation == 0 {
		return savedCatalog{}, data, fmt.Errorf("unsupported private catalog format or missing revision")
	}
	if state.Rules == nil {
		return savedCatalog{}, data, errMissingRules
	}
	return state, data, nil
}

func lockPrivate(root *os.Root) (*os.File, error) {
	file, err := root.OpenFile(lockName, os.O_CREATE|os.O_EXCL|os.O_RDWR, privateFileMode)
	if errors.Is(err, fs.ErrExist) {
		if err := checkPrivateFile(root, lockName); err != nil {
			return nil, err
		}
		file, err = root.OpenFile(lockName, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("open private catalog lock: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return nil, errors.Join(fmt.Errorf("lock private catalog: %w", err), file.Close())
	}
	return file, nil
}

// writePrivate returns the committed bytes even if syncing the directory fails.
func writePrivate(root *os.Root, state savedCatalog) ([]byte, error) {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode private catalog: %w", err)
	}
	name := ".catalog-" + rand.Text()
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return nil, fmt.Errorf("create private catalog temporary file: %w", err)
	}
	defer func() { _ = root.Remove(name) }()
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return nil, fmt.Errorf("persist temporary catalog: %w", err)
	}
	if err := root.Rename(name, stateName); err != nil {
		return nil, fmt.Errorf("activate private catalog: %w", err)
	}
	dir, err := root.Open(".")
	if err != nil {
		return data, fmt.Errorf("catalog committed but opening parent for sync failed: %w", err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return data, fmt.Errorf("catalog committed but parent sync failed: %w", err)
	}
	return data, nil
}
