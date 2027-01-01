package identity

import (
	"regexp"
	"strings"

	"github.com/anstrom/scanorama/internal/capability"
)

var (
	openSSHPackage = regexp.MustCompile(`^SSH-(?:2\.0|1\.99)-OpenSSH_(\d+\.\d+p\d+) (Ubuntu|Debian)-(.+)$`)
	ubuntuRevision = regexp.MustCompile(`^(\d+ubuntu\d+)(?:\.\d+)*$`)
	debianRevision = regexp.MustCompile(`^\d+(?:[+~]deb(\d{1,2})u\d+(?:\.\d+)?)?$`)
)

// SSHDistribution reads the package distribution from a complete OpenSSH
// greeting. The package's revision is separate from the OS and SSH versions.
func (c *Catalog) SSHDistribution(line string) (Target, Release) {
	if !strings.HasPrefix(line, "SSH-") || !capability.SSHIdentification(line) {
		return Target{}, Release{}
	}
	pkg := openSSHPackage.FindStringSubmatch(line)
	if pkg == nil {
		return Target{}, Release{}
	}
	switch pkg[2] {
	case "Ubuntu":
		revision := ubuntuRevision.FindStringSubmatch(pkg[3])
		if revision != nil {
			return c.systemRelease(c.OSTarget(pkg[2]).ProductID, c.ubuntuSSH[pkg[1]+"-"+revision[1]])
		}
	case "Debian":
		if revision := debianRevision.FindStringSubmatch(pkg[3]); revision != nil {
			return c.systemRelease(c.OSTarget(pkg[2]).ProductID, revision[1])
		}
	}
	return Target{}, Release{}
}
