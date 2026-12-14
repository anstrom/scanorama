//go:build !linux

package nmapexec

import "syscall"

// sysProcAttr returns nil: other platforms have no parent-death signal, so
// only cancellation and Halt stop nmap there.
func sysProcAttr() *syscall.SysProcAttr {
	return nil
}
