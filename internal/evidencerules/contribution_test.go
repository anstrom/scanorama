package evidencerules

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/productcatalog"
)

func contributionInput(kind productcatalog.Kind, vendor, product string, titles ...string) ContributionInput {
	input := ContributionInput{Kind: kind, Vendor: vendor, Product: product, ConfirmedPublicIdentity: true}
	for i, value := range titles {
		input.Observations = append(input.Observations, title("page-"+string(rune('a'+i)), 80+i, value))
	}
	return input
}

func draftFor(t *testing.T, input ContributionInput) ContributionDraft {
	t.Helper()
	draft, err := DraftContribution(input)
	require.NoError(t, err)
	return draft
}

// repository is a checkout with the reviewed files and the changed ones.
func repository(t *testing.T, files []ContributionFile) fstest.MapFS {
	t.Helper()
	source, err := bundledSource()
	require.NoError(t, err)
	return repositoryOf(source, files)
}

func repositoryOf(source *contributionSource, files []ContributionFile) fstest.MapFS {
	repo := fstest.MapFS{"README.md": {Data: []byte("unrelated")}}
	for name, data := range source.files {
		repo[name] = &fstest.MapFile{Data: data}
	}
	for _, file := range files {
		repo[file.Path] = &fstest.MapFile{Data: []byte(file.Content)}
	}
	return repo
}

func TestDraftNewProduct(t *testing.T) {
	draft := draftFor(t,
		contributionInput(productcatalog.Hardware, "Example Labs", "Orbit R9", "Example Labs Orbit R9"))
	require.Equal(t, ContributionNew, draft.Decision, draft.Reason)
	assert.Equal(t, "example-labs-orbit-r9", draft.ProductID)
	patch := draft.Patch
	require.Len(t, patch.Files, 3)
	assert.Equal(t, catalogRoot+"/hardware/example-labs-orbit-r9.yaml", patch.Files[0].Path)
	assert.Equal(t, packageRoot+"/rules/example-labs-orbit-r9.yaml", patch.Files[1].Path)
	assert.True(t, patch.CompleteFor(productcatalog.Hardware, draft.ProductID, "Example Labs", "Orbit R9"))
	assert.False(t, patch.CompleteFor(productcatalog.OS, draft.ProductID, "Example Labs", "Orbit R9"))
	assert.False(t, patch.CompleteFor(productcatalog.Hardware, "../x", "Example Labs", "Orbit R9"))
	assert.False(t, (*ContributionPatch)(nil).CompleteFor(productcatalog.Hardware, "x", "A", "B"))

	// The files must load as reviewed data with the hash the draft names.
	repo := repository(t, patch.Files)
	catalogFiles, err := fs.Sub(repo, catalogRoot)
	require.NoError(t, err)
	ruleFiles, err := fs.Sub(repo, packageRoot)
	require.NoError(t, err)
	products, err := productcatalog.Load(catalogFiles)
	require.NoError(t, err)
	rules := fstest.MapFS{}
	for _, pattern := range []string{"rules/*.yaml", "shared/*.yaml"} {
		names, err := fs.Glob(ruleFiles, pattern)
		require.NoError(t, err)
		for _, name := range names {
			data, err := fs.ReadFile(ruleFiles, name)
			require.NoError(t, err)
			rules[name] = &fstest.MapFile{Data: data}
		}
	}
	built, err := newBundle(products, rules)
	require.NoError(t, err)
	assert.Equal(t, patch.CandidateRulesHash, newCatalog(built, nil).RulesHash())
	assert.NotEqual(t, patch.BaseRulesHash, patch.CandidateRulesHash)
	message, err := ValidateContribution(repository(t, nil), repo)
	require.NoError(t, err)
	assert.Contains(t, message, "new example-labs-orbit-r9")

	diff, err := patch.UnifiedDiff()
	require.NoError(t, err)
	assert.Equal(t, 3, strings.Count(diff, "--- /dev/null"))
}

