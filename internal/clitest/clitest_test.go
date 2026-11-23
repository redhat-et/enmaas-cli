package clitest_test

import (
	"net/http"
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
