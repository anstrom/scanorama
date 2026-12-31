package nmapexec

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestHostTimeoutDuration(t *testing.T) {
	for _, tt := range []struct{ in, want time.Duration }{
		{-time.Second, -time.Second},
		{0, 0},
		{1, time.Millisecond},
		{time.Millisecond, time.Millisecond},
		{1999 * time.Microsecond, time.Millisecond},
		{1500*time.Millisecond + 1, 1500 * time.Millisecond},
		{15 * time.Minute, 15 * time.Minute},
	} {
		assert.Equal(t, tt.want, HostTimeoutDuration(tt.in), "%v", tt.in)
	}
}