// The synthetic source keeps this independent of what others contribute.
func TestDraftAmendment(t *testing.T) {
	rules := syntheticRules()
	rules["rules/acme-reader.yaml"].Data = append([]byte("# Reviewed.\n"), rules["rules/acme-reader.yaml"].Data...)
	fixtures := []byte("- {name: none, observations: [], suggested: []}")
	source, err := newContributionSource(syntheticBundle(t), os.DirFS(syntheticCatalog), rules,
		fstest.MapFS{"fixtures/bundled.yaml": {Data: fixtures}})
	require.NoError(t, err)
	for id, existing := range map[string]bool{"acme-reader": true, "beta-speaker": false} {
		product := source.bundle.entries[id].Product
		label := publicTitle(product.Vendor, product.Name)
		input := contributionInput(product.Kind, product.Vendor, product.Name, label)
		draft, err := source.draft(t.Context(), input)
		require.NoError(t, err)
		require.Equal(t, ContributionAmend, draft.Decision, draft.Reason)
		assert.Equal(t, id, draft.ProductID)
		require.Len(t, draft.Patch.Files, 2, "the catalog entry does not change")
		assert.True(t, draft.Patch.CompleteFor(product.Kind, id, product.Vendor, product.Name))
		content := draft.Patch.Files[0].Content
		assert.Equal(t, existing, strings.Contains(content, "# Reviewed."), "comments stay")
		assert.Equal(t, existing, strings.Contains(content, "ReaderPlus"), "existing rules stay")
		_, answers := evaluate(t, draft.Candidate(), input.Observations...)
		require.Len(t, answers, 1)
		assert.Equal(t, id, answers[0].ProductID())
		_, err = source.validate(repositoryOf(source, draft.Patch.Files))
		require.NoError(t, err)
	}
	draft, err := source.draft(t.Context(),
		contributionInput(productcatalog.Hardware, "Acme", "Acme-ReaderPlus", "Acme-ReaderPlus"))
	require.NoError(t, err)
	require.Equal(t, ContributionAmend, draft.Decision, draft.Reason)
	_, err = source.validate(repositoryOf(source, draft.Patch.Files))
	require.NoError(t, err)
}

func TestDiffOfAnExistingFile(t *testing.T) {
	source, err := bundledSource()
	require.NoError(t, err)
	name := packageRoot + "/rules/wiim-pro.yaml"
	added := string(source.files[name]) + "# Added.\n"
	patch := ContributionPatch{Files: []ContributionFile{{Path: name, Content: added}}}
	diff, err := patch.UnifiedDiff()
	require.NoError(t, err)
	assert.Contains(t, diff, "--- a/"+name)
	assert.Contains(t, diff, "\n+# Added.\n")
	assert.NotRegexp(t, `\n-[^-]`, diff, "nothing is removed")
}

func TestDraftDecisionsWithoutAPatch(t *testing.T) {
	hardware := func(vendor, product string, titles ...string) ContributionInput {
		return contributionInput(productcatalog.Hardware, vendor, product, titles...)
	}
	covered := hardware("WiiM", "WiiM Pro")
	covered.Observations = []Observation{onPort("tls", 443, Signals{SignalTLSProduct: {"wiim-pro"}})}
	conflicting := hardware("Example Labs", "Orbit R9", "Example Labs Orbit R9")
	conflicting.Observations = append(conflicting.Observations, covered.Observations...)
	unconfirmed := hardware("Example Labs", "Orbit R9", "Example Labs Orbit R9")
	unconfirmed.ConfirmedPublicIdentity = false
	takenID := contributionInput(productcatalog.OS, "Apple", "iPhone 6", "Apple iPhone 6")
	otherKind := contributionInput("gadget", "Example Labs", "Orbit R9", "Example Labs Orbit R9")
	for name, tc := range map[string]struct {
		input ContributionInput
		want  ContributionDecision
	}{
		"covered":        {covered, ContributionAlreadyCovered},
		"conflicting":    {conflicting, ContributionKeepLocal},
		"unconfirmed":    {unconfirmed, ContributionKeepLocal},
		"no title":       {hardware("Example Labs", "Orbit R9"), ContributionKeepLocal},
		"other title":    {hardware("Example Labs", "Orbit R9", "Orbit R9 kitchen"), ContributionKeepLocal},
		"unknown kind":   {otherKind, ContributionKeepLocal},
		"taken ID":       {takenID, ContributionKeepLocal},
		"address":        {hardware("Example Labs", "192.0.2.10", "Example Labs 192.0.2.10"), ContributionKeepLocal},
		"generic":        {hardware("Example Labs", "Router", "Example Labs Router"), ContributionKeepLocal},
		"vendor only":    {hardware("Example Labs", "Example Labs", "Example Labs"), ContributionKeepLocal},
		"empty identity": {hardware("", "", ""), ContributionKeepLocal},
	} {
		t.Run(name, func(t *testing.T) {
			draft := draftFor(t, tc.input)
			assert.Equal(t, tc.want, draft.Decision)
			assert.Nil(t, draft.Patch)
			assert.Nil(t, draft.Candidate())
			assert.NotEmpty(t, draft.Reason)
		})
	}
	mixed := hardware("Example Labs", "Orbit R9", "Example Labs Orbit R9", "x")
	mixed.Observations[1].Subject.HostID = "secret-host"
	_, err := DraftContribution(mixed)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
}

