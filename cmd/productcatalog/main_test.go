package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

const revision = "f1191e24332c51d6a3d98457f64fba8dec340784"

// Synthetic record boundaries exercise the four metadata namespaces.
// These records do not assert that the products run together.
const fixture = `<fingerprints>
<fingerprint pattern="ignore-me">
  <param pos="0" name="hw.vendor" value="Ubiquiti"/>
  <param pos="0" name="hw.product" value="EdgeRouter X"/>
  <param pos="0" name="os.vendor" value="Synology"/>
  <param pos="0" name="os.product" value="DSM"/>
  <param pos="0" name="os.family" value="Linux"/>
  <param pos="0" name="service.vendor" value="GitLab"/>
  <param pos="0" name="service.product" value="GitLab"/>
  <param pos="0" name="service.version" value="ignore-me"/>
  <param pos="0" name="service.component.vendor" value="OpenBSD"/>
  <param pos="0" name="service.component.product" value="OpenSSH"/>
</fingerprint>
<fingerprint>
  <param pos="0" name="service.vendor" value="OpenBSD"/>
  <param pos="0" name="service.product" value="OpenSSH"/>
</fingerprint>
</fingerprints>`

func archive(t *testing.T, xml string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	require.NoError(t, w.WriteHeader(&tar.Header{
		Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": revision},
	}))
	for name, text := range map[string]string{"LICENSE": "notice", "COPYING": "terms", "xml/sample.xml": xml} {
		require.NoError(t, w.WriteHeader(&tar.Header{Name: name, Size: int64(len(text))}))
		_, err := w.Write([]byte(text))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return &buf
}

func TestPreview(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "preview")
	require.NoError(t, generate(archive(t, fixture), out))
	require.ErrorIs(t, generate(archive(t, fixture), out), os.ErrExist)
	for _, name := range []string{"LICENSE", "COPYING"} {
		require.FileExists(t, filepath.Join(out, name))
	}
	result, err := productcatalog.Load(os.DirFS(filepath.Join(out, "catalog")))
	require.NoError(t, err)
	require.Len(t, result, 4)
	require.Equal(t, "hardware-ubiquiti-edgerouter-x", result[0].ID)
	require.Equal(t, "os-synology-dsm", result[1].ID)
	require.Equal(t, "Linux", result[1].Family)
	require.Equal(t, "software-gitlab", result[2].ID)
	require.Equal(t, "software-openbsd-openssh", result[3].ID)
	for i := range result {
		p := &result[i]
		require.Equal(t, productcatalog.Source{Provider: "recog", Revision: revision}, p.Source)
		data, err := os.ReadFile(filepath.Join(out, "catalog", p.Path()))
		require.NoError(t, err)
		require.NotContains(t, string(data), "ignore-me")
	}
	again := filepath.Join(root, "again")
	require.NoError(t, generate(archive(t, fixture), again))
	second, err := productcatalog.Load(os.DirFS(filepath.Join(again, "catalog")))
	require.NoError(t, err)
	require.Equal(t, result, second)
}

func TestIncompleteMetadata(t *testing.T) {
	var items = make(metadataIndex)
	require.NoError(t, items.readXML(strings.NewReader(`<fingerprints>
<fingerprint>
  <param pos="0" name="hw.vendor" value="Example"/>
  <param pos="1" name="hw.product" value="Captured"/>
  <param pos="0" name="os.vendor" value="Example"/>
  <param pos="0" name="os.product" value="{hw.product} Firmware"/>
  <param pos="0" name="service.component.product" value="missing vendor"/>
  <param pos="0" name="service.vendor" value="Other"/>
</fingerprint>
<fingerprint>
  <param pos="0" name="hw.product" value="cannot borrow another record's vendor"/>
</fingerprint>
</fingerprints>`)))
	require.Empty(t, items)
}

func TestConflicts(t *testing.T) {
	items := make(metadataIndex)
	for _, family := range []string{"first", "second", "first"} {
		items.add(map[string]string{"hw.vendor": "Example", "hw.product": "Hub", "hw.family": family}, "hw.",
			productcatalog.Hardware)
	}
	items[identity{productcatalog.OS, "Example", "Hub"}] = metadata{}
	items[identity{productcatalog.Software, "Example", "Sync"}] = metadata{}
	items[identity{productcatalog.Software, "Example", "SYNC"}] = metadata{}
	entries, skipped := items.candidates(revision)
	require.Len(t, skipped, 2)
	require.Len(t, entries, 2)
	require.Equal(t, "hardware-example-hub", entries[0].ID)
	require.Empty(t, entries[0].Family)
	require.Equal(t, "os-example-hub", entries[1].ID)
}

func TestInvalidArchive(t *testing.T) {
	out := filepath.Join(t.TempDir(), "preview")
	require.Error(t, generate(archive(t, "<broken>"), out))
	require.Error(t, generate(strings.NewReader(""), out))
	require.NoDirExists(t, out)
}

func TestPreviewWritesOnlyKnownNotices(t *testing.T) {
	out := filepath.Join(t.TempDir(), "preview")
	require.NoError(t, writePreview(out, nil, map[string][]byte{
		"LICENSE": []byte("notice"), "unrelated.txt": []byte("unexpected"),
	}))
	files, err := os.ReadDir(out)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "LICENSE", files[0].Name())
}
