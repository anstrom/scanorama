package scanning

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCompactPortList(t *testing.T) {
	tests := []struct{ spec, want string }{
		{"", ""},
		{"22,80", "22,80"},
		{"22,,80", "22,80"},
		{",22", "22"},
		{"22,,", "22"},
		{" 22 , 80 ", "22,80"},
		{"T:22,,U:53,", "T:22,U:53"},
		{"1-1024", "1-1024"},
		// Nothing to keep: stays as it is, so it cannot become "no ports".
		{",", ","},
		{" , ", " , "},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, CompactPortList(tt.spec), "spec %q", tt.spec)
	}
}