func TestDraftsRefuseExcludedNames(t *testing.T) {
	for _, identity := range [][2]string{
		{"Apple", "AirPlay"}, {"Acme", "AirPlay"}, {"Acme", "Acme AirPlay"}, {"Acme", "Google-TV"},
		{"Amazon", "Alexa"}, {"Axis", "Communications"}, {"Acme", "Acme Alexa"}, {"Acme", "Acme Bosch"},
		{"Acme", "Acme Air-Play"}, {"Acme", "Air Play"}, {"Acme", "Acme-HomeConnect"},
	} {
		draft := draftFor(t, contributionInput(productcatalog.Hardware, identity[0], identity[1],
			publicTitle(identity[0], identity[1])))
		assert.Equal(t, ContributionKeepLocal, draft.Decision, "%v", identity)
		assert.Contains(t, draft.Reason, "Review keeps this name out", "%v", identity)
		assert.Nil(t, draft.Patch)
	}
	// The same check stops a hand-made contribution.
	draft := draftFor(t, contributionInput(productcatalog.Hardware, "Acme", "Orbit R9", "Acme Orbit R9"))
	for _, name := range []string{"AirPlay", "Air Play", "Alexa", "Bosch"} {
		id := publicID("Acme " + name)
		files := slices.Clone(draft.Patch.Files)
		path := packageRoot + "/" + contributionFixturePath(id, "Acme "+name)
		for i := range files {
			files[i].Path = strings.ReplaceAll(files[i].Path, "acme-orbit-r9", id)
			files[i].Content = strings.NewReplacer("Orbit R9", name, "acme-orbit-r9", id,
				contributionFixtureID("acme-orbit-r9", "Acme Orbit R9"), contributionFixtureID(id, "Acme "+name)).
				Replace(files[i].Content)
		}
		files[2].Path = path
		_, err := ValidateContribution(repository(t, nil), repository(t, files))
		require.ErrorContains(t, err, "is excluded", name)
	}
}

func TestDraftsKnowNamesOfTheInventory(t *testing.T) {
	input := contributionInput(productcatalog.Hardware, "Example Labs", "Orbit R9", "Example Labs Orbit R9")
	draft := draftFor(t, input)
	for name, want := range map[string][]string{
		"orbit-r9": {"Orbit R9"}, "Orbit R9": {"Orbit R9"}, "orbit_r9.lan.example": {"Orbit R9"},
		"example-labs-orbit-r9": {"Example Labs Orbit R9"}, "examplelabs": {"Example Labs"},
		"orbit-r9-kitchen": {}, "192.0.2.10": {}, "": {},
	} {
		assert.Equal(t, want, draft.LocalNames([]string{"other", name}, nil), name)
	}
	observed := []Observation{onHost("name", Signals{SignalHostname: {"orbit-r9.example"}})}
	assert.Equal(t, []string{"Orbit R9", "Example Labs"}, draft.LocalNames([]string{"examplelabs"}, observed),
		"all matches are listed")

	// The vendor and a product that is public already give nothing away.
	known := draftFor(t, contributionInput(productcatalog.Hardware, "WiiM", "Orbit R9", "WiiM Orbit R9"))
	require.NotNil(t, known.Patch, known.Reason)
	assert.Empty(t, known.LocalNames([]string{"wiim"}, nil))
	numbered := draftFor(t, contributionInput(productcatalog.Hardware, "Acme", "Acme 192", "Acme 192"))
	require.NotNil(t, numbered.Patch, numbered.Reason)
	assert.Empty(t, numbered.LocalNames([]string{"192.0.2.10"}, nil), "part of an address is no name")
	assert.Equal(t, []string{"192"}, numbered.LocalNames([]string{"192.example"}, nil))
}

