package logging

import "strings"

// The reserved values of logging.output. Any other value is a file path.
const (
	OutputStdout = "stdout"
	OutputStderr = "stderr"
)

// NormalizeOutput says what a logging.output value means: OutputStdout or
// OutputStderr, written in any case, otherwise the path of a log file, whose
// case is kept. An empty value means the default, stdout. Surrounding space
// is dropped.
func NormalizeOutput(value string) string {
	value = strings.TrimSpace(value)
	switch {
	case value == "", strings.EqualFold(value, OutputStdout):
		return OutputStdout
	case strings.EqualFold(value, OutputStderr):
		return OutputStderr
	default:
		return value
	}
}
