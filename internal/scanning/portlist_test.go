package scanning

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The cases follow what nmap 7.94 does with -p.
func TestCheckPortEntries(t *testing.T) {
	tests := []struct {
		spec    string
		wantErr string
	}{
		{spec: ""},
		{spec: "22,80"},
		{spec: " 22 , 80 "},
		{spec: "22,"},
		{spec: "22, "},
		{spec: "T:22,U:53,"},
		{spec: "22,,80", wantErr: "entry 2 is empty"},
		{spec: ",22", wantErr: "entry 1 is empty"},
		{spec: " ,22", wantErr: "entry 1 is empty"},
		{spec: "22,,", wantErr: "entry 2 is empty"},
		{spec: "22, ,80", wantErr: "entry 2 is empty"},
		{spec: ",", wantErr: "entry 1 is empty"},
		{spec: ",,", wantErr: "entry 1 is empty"},
		{spec: " ", wantErr: "port list is blank"},
		{spec: "T:22,,U:53", wantErr: "entry 2 is empty"},
	}
	for _, tt := range tests {
		err := CheckPortEntries(tt.spec)
		if tt.wantErr == "" {
			assert.NoError(t, err, "spec %q", tt.spec)
			continue
		}
		assert.ErrorContains(t, err, tt.wantErr, "spec %q", tt.spec)
	}
}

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

func TestIncludeTCPPorts(t *testing.T) {
	for _, tc := range []struct {
		spec string
		want string
	}{
		{spec: "22,80", want: "22,80,10250"},
		{spec: "1-1024", want: "1-1024,10250"},
		{spec: "T:1-1024,U:10250", want: "T:1-1024,U:10250,T:10250"},
		{spec: "T:22,10250,U:161", want: "T:22,10250,U:161"},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			if got := IncludeTCPPorts(tc.spec, []int64{22, 10250}, 0); got != tc.want {
				t.Errorf("IncludeTCPPorts(%q) = %q, want %q", tc.spec, got, tc.want)
			}
		})
	}
}
