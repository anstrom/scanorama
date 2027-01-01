package capability

import "regexp"

// An SSH identification line is at most 255 bytes, including CRLF (RFC 4253).
const maxSSHIdentification = 253

var sshIdentification = regexp.MustCompile(`^SSH-(2\.0|1\.99)-[[:graph:]]+( [[:print:]]*)?$`)

// SSHIdentification reports whether line is a complete SSH identification
// without its line ending. Hyphens in the software version are common.
func SSHIdentification(line string) bool {
	return len(line) <= maxSSHIdentification && sshIdentification.MatchString(line)
}
