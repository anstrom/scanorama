package evidencerules

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	// AdministratorDir is the default directory of the administrator rules.
	AdministratorDir = "/etc/scanorama/products.d"

	// StoreFormat is the only file format that is read and written.
	StoreFormat = 3

	localDirName    = "products.d"
	stateName       = "rules.json"
	oldStateName    = "catalog.json" // written by the previous format, only ever detected
	lockName        = ".rules.lock"
	privateDirMode  = 0o700
	privateFileMode = 0o600

	maxFileBytes = 4 << 20
	maxRules     = 500
)

var (
	errSameDirectory  = errors.New("administrator and private rule directories must be distinct")
	errPrivateDirMode = errors.New("private rule directory must be service-owned with mode 0700")
	errMissingRules   = errors.New("the file requires an explicit rules array")
	errOldFile        = fmt.Errorf("the file uses the previous private rule format and was left unchanged. "+
		"None of its rules apply. The current format is %d", StoreFormat)
	errNewerFile  = errors.New("the file was written by a newer version of Scanorama")
	errFileSize   = errors.New("a rule file can have at most 4 MiB")
	errRuleCount  = fmt.Errorf("a revision can have at most %d rules", maxRules)
	errKeys       = errors.New("the file repeats a key, or has one that is not in lowercase")
	errBrokenLink = errors.New("the administrator rules are a link to a file or directory that is missing")
	errGeneration = errors.New("the generation in " + stateName + " cannot be raised; set a lower one")
	errNotRegular = errors.New("the rules must be in a regular file")
)

type savedRules struct {
	Format     int          `json:"format"`
	Generation uint64       `json:"generation"`
	Rules      []LocalRule  `json:"rules"`
	Previous   *[]LocalRule `json:"previous,omitempty"`
}

type administratorRules struct {
	Format int         `json:"format"`
	Rules  []LocalRule `json:"rules"`
}

// readAdministrator returns no data when there is no file. old reports a file of
// the previous format next to it. A link to nothing is an error, because the
// administrator meant to have rules.
func readAdministrator(dir string, private *os.Root) (data []byte, old bool, err error) {
	root, err := openAdministrator(dir, private)
	if root == nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()
	old = exists(root, oldStateName)
	if !exists(root, stateName) {
		return nil, old, nil
	}
	data, err = readBounded(root, stateName)
	if errors.Is(err, fs.ErrNotExist) {
		err = errBrokenLink
	}
	return data, old, err
}

func openAdministrator(dir string, private *os.Root) (*os.Root, error) {
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if _, missing := os.Lstat(dir); errors.Is(missing, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, errBrokenLink
	}
	if err != nil || private == nil {
		return root, err
	}
	if err := checkDirectories(root, private); err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return root, nil
}

// Compare the opened directories, including when an administrator path
// follows a symbolic link or another spelling of the private directory.
func checkDirectories(admin, private *os.Root) error {
	a, err := admin.Stat(".")
	if err != nil {
		return err
	}
	p, err := private.Stat(".")
	if err != nil {
		return err
	}
	if os.SameFile(a, p) {
		return errSameDirectory
	}
	return nil
}

// readBounded refuses anything but a regular file, or a link to one, before it
// is opened: opening a named pipe would wait for a writer.
func readBounded(root *os.Root, name string) ([]byte, error) {
	info, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, errFileSize
	}
	return data, nil
}

func decodeRules(data []byte, target any) error {
	var header struct {
		Format int `json:"format"`
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("expected a JSON object")
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return fmt.Errorf("decode rules: %w", err)
	}
	if header.Format < StoreFormat {
		return errOldFile
	}
	if header.Format > StoreFormat {
		return errNewerFile
	}
	if err := checkKeys(json.NewDecoder(bytes.NewReader(data))); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode rules: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected one JSON document")
	}
	return nil
}

