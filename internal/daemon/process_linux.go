package daemon

import (
	"fmt"
	"os"
	"strings"
)

// Everybody can read the arguments of a process here, but only root and its
// owner the executable. The name decides for everyone else.
var hostProcesses = processSource{args: procfsArgs, executable: procfsExecutable, trustName: true}

func procfsArgs(pid int) ([]string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == 0 }), nil
}

// procfsExecutable returns a link that opens the file the process was started
// from, even when that was replaced or deleted since.
func procfsExecutable(pid int) (string, error) {
	return fmt.Sprintf("/proc/%d/exe", pid), nil
}
