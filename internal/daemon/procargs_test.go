package daemon

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// procArgs returns the argument count followed by text.
func procArgs(count int32, text string) []byte {
	return append(binary.NativeEndian.AppendUint32(nil, uint32(count)), text...)
}

func TestParseProcArgs(t *testing.T) {
	const path = "/usr/local/bin/scanorama\x00"
	tests := []struct {
		name string
		data []byte
		want []string
	}{
		{"arguments", procArgs(3, path+"scanorama\x00daemon\x00start\x00"), []string{"scanorama", "daemon", "start"}},
		{"padding", procArgs(2, path+"\x00\x00\x00\x00a\x00b\x00"), []string{"a", "b"}},
		{"environment is left out", procArgs(1, path+"\x00a\x00daemon\x00start\x00"), []string{"a"}},
		{"empty argument", procArgs(3, path+"a\x00\x00b\x00"), []string{"a", "", "b"}},
		{"argument with spaces", procArgs(1, path+"daemon start\x00"), []string{"daemon start"}},
		{"no arguments", procArgs(0, path), []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseProcArgs(tt.data)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseProcArgs_Malformed(t *testing.T) {
	for name, data := range map[string][]byte{
		"nothing":               nil,
		"part of the count":     {1, 0, 0},
		"only the count":        procArgs(1, ""),
		"path is cut off":       procArgs(1, "/usr/local/bin/scan"),
		"no arguments":          procArgs(1, "/bin/a\x00"),
		"argument is cut off":   procArgs(2, "/bin/a\x00a\x00daem"),
		"fewer than counted":    procArgs(3, "/bin/a\x00a\x00b\x00"),
		"count is negative":     procArgs(-1, "/bin/a\x00a\x00"),
		"count is far too high": procArgs(math.MaxInt32, "/bin/a\x00a\x00"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseProcArgs(data)
			assert.ErrorIs(t, err, errProcArgs)
		})
	}
}