// checkKeys refuses what encoding/json accepts without a word: it takes the last
// of two equal keys, and ignores the case of a key.
func checkKeys(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return nil
	}
	seen := make(map[string]bool)
	for decoder.More() {
		if token == json.Delim('{') {
			field, err := decoder.Token()
			if err != nil {
				return err
			}
			key, _ := field.(string)
			if seen[key] || strings.Trim(key, "abcdefghijklmnopqrstuvwxyz_") != "" {
				return errKeys
			}
			seen[key] = true
		}
		if err := checkKeys(decoder); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}

func openPrivateRoot(dir string) (*os.Root, error) {
	err := os.Mkdir(dir, privateDirMode)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create private rule directory: %w", err)
	}
	if err == nil {
		parent, err := os.Open(filepath.Dir(dir))
		if err != nil {
			return nil, fmt.Errorf("open work directory for sync: %w", err)
		}
		if err := errors.Join(parent.Sync(), parent.Close()); err != nil {
			return nil, fmt.Errorf("sync work directory: %w", err)
		}
	}
	return openExistingPrivate(dir)
}

func openExistingPrivate(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("inspect private rule directory: %w", err)
	}
	if !info.IsDir() || info.Mode().Perm() != privateDirMode || !ownedByService(info) {
		return nil, errPrivateDirMode
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open private rule directory: %w", err)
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

func readPrivate(root *os.Root) (savedRules, []byte, error) {
	state := savedRules{Format: StoreFormat}
	if root == nil {
		return state, nil, nil
	}
	if err := checkPrivateFile(root, stateName); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return savedRules{}, nil, err
		}
		return state, nil, nil
	}
	data, err := readBounded(root, stateName)
	if err != nil {
		return savedRules{}, nil, err
	}
	state = savedRules{}
	if err := decodeRules(data, &state); err != nil {
		return savedRules{}, data, err
	}
	if state.Generation == 0 {
		return savedRules{}, data, errors.New("missing generation")
	}
	lists := [][]LocalRule{state.Rules}
	if state.Previous != nil {
		lists = append(lists, *state.Previous)
	}
	for _, rules := range lists {
		if err := checkRuleList(rules); err != nil {
			return savedRules{}, data, err
		}
	}
	return state, data, nil
}

// lockPrivate opens an existing lock file for reading only, and refuses one that
// is a link to another file.
func lockPrivate(root *os.Root) (*os.File, error) {
	file, err := root.OpenFile(lockName, os.O_CREATE|os.O_EXCL|os.O_RDONLY, privateFileMode)
	if errors.Is(err, fs.ErrExist) {
		if err := checkPrivateFile(root, lockName); err != nil {
			return nil, err
		}
		file, err = root.Open(lockName)
	}
	if err != nil {
		return nil, fmt.Errorf("open private rule lock: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Nlink != 1 {
		return nil, errors.Join(errors.New(lockName+" must not be linked to another file"), file.Close())
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return nil, errors.Join(fmt.Errorf("lock private rules: %w", err), file.Close())
	}
	return file, nil
}

// writePrivate replaces the file in one step, so that readers and a crash only
// ever leave the old or the new one. The caller holds the lock. It returns the
// committed bytes even if syncing the directory fails.
func writePrivate(root *os.Root, state savedRules) ([]byte, error) {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode private rules: %w", err)
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("the private rules and their previous revision: %w", errFileSize)
	}
	name := ".rules-" + rand.Text()
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return nil, fmt.Errorf("create temporary private rules: %w", err)
	}
	defer func() { _ = root.Remove(name) }()
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return nil, fmt.Errorf("persist temporary private rules: %w", err)
	}
	if err := root.Rename(name, stateName); err != nil {
		return nil, fmt.Errorf("activate private rules: %w", err)
	}
	dir, err := root.Open(".")
	if err != nil {
		return data, fmt.Errorf("private rules committed but opening their directory for sync failed: %w", err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return data, fmt.Errorf("private rules committed but directory sync failed: %w", err)
	}
	return data, nil
}

func exists(root *os.Root, name string) bool {
	_, err := root.Lstat(name)
	return !errors.Is(err, fs.ErrNotExist)
}
