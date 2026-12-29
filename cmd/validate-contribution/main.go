// Command validate-contribution compares candidate data to a trusted build.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/anstrom/scanorama/internal/evidencerules"
)

func main() {
	const argc = 3
	if len(os.Args) != argc {
		fmt.Fprintln(os.Stderr, "usage: validate-contribution <trusted-repository> <candidate-repository>")
		os.Exit(2)
	}
	summary, err := validate(os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(summary)
}

func validate(trustedPath, candidatePath string) (string, error) {
	trusted, err := openCheckout(trustedPath)
	if err != nil {
		return "", errors.New("cannot open the trusted checkout")
	}
	defer func() { _ = trusted.Close() }()
	candidate, err := openCheckout(candidatePath)
	if err != nil {
		return "", errors.New("cannot open the candidate checkout as a regular directory")
	}
	defer func() { _ = candidate.Close() }()
	return evidencerules.ValidateContribution(trusted.FS(), candidate.FS())
}

func openCheckout(name string) (*os.Root, error) {
	name = filepath.Clean(name)
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}
	return os.OpenRoot(name)
}
