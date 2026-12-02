package cli_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func meteringServer(t *testing.T, validate func(method, path string, body []byte)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body := make([]byte, request.ContentLength)
		if request.ContentLength > 0 {
			_, _ = request.Body.Read(body)
		}
		validate(request.Method, request.URL.Path, body)
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/health", "/ready":
			_, _ = writer.Write([]byte(`{}`))
		case "/api/v1/usage/users/user@example.com":
			_, _ = writer.Write([]byte(`{"username":"user@example.com","month":"2026-11","asOf":"2026-11-21T12:00:00Z","totals":{"requests":3,"totalTokens":100,"estimatedCostUsd":0.25},"models":[]}`))
		case "/api/v1/usage/reports":
			_, _ = writer.Write([]byte(`{"from":"2026-11-01T00:00:00Z","to":"2026-11-02T00:00:00Z","as_of":"2026-11-21T12:00:00Z","users":[],"missing_user_ids":[]}`))
		case "/api/v1/models":
			_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o","owned_by":"openai"}]}`))
		case "/api/v2/policy/decide":
			_, _ = writer.Write([]byte(`{"decisionId":"decision-id","tenant":"tenant-id","subjectId":"subject-id","action":"invoke","decision":"allow","reason":"allowed","policyVersion":1,"allowedModels":null,"latencyMs":1,"evaluatedAt":"2026-11-21T12:00:00Z"}`))
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestHealthAndReadyCommands(t *testing.T) {
	server := meteringServer(t, func(method, path string, body []byte) {})
	defer server.Close()

	for _, args := range [][]string{{"health"}, {"ready"}} {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(append([]string{"--server", server.URL}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("%v Execute() error = %v", args, err)
		}
		if !strings.Contains(stdout.String(), "ok") {
			t.Errorf("%v output = %q", args, stdout.String())
		}
	}
}

func TestUsageCommands(t *testing.T) {
	server := meteringServer(t, func(method, path string, body []byte) {
		if path == "/api/v1/usage/reports" && !strings.Contains(string(body), `"user_ids"`) {
			t.Errorf("usage report body = %s", body)
		}
	})
	defer server.Close()

	tests := [][]string{
		{"usage", "user", "user@example.com"},
		{"usage", "report", "--user-id", "123e4567-e89b-12d3-a456-426614174000", "--from", "2026-11-01T00:00:00Z", "--to", "2026-11-02T00:00:00Z"},
	}
	for _, args := range tests {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(append([]string{"--server", server.URL}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("%v Execute() error = %v", args, err)
		}
		if !strings.Contains(stdout.String(), "usage") && !strings.Contains(stdout.String(), "2026-11") {
			t.Errorf("%v output = %q", args, stdout.String())
		}
	}
}

func TestUsageUserCommandJSON(t *testing.T) {
	server := meteringServer(t, func(method, path string, body []byte) {})
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "usage", "user", "user@example.com"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var output struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if output.Username != "user@example.com" {
		t.Errorf("output = %#v", output)
	}
}

func TestModelsAndPolicyCommands(t *testing.T) {
	server := meteringServer(t, func(method, path string, body []byte) {})
	defer server.Close()

	tests := [][]string{
		{"models", "list"},
		{"policy", "decide", "--subject-id", "123e4567-e89b-12d3-a456-426614174000", "--model", "gpt-4o", "--action", "invoke", "--tenant", "default"},
	}
	for _, args := range tests {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(append([]string{"--server", server.URL}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("%v Execute() error = %v", args, err)
		}
		if !strings.Contains(stdout.String(), "gpt-4o") && !strings.Contains(stdout.String(), "allow") {
			t.Errorf("%v output = %q", args, stdout.String())
		}
	}
}

func TestHealthAndReadyOmitBearerCredentials(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		authorization = request.Header.Get("Authorization")
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	for _, name := range []string{"health", "ready"} {
		t.Run("explicit --token with "+name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", "sk-explicit-token", name})
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if authorization != "" {
				t.Errorf("%s sent Authorization %q to an unauthenticated endpoint", name, authorization)
			}
		})
	}

	t.Run("environment token with health", func(t *testing.T) {
		t.Setenv("ENMAAS_TOKEN", "sk-env-token")
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "health"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if authorization != "" {
			t.Errorf("health sent Authorization %q to an unauthenticated endpoint", authorization)
		}
	})

	t.Run("partner operations retain the bearer token", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--token", "sk-partner-token", "models", "list"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if authorization != "Bearer sk-partner-token" {
			t.Errorf("Authorization = %q, want the partner bearer token", authorization)
		}
	})
}
