//go:build !linux && !darwin

package daemon

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// A process that looks like a daemon stays unidentified here: without its
// executable, only its name would speak for it.
var hostProcesses = processSource{args: psArgs, executable: unknownExecutable}

func psArgs(pid int) ([]string, error) {
	//nolint:gosec // the only variable argument is a number
	out, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil, fmt.Errorf("run ps: %w", err)
	}
	return strings.Fields(string(out)), nil
}

func unknownExecutable(int) (string, error) {
	return "", errors.New("its executable cannot be identified on this system")
}
