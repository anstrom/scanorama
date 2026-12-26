package db

import (
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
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
