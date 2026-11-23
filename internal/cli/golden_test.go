package cli_test

import (
	"strings"
	"testing"

	"github.com/rcook/enmaas-cli/internal/cli"
	"github.com/rcook/enmaas-cli/internal/clitest"
)

func TestGoldenHelpSnapshots(t *testing.T) {
	root := cli.NewRootCommand(nil, nil)
	paths := [][]string{{}}
	paths = append(paths, collectVisibleCommandPaths(root)...)

	for _, path := range paths {
		name := "root.txt"
		if len(path) > 0 {
			name = strings.Join(path, "-") + ".txt"
		}
		t.Run(name, func(t *testing.T) {
			arguments := append(append([]string{}, path...), "--help")
			result := clitest.Run(t, arguments...).Success(t)
			clitest.AssertGolden(t, "help/"+name, result.Stdout)
		})
	}
}
