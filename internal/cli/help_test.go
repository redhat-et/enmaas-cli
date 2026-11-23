package cli_test

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/rcook/enmaas-cli/internal/cli"
	"github.com/rcook/enmaas-cli/internal/clitest"
)

func TestHelpContractCoversEveryCommand(t *testing.T) {
	root := cli.NewRootCommand(nil, nil)
	paths := collectVisibleCommandPaths(root)
	if len(paths) < 20 {
		t.Fatalf("visible command count = %d, want at least 20", len(paths))
	}

	for _, path := range paths {
		t.Run(strings.Join(path, " "), func(t *testing.T) {
			shortHelp := clitest.Run(t, append(append([]string{}, path...), "-h")...)
			longHelp := clitest.Run(t, append(append([]string{}, path...), "--help")...)
			shortHelp.Success(t).Contains(t, "Usage:", path[len(path)-1])
			longHelp.Success(t).Contains(t, "Usage:", path[len(path)-1])
			if shortHelp.Stdout != longHelp.Stdout {
				t.Fatalf("-h and --help differ\n-h:\n%s\n--help:\n%s", shortHelp.Stdout, longHelp.Stdout)
			}
		})
	}
}

func TestCommandMetadataIsMeaningful(t *testing.T) {
	root := cli.NewRootCommand(nil, nil)
	checkCommandMetadata(t, root, nil)
}

func checkCommandMetadata(t *testing.T, command *cobra.Command, path []string) {
	t.Helper()
	if command.Hidden {
		return
	}
	if command.Short == "" {
		t.Errorf("%s Short is empty", command.CommandPath())
	}
	if command.Long == "" {
		t.Errorf("%s Long is empty", command.CommandPath())
	}
	if !command.HasAvailableFlags() && !command.InheritedFlags().HasAvailableFlags() && len(command.Commands()) == 0 {
		t.Errorf("%s has no flags and no subcommands", command.CommandPath())
	}
	command.Flags().VisitAll(func(flag *pflag.Flag) {
		if flag.Usage == "" {
			t.Errorf("%s flag --%s has empty usage", command.CommandPath(), flag.Name)
		}
	})
	if len(command.Commands()) == 0 && command.Name() != "help" && command.Name() != "completion" && command.Example == "" {
		t.Errorf("%s Example is empty", command.CommandPath())
	}
	for _, child := range command.Commands() {
		checkCommandMetadata(t, child, append(path, child.Name()))
	}
}

func collectVisibleCommandPaths(command *cobra.Command) [][]string {
	var paths [][]string
	for _, child := range command.Commands() {
		if child.Hidden {
			continue
		}
		path := []string{child.Name()}
		paths = append(paths, path)
		paths = append(paths, collectChildPaths(child, path)...)
	}
	return paths
}

func collectChildPaths(command *cobra.Command, parent []string) [][]string {
	var paths [][]string
	for _, child := range command.Commands() {
		if child.Hidden {
			continue
		}
		path := append(append([]string{}, parent...), child.Name())
		paths = append(paths, path)
		paths = append(paths, collectChildPaths(child, path)...)
	}
	return paths
}
