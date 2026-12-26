// Package cli provides command-line interface commands for the Scanorama network scanner.
// This file declares the --output flag of the commands that can print JSON.
package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// The formats --output takes.
const (
	outputFormatTable = "table"
	outputFormatJSON  = "json"
)

// outputFormats lists the formats --output takes, the default first.
var outputFormats = []string{outputFormatTable, outputFormatJSON}

// outputFlag is the value of an --output flag. It refuses an unsupported format
// while the flags are parsed, before the command does any work.
type outputFlag struct{ format *string }

func (f outputFlag) String() string { return *f.format }

// Type is the value's name in help text.
func (f outputFlag) Type() string { return "string" }

func (f outputFlag) Set(value string) error {
	if !slices.Contains(outputFormats, value) {
		return fmt.Errorf("unsupported output format %q (supported: %s)",
			value, strings.Join(outputFormats, ", "))
	}
	*f.format = value
	return nil
}

// addOutputFlag gives cmd the --output flag, storing the chosen format in
// format. Every command with an --output flag declares it here.
func addOutputFlag(cmd *cobra.Command, format *string) {
	*format = outputFormatTable
	cmd.Flags().VarP(outputFlag{format}, "output", "o",
		fmt.Sprintf("Output format (%s)", strings.Join(outputFormats, ", ")))
}
