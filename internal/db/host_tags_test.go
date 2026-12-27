package db

import (
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/errors"
)

func TestNormalizeHostTags(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil", nil, []string{}},
		{"only blank", []string{"", " \t"}, []string{}},
		{"trims, folds and keeps the first position", []string{" Web ", "db", "WEB"}, []string{"web", "db"}},
		{"not ASCII", []string{"ÆØÅ", "æøå"}, []string{"æøå"}},
		{"final sigma is its own letter", []string{"ΟΣ", "Ος", "οσ"}, []string{"οσ", "ος"}},
		{"no-break spaces", []string{"\u00a0web\u00a0", "\u00a0"}, []string{"web"}},
		{"inner spaces stay", []string{"Living  Room"}, []string{"living  room"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, NormalizeHostTags(tt.in))
		})
	}
}

// SQL compares stored tags with normalized ones exactly, so normalizing a
// stored tag again must not change it.
func TestNormalizeHostTag_IsStable(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		once := NormalizeHostTag("a" + string(r) + "b")
		if again := NormalizeHostTag(once); again != once {
			t.Errorf("%U: %q becomes %q", r, once, again)
		}
	}
}

// numberedTags returns n different tags.
func numberedTags(n int) []string {
	tags := make([]string, n)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag%03d", i)
	}
	return tags
}

func TestCheckHostTagLimits(t *testing.T) {
	full := numberedTags(MaxHostTagCount)
	over := numberedTags(MaxHostTagCount + 5)
	longest := strings.Repeat("é", MaxHostTagLength)
	tooLong := longest + "é"

	tests := []struct {
		name         string
		stored, tags []string
		keepStored   bool
		wantErr      string
	}{
		{name: "set to the limits", tags: append(numberedTags(MaxHostTagCount-1), longest)},
		{name: "set over the count", tags: over, wantErr: "would have 105, maximum is 100"},
		{name: "set a long tag", tags: []string{"ok", tooLong}, wantErr: "tag 2 exceeds maximum length of 50"},
		{name: "clear", stored: over, tags: []string{}},
		{name: "set fewer, still over the count", stored: over, tags: over[1:]},
		{name: "swap a tag, still over the count", stored: over, tags: append([]string{"new"}, over[1:]...),
			wantErr: "would have 105"},
		{name: "swap tags down to the limit", stored: over, tags: append([]string{"new"}, over[6:]...)},
		{name: "add to a list that keeps a stored long tag", stored: []string{"a", tooLong},
			tags: []string{"new", tooLong}, wantErr: "tag 2 exceeds"},
		{name: "replace a stored long tag", stored: []string{"a", tooLong}, tags: []string{"a", "new"}},
		{name: "remove beside a stored long tag", stored: []string{"a", tooLong}, tags: []string{tooLong}},
		{name: "set the stored long tag again", stored: []string{tooLong}, tags: []string{tooLong}},
		{name: "add up to the count", stored: full[1:], tags: full[:1], keepStored: true},
		{name: "add over the count", stored: full, tags: []string{"new"}, keepStored: true,
			wantErr: "would have 101"},
		{name: "add stored tags to a full host", stored: full, tags: full[:3], keepStored: true},
		{name: "add a stored tag over the count", stored: over, tags: over[:1], keepStored: true},
		{name: "add a long tag", tags: []string{tooLong}, keepStored: true, wantErr: "tag 1 exceeds"},
		{name: "add beside a stored long tag", stored: []string{tooLong}, tags: []string{"new"}, keepStored: true,
			wantErr: "the host has a tag that exceeds maximum length"},
		{name: "add a stored tag beside a stored long one", stored: []string{"a", tooLong}, tags: []string{"a"},
			keepStored: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHostTagLimits(tt.stored, tt.tags, tt.keepStored)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
			assert.True(t, errors.IsCode(err, errors.CodeValidation))
		})
	}
}
