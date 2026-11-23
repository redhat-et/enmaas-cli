package main

import (
	"fmt"
	"os"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func main() {
	if err := cli.NewRootCommand(os.Stdout, os.Stderr).Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "enmaas: %v\n", err)
		os.Exit(1)
	}
}
