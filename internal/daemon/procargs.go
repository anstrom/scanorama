package daemon

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// errProcArgs is returned for process arguments in an unknown format.
var errProcArgs = errors.New("malformed process arguments")

// argCountSize is the size of the argument count, a C int.
const argCountSize = 4

// parseProcArgs returns the arguments in data, the answer of the macOS sysctl
// kern.procargs2: the argument count, the path given to exec, padding, the
// arguments and, for some processes, the environment. Strings end with a NUL.
func parseProcArgs(data []byte) ([]string, error) {
	if len(data) < argCountSize {
		return nil, errProcArgs
	}
	count := int32(binary.NativeEndian.Uint32(data)) //nolint:gosec // the kernel writes an int32
	_, rest, found := bytes.Cut(data[argCountSize:], []byte{0})
	if !found || count < 0 {
		return nil, errProcArgs
	}
	rest = bytes.TrimLeft(rest, "\x00")
	args := make([]string, 0)
	for range count {
		arg, next, found := bytes.Cut(rest, []byte{0})
		if !found {
			return nil, errProcArgs
		}
		args = append(args, string(arg))
		rest = next
	}
	return args, nil
}