func TestDraftsContainNothingLocal(t *testing.T) {
	input := contributionInput(productcatalog.Software, "Example Labs", "Orbit Console",
		"Example Labs Orbit Console", "Private wiki title")
	input.Observations = append(input.Observations,
		onHost("private-observation", Signals{
			SignalHostname: {"private-hostname"}, SignalMDNSService: {"_private._tcp"},
		}),
		onPort("private-banner", 2222, Signals{SignalServiceBanner: {"private-banner-text"}}))
	draft := draftFor(t, input)
	require.Equal(t, ContributionNew, draft.Decision, draft.Reason)
	diff, err := draft.Patch.UnifiedDiff()
	require.NoError(t, err)
	encoded, err := json.Marshal(draft.Patch)
	require.NoError(t, err)
	text := strings.ToLower(strings.Join([]string{draft.Reason, draft.MissingEvidence, diff, string(encoded)}, "\n"))
	for _, private := range []string{"private", "192.0.2.10", "host-1", "2222", "2026", LocalPrefix} {
		assert.NotContains(t, text, private)
	}
}

func TestValidateContributionRejectsOtherChanges(t *testing.T) {
	files := draftFor(t,
		contributionInput(productcatalog.Hardware, "Example Labs", "Orbit R9", "Example Labs Orbit R9")).Patch.Files
	baseline := repository(t, nil)
	_, err := ValidateContribution(baseline, repository(t, nil))
	require.ErrorContains(t, err, "no contribution")

	for name, edit := range map[string]func(fstest.MapFS){
		"private comment": func(repo fstest.MapFS) {
			repo[files[1].Path].Data = append(repo[files[1].Path].Data, "# secret-host\n"...)
		},
		"extra metadata": func(repo fstest.MapFS) {
			repo[files[0].Path].Data = append(repo[files[0].Path].Data, "model: secret-model\n"...)
		},
		"changed fixture": func(repo fstest.MapFS) { repo[files[2].Path].Data = []byte("[]") },
		"missing fixture": func(repo fstest.MapFS) { delete(repo, files[2].Path) },
		"missing product": func(repo fstest.MapFS) { delete(repo, files[0].Path) },
		"other rules changed": func(repo fstest.MapFS) {
			repo[packageRoot+"/shared/linkplay.yaml"].Data = []byte("id: secret")
		},
		"reviewed file removed": func(repo fstest.MapFS) { delete(repo, packageRoot+"/shared/linkplay.yaml") },
		"extra file": func(repo fstest.MapFS) {
			repo[packageRoot+"/rules/secret.yaml"] = &fstest.MapFile{Data: []byte("target: secret")}
		},
		"symlink": func(repo fstest.MapFS) { repo[files[1].Path].Mode = fs.ModeSymlink },
		"oversized": func(repo fstest.MapFS) {
			repo[files[1].Path].Data = make([]byte, maxContributionBytes+1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := repository(t, files)
			edit(repo)
			message, err := ValidateContribution(baseline, repo)
			require.Error(t, err)
			assert.Empty(t, message)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
	repo := repository(t, files)
	repo["docs/other.md"] = &fstest.MapFile{Data: []byte("x")}
	_, err = ValidateContribution(baseline, repo)
	require.ErrorIs(t, err, errOutsideDraft)
}

func TestContributionBaselineCoversEveryReviewedFile(t *testing.T) {
	source, err := bundledSource()
	require.NoError(t, err)
	names := slices.Collect(maps.Keys(source.files))
	assert.Len(t, slices.DeleteFunc(names, func(name string) bool {
		return !strings.HasPrefix(name, catalogRoot+"/")
	}), len(source.bundle.products))
	for name := range source.files {
		assert.True(t, slices.ContainsFunc(contributionRoots, func(root string) bool {
			return strings.HasPrefix(name, root+"/")
		}), name)
	}
}

func TestContributionCheckoutSizeLimit(t *testing.T) {
	for _, prefix := range []string{"", "nested/"} {
		repo := make(fstest.MapFS)
		for i := range maxRepositoryEntries + 1 {
			repo[fmt.Sprintf("%s%d", prefix, i)] = &fstest.MapFile{}
		}
		_, err := repositoryFiles(repo)
		require.ErrorIs(t, err, errRepositoryLimit)
	}
	t.Run("spread across directories", func(t *testing.T) {
		const dirs = 20
		perDir := maxRepositoryEntries/dirs + 1
		repo := make(fstest.MapFS)
		for d := range dirs {
			for i := range perDir {
				repo[fmt.Sprintf("d%02d/f%d", d, i)] = &fstest.MapFile{}
			}
		}
		_, err := repositoryFiles(repo)
		require.ErrorIs(t, err, errRepositoryLimit)
	})
}

type trackedFS struct {
	fs.FS
	opened []string
}

func (f *trackedFS) Open(name string) (fs.File, error) {
	f.opened = append(f.opened, name)
	return f.FS.Open(name)
}

func TestContributionPathLimits(t *testing.T) {
	t.Run("max path length accepted", func(t *testing.T) {
		repo := fstest.MapFS{strings.Repeat("a", maxPathBytes): &fstest.MapFile{}}
		_, err := repositoryFiles(repo)
		require.NoError(t, err)
	})
	t.Run("path longer than 512 bytes refused before descending", func(t *testing.T) {
		longDir := strings.Repeat("a", maxPathBytes+1)
		repo := &trackedFS{FS: fstest.MapFS{longDir + "/secret-child": &fstest.MapFile{}}}
		_, err := repositoryFiles(repo)
		require.ErrorIs(t, err, errPathLimit)
		assert.NotContains(t, err.Error(), longDir)
		assert.NotContains(t, repo.opened, longDir)
	})
	t.Run("max depth accepted", func(t *testing.T) {
		parts := slices.Repeat([]string{"d"}, maxPathDepth-1)
		repo := fstest.MapFS{strings.Join(append(parts, "f"), "/"): &fstest.MapFile{}}
		_, err := repositoryFiles(repo)
		require.NoError(t, err)
	})
	t.Run("depth greater than 32 refused before descending", func(t *testing.T) {
		deepDir := strings.Join(slices.Repeat([]string{"d"}, maxPathDepth+1), "/")
		repo := &trackedFS{FS: fstest.MapFS{deepDir + "/secret-leaf": &fstest.MapFile{}}}
		_, err := repositoryFiles(repo)
		require.ErrorIs(t, err, errPathLimit)
		assert.NotContains(t, err.Error(), "secret-leaf")
		assert.NotContains(t, repo.opened, deepDir)
	})
}

func TestContributionEmptyDirectories(t *testing.T) {
	t.Run("empty directory refused", func(t *testing.T) {
		repo := fstest.MapFS{
			"ok.txt": &fstest.MapFile{},
			"empty":  &fstest.MapFile{Mode: fs.ModeDir | 0o755},
		}
		_, err := repositoryFiles(repo)
		require.ErrorIs(t, err, errEmptyDirectory)
	})
	t.Run("nested empty directory chain refused", func(t *testing.T) {
		repo := fstest.MapFS{
			"ok.txt":   &fstest.MapFile{},
			"a":        &fstest.MapFile{Mode: fs.ModeDir | 0o755},
			"a/b":      &fstest.MapFile{Mode: fs.ModeDir | 0o755},
			"a/b/leaf": &fstest.MapFile{Mode: fs.ModeDir | 0o755},
		}
		_, err := repositoryFiles(repo)
		require.ErrorIs(t, err, errEmptyDirectory)
	})
}

func TestDraftsRejectPrivateLabels(t *testing.T) {
	for name, identity := range map[string][2]string{
		"second line":        {"Acme\nunique-inject: value", "WaveBox"},
		"path":               {"Acme", "../unique-buffer"},
		"address":            {"Acme", "Rack 192.0.2.113"},
		"MAC":                {"Acme", "ab-cd-ef-11-22-33"},
		"compact MAC":        {"Acme", "Studio AABBCCDDEEFF"},
		"compact MAC vendor": {"Studio aaBbCcDdEeFf", "WaveBox"},
		"grouped MAC":        {"Acme", "Studio AABB-CCDD-EEFF"},
		"grouped MAC vendor": {"Studio aabb ccdd eeff", "WaveBox"},
		"colon MAC":          {"Acme", "aa:bb:cc:dd:ee:ff"},
		"MAC in both parts":  {"AA-BB-CC", "DD-EE-FF"},
		"MAC with its ID":    {"Acme", "aabbcc-ddeeff"},
		"MAC over two words": {"Dead", "Beef 001122"},
		"IP address":         {"Acme", "Rack 192-0-2-113"},
		"IP after a word":    {"Acme", "Rack192-0-2-1"},
		"IP before a word":   {"Acme", "Rack 192-0-2-1kitchen"},
		"IP in spaces":       {"Acme", "Rack10 0 2 1"},
		"IPv6 address":       {"Rack fe80-0-0", "a-b-1-2"},
		"IPv6 prefix":        {"Acme", "Rack2001-db8-1-2"},
		"IPv6 local":         {"Acme", "fd12-3-4-5a"},
		"IPv6 multicast":     {"Acme", "ff02-0-0-1"},
		"IPv6 multicast 2":   {"Rack ff02-0", "a-1"},
		"IPv6 other prefix":  {"Acme", "abcd-ef-1-a"},
		"MAC after a word":   {"Acme", "Rackaabbccddeeff"},
		"number in groups":   {"Acme", "Rack 1234 5678"},
		"serial":             {"Acme", "WaveBox SN44219922"},
		"serial in groups":   {"Acme", "SN-A9B2X7"},
		"serial after SN":    {"Acme", "SNA1B-2C3-D4E"},
		"letters after SN":   {"Acme", "SNABC-12D-34E"},
		"serial after S/N":   {"Acme", "WaveBox S-N A1B2"},
		"S/N, joined":        {"Acme", "WaveBox S-N4421"},
		"S/N in two parts":   {"Acme S", "N 4421B"},
		"serial, joined":     {"Acme", "WaveBox SerialA1B2"},
		"mixed serial":       {"Acme", "WaveBox a9b2x7"},
		"half a MAC":         {"Acme", "WaveBox A1B2C3"},
		"firmware":           {"Acme", "WaveBox FW921"},
		"private":            {"Acme", "Kiosk private"},
		"local ID":           {"Acme", "local-kiosk"},
		"too many words":     {"Acme", "one two three four five"},
		"long word":          {"Acme", "Averyveryverylongword"},
	} {
		t.Run(name, func(t *testing.T) {
			draft := draftFor(t, contributionInput(productcatalog.Hardware, identity[0], identity[1],
				publicTitle(identity[0], identity[1])))
			assert.Equal(t, ContributionKeepLocal, draft.Decision)
			assert.Nil(t, draft.Patch)
			for _, part := range identity {
				assert.NotContains(t, draft.Reason+draft.MissingEvidence, part)
			}
		})
	}
}

func TestPublicModelNamesAreAccepted(t *testing.T) {
	for _, identity := range [][2]string{
		{"ASUS", "RT-AX88U"}, {"Synology", "DS920 Plus"}, {"Linksys", "WRT3200ACM"}, {"Netgear", "EX6120v2"},
		{"Huawei", "HG8245H5"}, {"Apple", "Mac Studio"}, {"HP", "LaserJet M402dne"}, {"D-Link", "DIR-2150"},
		{"Canon", "MF644C"}, {"Ubiquiti", "U7 Pro"}, {"Example Labs", "RE2400 AC Extender"}, {"Bee", "Cafe Ace 2"},
		{"Snom", "D785"}, {"Qualcomm", "Snapdragon X2"}, {"Example Labs", "S9 Note 8"},
	} {
		assert.True(t, validPublicIdentity(identity[0], identity[1]), "%v", identity)
	}
}

// checkContributed requires fixtures for a contributed product: one that shows it
// can be suggested, and near misses that one of its signals does not suggest.
func checkContributed(catalog *Catalog, id string, fixtures []fixture) error {
	signals := make(map[Signal]bool)
	for i := range catalog.definitions {
		if def := &catalog.definitions[i]; def.productID == id {
			for _, rule := range def.rules {
				signals[rule.Signal] = true
			}
		}
	}
	positives, counterexamples := 0, 0
	for i := range fixtures {
		f := &fixtures[i]
		if !strings.HasPrefix(f.Name, id+"-") || !f.matches(catalog) {
			continue
		}
		if slices.Contains(f.Suggested, id) {
			positives++
			continue
		}
		for _, data := range f.Observations {
			for signal := range data.Signals {
				if signals[signal] {
					counterexamples++
				}
			}
		}
	}
	if positives == 0 || counterexamples == 0 {
		return fmt.Errorf("%s has %d reachable positives and %d counterexamples", id, positives, counterexamples)
	}
	return nil
}

func TestContributedProductsAreReachable(t *testing.T) {
	catalog, err := LoadBundled()
	require.NoError(t, err)
	fixtures, err := readFixtures(fixtureFiles)
	require.NoError(t, err)
	for _, entry := range catalog.Products() {
		if entry.Product.Source.Provider == contributionProvider {
			require.NoError(t, checkContributed(catalog, entry.Product.ID, fixtures))
		}
	}

	// The check itself: every draft passes it, and a rule that a generic one
	// always covers does not.
	draft := draftFor(t,
		contributionInput(productcatalog.Hardware, "Example Labs", "Orbit R9", "Example Labs Orbit R9"))
	product, _ := draft.Candidate().Product(draft.ProductID)
	added := contributionFixtures(&product.Product, "Example Labs Orbit R9")
	require.NoError(t, checkContributed(draft.Candidate(), draft.ProductID, added))
	require.Error(t, checkContributed(draft.Candidate(), draft.ProductID, added[:1]), "no counterexample")
	require.Error(t, checkContributed(draft.Candidate(), draft.ProductID, added[1:]), "no positive")

	products := append(slices.Clone(catalog.bundle.products), productcatalog.Product{
		Kind: productcatalog.Hardware, ID: "acme-shell", Name: "Shell", Vendor: "Acme",
	})
	rules := fstest.MapFS{
		"rules/acme-shell.yaml": {Data: []byte("target: acme-shell\nprovenance: Synthetic.\n" +
			"rules: [{signal: service_banner, operator: prefix, pattern: SSH-2.0-Acme}]")},
		"shared/network-services.yaml": {Data: []byte("id: network-services\nkind: generic\nname: Services\n" +
			"provenance: Synthetic.\nrules: [{signal: service_banner, operator: prefix, pattern: SSH-}]")},
	}
	b, err := newBundle(products, rules)
	require.NoError(t, err)
	banner := func(name, value string, suggested ...string) fixture {
		return fixture{Name: "acme-shell-" + name, Suggested: suggested,
			Observations: []fixtureData{{Port: 22, Signals: Signals{SignalServiceBanner: {value}}}}}
	}
	require.ErrorContains(t, checkContributed(newCatalog(b, nil), "acme-shell", []fixture{
		banner("positive", "SSH-2.0-Acme", "acme-shell"), banner("near-miss", "SSH-2.0-Other"),
	}), "0 reachable positives")
}
