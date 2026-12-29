package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/evidencerules"
	"github.com/anstrom/scanorama/internal/identity"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

const (
	checkoutMode = 0o750
	fileMode     = 0o600
	oldData      = "internal/products/products/example.yaml"
	nearbyCode   = "internal/evidencerules/catalog.go"
	wiimPath     = "internal/identity/assets/catalog/hardware/wiim-pro.yaml"
	outsideErr   = "outside the scoped catalog"
	emptyDirErr  = "the checkout has an empty directory or a submodule"
	canonicalErr = "expected one new product at its canonical catalog path"
)

func TestValidateServiceDraft(t *testing.T) {
	baseline, patch := draftFixture(t)
	candidate := candidateWithDraft(t, baseline, patch)
	message, err := validate(baseline, candidate)
	require.NoError(t, err)
	require.Contains(t, message, "new example-labs-orbit-r9")
	require.Contains(t, message, "baseline fixtures unchanged")
}

func TestValidateRejectsUnsafeCheckouts(t *testing.T) {
	baseline, patch := draftFixture(t)
	for _, tc := range []struct {
		name string
		want string
		edit func(*testing.T, string)
	}{
		{"outside file", outsideErr, func(t *testing.T, repo string) {
			writeFile(t, repo, "unexpected.txt", "unexpected")
		}},
		{"same-size outside edit", outsideErr, func(t *testing.T, repo string) {
			writeFile(t, repo, nearbyCode, "package Xvidencerules")
		}},
		{"executable outside file", outsideErr, func(t *testing.T, repo string) {
			require.NoError(t, os.Chmod(filepath.Join(repo, nearbyCode), checkoutMode))
		}},
		{"code beside data", outsideErr, func(t *testing.T, repo string) {
			writeFile(t, repo, nearbyCode, "package changed")
		}},
		{"code in a data folder", outsideErr, func(t *testing.T, repo string) {
			writeFile(t, repo, "internal/evidencerules/rules/extra.go", "package changed")
		}},
		{"legacy catalog", "use internal/identity/assets/catalog", func(t *testing.T, repo string) {
			writeFile(t, repo, oldData, "changed")
		}},
		{"removed outside file", outsideErr, func(t *testing.T, repo string) {
			require.NoError(t, os.Remove(filepath.Join(repo, nearbyCode)))
		}},
		{"executable bit", "non-executable", func(t *testing.T, repo string) {
			require.NoError(t, os.Chmod(filepath.Join(repo, patch.Files[1].Path), checkoutMode))
		}},
		{"file symlink", "no symlinks", func(t *testing.T, repo string) {
			name := filepath.Join(repo, patch.Files[1].Path)
			require.NoError(t, os.Remove(name))
			require.NoError(t, os.Symlink(filepath.Join(baseline, nearbyCode), name))
		}},
		{"directory symlink", "no symlinks", func(t *testing.T, repo string) {
			dir := filepath.Dir(patch.Files[1].Path)
			name := filepath.Join(repo, dir)
			require.NoError(t, os.Rename(name, name+"-moved"))
			require.NoError(t, os.Symlink(filepath.Join(baseline, dir), name))
		}},
		{"oversized rule", "exceeds 64 KiB", func(t *testing.T, repo string) {
			const tooBig = 64<<10 + 1
			writeFile(t, repo, patch.Files[1].Path, strings.Repeat("x", tooBig))
		}},
		{"too many changes", "at most three data files", func(t *testing.T, repo string) {
			writeFile(t, repo, "internal/evidencerules/rules/fourth.yaml", "target: fourth\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := candidateWithDraft(t, baseline, patch)
			tc.edit(t, candidate)
			summary, err := validate(baseline, candidate)
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, summary)
			require.NotContains(t, err.Error(), candidate)
		})
	}
}

