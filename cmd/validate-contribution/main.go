// Command validate-contribution compares candidate data to a trusted build.
package main

import (
	"fmt"
	"os"

	"github.com/anstrom/scanorama/internal/products"
)

func main() {
	const argc = 2
	if len(os.Args) != argc {
		fmt.Fprintln(os.Stderr, "usage: validate-contribution <candidate-repository>")
		os.Exit(2)
	}
	summary, err := products.ValidateContribution(os.DirFS(os.Args[1]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(summary)
}
