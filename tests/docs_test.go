package tests

import (
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func TestCLIReferenceDocumentsEveryCommand(t *testing.T) {
	content, err := os.ReadFile("../docs/cli-reference.md")
	if err != nil {
		t.Fatalf("read CLI reference: %v", err)
	}
	root := cli.NewRootCommand(nil, nil)
	for _, path := range append([]string{"enmaas"}, collectCommandPaths(root)...) {
		if !strings.Contains(string(content), "### "+path) {
			t.Errorf("CLI reference does not document %s", path)
		}
	}
}

func TestCLIReferenceDocumentsEveryCustomFlag(t *testing.T) {
	content, err := os.ReadFile("../docs/cli-reference.md")
	if err != nil {
		t.Fatalf("read CLI reference: %v", err)
	}
	root := cli.NewRootCommand(nil, nil)
	checkDocumentedFlags(t, root, string(content))
}

func TestTestingGuideDocumentsFramework(t *testing.T) {
	content, err := os.ReadFile("../docs/testing.md")
	if err != nil {
		t.Fatalf("read testing guide: %v", err)
	}
	for _, expected := range []string{"internal/clitest", "test-unit", "test-help", "test-golden", "test-compiled", "UPDATE_GOLDEN=1"} {
		if !strings.Contains(string(content), expected) {
			t.Errorf("testing guide does not document %s", expected)
		}
	}
}

func TestREADMELinksDocumentation(t *testing.T) {
	content, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatalf("read README: %v", err)
	}
	for _, expected := range []string{"docs/cli-reference.md", "docs/testing.md"} {
		if !strings.Contains(string(content), expected) {
			t.Errorf("README does not link %s", expected)
		}
	}
}

func collectCommandPaths(command *cobra.Command) []string {
	var paths []string
	for _, child := range command.Commands() {
		if child.Hidden {
			continue
		}
		paths = append(paths, child.CommandPath())
		paths = append(paths, collectCommandPaths(child)...)
	}
	return paths
}

func checkDocumentedFlags(t *testing.T, command *cobra.Command, content string) {
	t.Helper()
	if command.Name() == "help" || command.Name() == "completion" {
		return
	}
	command.LocalFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.Name == "help" {
			return
		}
		if !strings.Contains(content, "--"+flag.Name) {
			t.Errorf("%s flag --%s is not documented", command.CommandPath(), flag.Name)
		}
	})
	for _, child := range command.Commands() {
		checkDocumentedFlags(t, child, content)
	}
}