func TestValidateRejectsCatalogEdits(t *testing.T) {
	baseline, patch := draftFixture(t)
	product := patch.Files[0]
	for _, tc := range []struct {
		name string
		want string
		edit func(*testing.T, string)
	}{
		{"private label", "requires public", func(t *testing.T, repo string) {
			writeFile(t, repo, product.Path, strings.Replace(product.Content, "Orbit R9", "Private Orbit", 1))
		}},
		{"excluded name", "is excluded", func(t *testing.T, repo string) {
			writeFile(t, repo, product.Path, strings.Replace(product.Content, "Orbit R9", "AirPlay", 1))
		}},
		{"duplicate alias", "conflicting product ID, name, alias or relation", func(t *testing.T, repo string) {
			writeFile(t, repo, product.Path, product.Content+"aliases: [WiiM Pro]\n")
		}},
		{"removed product", "reviewed product wiim-pro was removed or moved", func(t *testing.T, repo string) {
			require.NoError(t, os.Remove(filepath.Join(repo, wiimPath)))
		}},
		{"renamed product", "reviewed product wiim-pro was renamed", func(t *testing.T, repo string) {
			data, err := os.ReadFile(filepath.Join(repo, wiimPath))
			require.NoError(t, err)
			writeFile(t, repo, wiimPath, strings.Replace(string(data), "name: WiiM Pro", "name: WiiM Pro Audio", 1))
		}},
		{
			"edited reviewed product",
			"public drafts cannot edit reviewed catalog entry wiim-pro",
			func(t *testing.T, repo string) {
				data, err := os.ReadFile(filepath.Join(repo, wiimPath))
				require.NoError(t, err)
				writeFile(t, repo, wiimPath, string(data)+"description: edited\n")
			},
		},
		{"catalog file at wrong path", canonicalErr, func(t *testing.T, repo string) {
			writeFile(t, repo, "internal/identity/assets/catalog/hardware/wrong-id.yaml", product.Content)
		}},
		{"two catalog files", canonicalErr, func(t *testing.T, repo string) {
			second := strings.NewReplacer("example-labs-orbit-r9", "example-labs-orbit-r10", "Orbit R9", "Orbit R10").
				Replace(product.Content)
			writeFile(t, repo, "internal/identity/assets/catalog/hardware/example-labs-orbit-r10.yaml", second)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := candidateWithDraft(t, baseline, patch)
			switch tc.name {
			case "renamed product", "edited reviewed product", "catalog file at wrong path":
				require.NoError(t, os.Remove(filepath.Join(candidate, product.Path)))
			case "two catalog files":
				require.NoError(t, os.Remove(filepath.Join(candidate, patch.Files[2].Path)))
			}
			tc.edit(t, candidate)
			summary, err := validate(baseline, candidate)
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, summary)
		})
	}
}

func TestValidateRejectsSymlinkCandidate(t *testing.T) {
	baseline, patch := draftFixture(t)
	candidate := candidateWithDraft(t, baseline, patch)
	link := filepath.Join(t.TempDir(), "candidate-link")
	require.NoError(t, os.Symlink(candidate, link))
	summary, err := validate(baseline, link)
	require.ErrorContains(t, err, "regular directory")
	require.Empty(t, summary)
}

func TestValidateAcceptsGitMetadata(t *testing.T) {
	baseline, patch := draftFixture(t)
	t.Run("git directory", func(t *testing.T) {
		candidate := candidateWithDraft(t, baseline, patch)
		writeFile(t, candidate, ".git/HEAD", "ref: refs/heads/candidate\n")
		summary, err := validate(baseline, candidate)
		require.NoError(t, err)
		require.Contains(t, summary, "new example-labs-orbit-r9")
	})
	t.Run("git file", func(t *testing.T) {
		candidate := candidateWithDraft(t, baseline, patch)
		writeFile(t, candidate, ".git", "gitdir: /tmp/worktree-meta\n")
		summary, err := validate(baseline, candidate)
		require.NoError(t, err)
		require.Contains(t, summary, "new example-labs-orbit-r9")
	})
}

