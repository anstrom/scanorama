package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSSHDistribution(t *testing.T) {
	catalog := testCatalog(t)
	for _, tc := range []struct {
		greeting, product, version string
	}{
		{"SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13.77", "ubuntu", "24.04"},
		{"SSH-2.0-OpenSSH_9.9p1 Ubuntu-3ubuntu3.77", "ubuntu", "25.04"},
		{"SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu99", "ubuntu", ""},
		{"SSH-2.0-OpenSSH_99.1p1 Ubuntu-3ubuntu13", "ubuntu", ""},
		{"SSH-2.0-OpenSSH_99.1p1 Debian-5+deb15u6", "debian", "15"},
		{"SSH-2.0-OpenSSH_99.1p1 Debian-5", "debian", ""},
		{"SSH-2.0-dropbear_99.1", "", ""},
		{"SSH-2.0-OpenSSH_99.1p1 Debian-5+deb15u6\x1b", "", ""},
		{"SSH-2.0-OpenSSH_99.1p1 Debian-5+deb15u6 <i>", "", ""},
		{"SSH-2.0-OpenSSH_99.1p1 Ubuntu-" + strings.Repeat("3", 260) + "ubuntu13", "", ""},
	} {
		target, release := catalog.SSHDistribution(tc.greeting)
		assert.Equal(t, tc.product, target.ProductID, tc.greeting)
		assert.Equal(t, tc.version, release.Version, tc.greeting)
	}
}
