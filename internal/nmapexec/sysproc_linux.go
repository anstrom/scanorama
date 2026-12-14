//go:build linux

package nmapexec

import "syscall"

// sysProcAttr has the kernel SIGKILL nmap when scanorama exits, including
// on SIGKILL or a crash, when no graceful shutdown runs.
//
// The kernel clears the parent-death signal when it execs a set-user-ID
// binary or one with file capabilities, so it does not reach an nmap given
// cap_net_raw with setcap. For the packaged service, systemd covers that
// case: KillMode=mixed SIGKILLs whatever is left in the unit's cgroup.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
