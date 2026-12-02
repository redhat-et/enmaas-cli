package clitest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rcook/enmaas-cli/internal/cli"
)

type Result struct {
	Stdout string
	Stderr string
	Err    error
}

func Run(t testing.TB, arguments ...string) Result {
	t.Helper()
	isolateEnvironment(t)

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs(arguments)
	err := command.Execute()
	return Result{Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
}

func (result Result) Success(t testing.TB) Result {
	t.Helper()
	if result.Err != nil {
		t.Fatalf("command succeeded = false, error = %v\nstdout:\n%s\nstderr:\n%s", result.Err, result.Stdout, result.Stderr)
	}
	return result
}

func (result Result) Failure(t testing.TB) Result {
	t.Helper()
	if result.Err == nil {
		t.Fatalf("command failed = false\nstdout:\n%s\nstderr:\n%s", result.Stdout, result.Stderr)
	}
	return result
}

func (result Result) Contains(t testing.TB, values ...string) Result {
	t.Helper()
	for _, value := range values {
		errorText := ""
		if result.Err != nil {
			errorText = result.Err.Error()
		}
		if !strings.Contains(result.Stdout, value) && !strings.Contains(result.Stderr, value) && !strings.Contains(errorText, value) {
			t.Fatalf("output does not contain %q\nstdout:\n%s\nstderr:\n%s\nerror:\n%s", value, result.Stdout, result.Stderr, errorText)
		}
	}
	return result
}

func (result Result) JSON(t testing.TB, target any) Result {
	t.Helper()
	if err := json.Unmarshal([]byte(result.Stdout), target); err != nil {
		t.Fatalf("decode stdout JSON: %v\nstdout:\n%s\nstderr:\n%s", err, result.Stdout, result.Stderr)
	}
	return result
}

func NewServer(t testing.TB, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func AssertGolden(t testing.TB, name string, data string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create golden directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatalf("write golden file: %v", err)
		}
		return
	}
	expected, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file: %v", err)
	}
	if string(expected) != data {
		t.Fatalf("golden output changed\npath:\n%s\nwant:\n%s\ngot:\n%s", path, expected, data)
	}
}

func isolateEnvironment(t testing.TB) {
	t.Helper()
	for _, name := range []string{
		"ENMAAS_SERVER",
		"ENMAAS_TOKEN",
		"ENMAAS_USERNAME",
		"ENMAAS_GROUPS",
		"ENMAAS_TENANT",
		"ENMAAS_ORIGIN",
		"ENMAAS_CA_FILE",
		"ENMAAS_TIMEOUT",
	} {
		t.Setenv(name, "")
	}
}