func TestValidateAmendmentExtraFiles(t *testing.T) {
	baseline, _ := draftFixture(t)
	const httpPort = 80
	draft, err := evidencerules.DraftContribution(evidencerules.ContributionInput{
		Kind: productcatalog.Hardware, Vendor: "WiiM", Product: "WiiM Pro", ConfirmedPublicIdentity: true,
		Observations: []evidencerules.Observation{{
			ID: "page-a",
			Subject: identity.Subject{
				Scope: "local", HostID: "host-1", Address: "192.0.2.10", Transport: "tcp", Port: httpPort,
			},
			ObservedAt: time.Date(2026, time.January, 2, 12, 0, 0, 0, time.UTC),
			Source:     "test",
			Signals:    evidencerules.Signals{evidencerules.SignalHTTPTitle: {"WiiM Pro"}},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, evidencerules.ContributionAmend, draft.Decision, draft.Reason)
	require.NotNil(t, draft.Patch)
	require.Len(t, draft.Patch.Files, 2)

	t.Run("valid amendment", func(t *testing.T) {
		candidate := candidateWithDraft(t, baseline, draft.Patch)
		summary, err := validate(baseline, candidate)
		require.NoError(t, err)
		require.Contains(t, summary, "amend wiim-pro")
	})
	t.Run("amendment with third changed data file", func(t *testing.T) {
		candidate := candidateWithDraft(t, baseline, draft.Patch)
		writeFile(t, candidate, "internal/evidencerules/fixtures/contributions/extra.yaml", "[]\n")
		summary, err := validate(baseline, candidate)
		require.ErrorContains(t, err, "files differ from the permitted public draft")
		require.Empty(t, summary)
	})
	t.Run("two rule files", func(t *testing.T) {
		candidate := candidateWithDraft(t, baseline, draft.Patch)
		writeFile(t, candidate, "internal/evidencerules/rules/wiim-pro-extra.yaml", draft.Patch.Files[0].Content)
		summary, err := validate(baseline, candidate)
		require.ErrorContains(t, err, "ineligible product, conflicting match or fixture regression")
		require.Empty(t, summary)
	})
}

func TestValidateRejectsSubmodulesAndEmptyDirs(t *testing.T) {
	baseline, patch := draftFixture(t)
	for _, tc := range []struct {
		name string
		path string
	}{
		{"gitlink outside data folders", "ext/submod"},
		{"gitlink inside rules folder", "internal/evidencerules/rules/submod"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cloneWithGitlink(t, baseline, patch, tc.path)
			summary, err := validate(baseline, candidate)
			require.ErrorContains(t, err, emptyDirErr)
			require.Empty(t, summary)
			require.NotContains(t, err.Error(), tc.path)
			require.NotContains(t, err.Error(), candidate)
		})
	}
	t.Run("nested empty directories", func(t *testing.T) {
		candidate := candidateWithDraft(t, baseline, patch)
		require.NoError(t, os.MkdirAll(filepath.Join(candidate, "empty", "nested", "leaf"), checkoutMode))
		summary, err := validate(baseline, candidate)
		require.ErrorContains(t, err, emptyDirErr)
		require.Empty(t, summary)
		require.NotContains(t, err.Error(), "empty/nested/leaf")
	})
}

func cloneWithGitlink(t *testing.T, baseline string, patch *evidencerules.ContributionPatch, gitlink string) string {
	t.Helper()
	source := candidateWithDraft(t, baseline, patch)
	env := cleanGitEnv(t.TempDir())
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
		return strings.TrimSpace(string(out))
	}
	runGit(source, "init")
	runGit(source, "add", ".")
	runGit(source, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "base")
	sha := runGit(source, "rev-parse", "HEAD")
	runGit(source, "update-index", "--add", "--cacheinfo", "160000,"+sha+","+gitlink)
	runGit(source, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-m", "add gitlink")

	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t.TempDir(), "clone", source, clone)
	info, err := os.Lstat(filepath.Join(clone, gitlink))
	require.NoError(t, err)
	require.True(t, info.IsDir(), "clone without submodules should create an empty directory for the gitlink")
	return clone
}

// cleanGitEnv strips GIT_* variables that git hooks export so nested git
// commands operate only on the temporary repository. A commit starts maintenance in
// the background, which removes loose objects while a clone is copying them.
func cleanGitEnv(home string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "HOME="+home,
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false")
}

func draftFixture(t *testing.T) (string, *evidencerules.ContributionPatch) {
	t.Helper()
	// The service test checks these recorded file bytes against a fresh report.
	repo := os.DirFS("../..")
	data, err := fs.ReadFile(repo, "test/fixtures/localrules/contribution.json")
	require.NoError(t, err)
	var report struct {
		Export struct {
			Patch evidencerules.ContributionPatch
		}
	}
	require.NoError(t, json.Unmarshal(data, &report))
	require.Len(t, report.Export.Patch.Files, 3)

	baseline := t.TempDir()
	for _, dir := range []string{
		"internal/identity/assets/catalog", "internal/evidencerules/rules",
		"internal/evidencerules/shared", "internal/evidencerules/fixtures",
	} {
		files, err := fs.Sub(repo, dir)
		require.NoError(t, err)
		require.NoError(t, os.CopyFS(filepath.Join(baseline, dir), files))
	}
	writeFile(t, baseline, nearbyCode, "package evidencerules")
	writeFile(t, baseline, oldData, "reviewed")
	return baseline, &report.Export.Patch
}

func candidateWithDraft(t *testing.T, baseline string, patch *evidencerules.ContributionPatch) string {
	t.Helper()
	candidate := t.TempDir()
	require.NoError(t, os.CopyFS(candidate, os.DirFS(baseline)))
	for _, file := range patch.Files {
		writeFile(t, candidate, file.Path, file.Content)
	}
	return candidate
}

func writeFile(t *testing.T, repo, name, content string) {
	t.Helper()
	filename := filepath.Join(repo, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(filename), checkoutMode))
	require.NoError(t, os.WriteFile(filename, []byte(content), fileMode))
}
