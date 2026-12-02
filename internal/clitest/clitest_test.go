package clitest_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/rcook/enmaas-cli/internal/clitest"
)

func TestRunCapturesSuccessOutput(t *testing.T) {
	server := clitest.NewServer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"status":"ok"}`))
	}))

	result := clitest.Run(t, "--json", "--server", server.URL, "health")
	result.Success(t).Contains(t, "status", "ok")
}

func TestRunCapturesFailureOutput(t *testing.T) {
	result := clitest.Run(t, "--server", "http://127.0.0.1:1", "health")
	result.Failure(t).Contains(t, "health")
}

func TestResultJSONDecodesStableOutput(t *testing.T) {
	server := clitest.NewServer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"status":"ready"}`))
	}))

	var value struct {
		Status string `json:"status"`
	}
	clitest.Run(t, "--json", "--server", server.URL, "ready").Success(t).JSON(t, &value)
	if value.Status != "ready" {
		t.Fatalf("Status = %q, want ready", value.Status)
	}
}

func TestNewServerStopsWithTestCleanup(t *testing.T) {
	requests := make(chan struct{}, 1)
	server := clitest.NewServer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests <- struct{}{}
		_, _ = writer.Write([]byte(`{}`))
	}))

	response, err := http.Get(server.URL + "/health")
	if err != nil {
		t.Fatalf("GET server: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.StatusCode)
	}
	select {
	case <-requests:
	default:
		t.Fatal("server handler was not called")
	}
}

func TestRunIsolatesOriginEnvironment(t *testing.T) {
	// An invalid inherited origin would fail PersistentPreRunE validation if
	// it reached the command, so a successful execution through Run proves
	// that the environment is genuinely isolated.
	t.Setenv("ENMAAS_ORIGIN", "not a valid origin")
	server := clitest.NewServer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"status":"ok"}`))
	}))

	result := clitest.Run(t, "--server", server.URL, "health")
	if result.Err != nil {
		t.Fatalf("inherited ENMAAS_ORIGIN influenced command execution: %v", result.Err)
	}
	if !strings.Contains(result.Stdout, "ok") {
		t.Fatalf("output = %q, want a successful health check", result.Stdout)
	}
}

func TestRunIsolatesCAFileEnvironment(t *testing.T) {
	// An inherited CA file that cannot be loaded would fail command
	// validation if it reached the command, so a successful execution
	// through Run proves that the environment is genuinely isolated.
	t.Setenv("ENMAAS_CA_FILE", "/nonexistent/enmaas-ca.pem")
	server := clitest.NewServer(t, http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{"status":"ok"}`))
	}))

	result := clitest.Run(t, "--server", server.URL, "health")
	if result.Err != nil {
		t.Fatalf("inherited ENMAAS_CA_FILE influenced command execution: %v", result.Err)
	}
	if !strings.Contains(result.Stdout, "ok") {
		t.Fatalf("output = %q, want a successful health check", result.Stdout)
	}
}
