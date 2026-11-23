//go:build compiled

package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var compiledBinary string

func TestMain(m *testing.M) {
	if path := os.Getenv("ENMAAS_BIN"); path != "" {
		compiledBinary = path
		code := m.Run()
		os.Exit(code)
	}

	dir, err := os.MkdirTemp("", "enmaas-compiled-test-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	compiledBinary = filepath.Join(dir, "enmaas")
	build := exec.Command("go", "build", "-o", compiledBinary, "github.com/rcook/enmaas-cli/cmd/enmaas")
	if output, err := build.CombinedOutput(); err != nil {
		panic(string(output))
	}

	code := m.Run()
	os.Exit(code)
}

func TestCompiledCLI(t *testing.T) {
	t.Run("version", func(t *testing.T) {
		output := runCompiledCLI(t, "--version")
		if !strings.Contains(output, "enmaas version") {
			t.Fatalf("version output = %q", output)
		}
	})

	t.Run("short and long help", func(t *testing.T) {
		shortHelp := runCompiledCLI(t, "-h")
		longHelp := runCompiledCLI(t, "--help")
		for _, expected := range []string{"Usage:", "Available Commands:", "keys", "users", "quota"} {
			if !strings.Contains(shortHelp, expected) {
				t.Fatalf("short help does not contain %q\n%s", expected, shortHelp)
			}
		}
		if shortHelp != longHelp {
			t.Fatalf("short and long help differ\n-h:\n%s\n--help:\n%s", shortHelp, longHelp)
		}
	})
}

func runCompiledCLI(t *testing.T, arguments ...string) string {
	t.Helper()
	command := exec.Command(compiledBinary, arguments...)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		t.Fatalf("run %v: %v\n%s", arguments, err, output.String())
	}
	return output.String()
}
