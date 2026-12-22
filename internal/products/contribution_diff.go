package products

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// UnifiedDiff compares complete generated files to the embedded bytes. Keep
// all context so a reviewer can see exactly which definition is amended.
func (p *ContributionPatch) UnifiedDiff() (string, error) {
	var out strings.Builder
	for _, file := range p.Files {
		path := strings.TrimPrefix(file.Path, contributionRoot)
		var source fs.FS = embedded
		if strings.HasPrefix(path, "testdata/") {
			source = fixtureFiles
		}
		old, err := fs.ReadFile(source, path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", errors.New("cannot read catalog baseline")
		}
		fmt.Fprintf(&out, "diff --git a/%s b/%s\n", file.Path, file.Path)
		if err != nil {
			out.WriteString("new file mode 100644\n--- /dev/null\n")
		} else {
			fmt.Fprintf(&out, "--- a/%s\n", file.Path)
		}
		fmt.Fprintf(&out, "+++ b/%s\n", file.Path)
		writeReplacement(&out, string(old), file.Content)
	}
	return out.String(), nil
}

func writeReplacement(out *strings.Builder, before, after string) {
	old := slices.Collect(strings.Lines(before))
	next := slices.Collect(strings.Lines(after))
	start := 1
	if len(old) == 0 {
		start = 0
	}
	fmt.Fprintf(out, "@@ -%d,%d +1,%d @@\n", start, len(old), len(next))
	for len(old) > 0 && len(next) > 0 && old[0] == next[0] {
		out.WriteString(" " + old[0])
		old, next = old[1:], next[1:]
	}
	for _, line := range old {
		out.WriteString("-" + line)
		if !strings.HasSuffix(line, "\n") {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
	// Generated YAML always ends in a newline.
	for _, line := range next {
		out.WriteString("+" + line)
	}
}
