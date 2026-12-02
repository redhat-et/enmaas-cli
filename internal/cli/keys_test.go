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

func keyServiceServer(t *testing.T, validate func(method string, path string, body []byte)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body := make([]byte, request.ContentLength)
		if request.ContentLength > 0 {
			_, _ = request.Body.Read(body)
		}
		validate(request.Method, request.URL.Path, body)
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodPost && request.URL.Path == "/v1/api-keys":
			writer.WriteHeader(http.StatusCreated)
			_, _ = writer.Write([]byte(`{"key":"sk-oai-secret","keyPrefix":"sk-oai-prefix","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-21T12:00:00Z","ephemeral":false}`))
		case request.Method == http.MethodPost && request.URL.Path == "/v1/api-keys/search":
			_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"key-id","name":"dev","username":"user@example.com","subscription":"","tenant":"models-as-a-service","creationDate":"2026-11-21T12:00:00Z","status":"active","ephemeral":false}],"has_more":false}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v1/api-keys/config":
			_, _ = writer.Write([]byte(`{"max_expiration_days":30,"ephemeral_max_expiration":"1h0m0s"}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v1/api-keys/key-id":
			_, _ = writer.Write([]byte(`{"id":"key-id","name":"dev","username":"user@example.com","subscription":"","tenant":"models-as-a-service","creationDate":"2026-11-21T12:00:00Z","status":"active","ephemeral":false}`))
		case request.Method == http.MethodDelete && request.URL.Path == "/v1/api-keys/key-id":
			_, _ = writer.Write([]byte(`{"id":"key-id","name":"dev","username":"user@example.com","subscription":"","tenant":"models-as-a-service","creationDate":"2026-11-21T12:00:00Z","status":"revoked","ephemeral":false}`))
		case request.URL.Path == "/internal/v1/api-keys/validate":
			_, _ = writer.Write([]byte(`{"valid":true,"keyId":"key-id","username":"user@example.com"}`))
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestKeysCreateCommand(t *testing.T) {
	server := keyServiceServer(t, func(method, path string, body []byte) {
		if method != http.MethodPost || path != "/v1/api-keys" {
			t.Errorf("request = %s %s", method, path)
		}
	})
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev", "--expires-in", "1h", "--label", "team=enmaas"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	output := stdout.String()
	if !strings.Contains(output, "key-id") || !strings.Contains(output, "sk-oai-secret") {
		t.Errorf("output does not contain key details:\n%s", output)
	}
	if strings.Contains(output, "bearer-token") {
		t.Error("output leaked bearer token")
	}
}

func TestKeysCreateCommandJSON(t *testing.T) {
	server := keyServiceServer(t, func(method, path string, body []byte) {})
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	var output struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
	}
	if output.ID != "key-id" || output.Key != "sk-oai-secret" {
		t.Errorf("JSON output = %#v", output)
	}
}

func TestKeysListCommand(t *testing.T) {
	server := keyServiceServer(t, func(method, path string, body []byte) {
		if !strings.Contains(string(body), `"active"`) || !strings.Contains(string(body), `"limit":10`) {
			t.Errorf("search body = %s", body)
		}
	})
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "keys", "list", "--status", "active", "--limit", "10"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "key-id") {
		t.Errorf("output does not contain key:\n%s", stdout.String())
	}
}

func TestKeysConfigCommand(t *testing.T) {
	server := keyServiceServer(t, func(method, path string, body []byte) {
		if method != http.MethodGet || path != "/v1/api-keys/config" {
			t.Errorf("request = %s %s", method, path)
		}
	})
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "keys", "config"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	var output struct {
		MaxExpirationDays      int    `json:"max_expiration_days"`
		EphemeralMaxExpiration string `json:"ephemeral_max_expiration"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
	}
	if output.MaxExpirationDays != 30 || output.EphemeralMaxExpiration != "1h0m0s" {
		t.Errorf("JSON output = %#v", output)
	}
}

func TestKeysGetRevokeAndValidateCommands(t *testing.T) {
	server := keyServiceServer(t, func(method, path string, body []byte) {})
	defer server.Close()

	tests := [][]string{
		{"keys", "get", "key-id"},
		{"keys", "revoke", "key-id"},
		{"keys", "validate", "--key", "sk-oai-secret"},
	}
	for _, args := range tests {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(append([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE"}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("%v Execute() error = %v", args, err)
		}
		if !strings.Contains(stdout.String(), "key-id") {
			t.Errorf("%v output does not contain key-id:\n%s", args, stdout.String())
		}
	}
}

func TestKeysCommandsDoNotSendOrigin(t *testing.T) {
	var createOrigin string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/api-keys" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		createOrigin = request.Header.Get("Origin")
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"key":"sk-oai-secret","keyPrefix":"sk-oai-prefix","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-21T12:00:00Z","ephemeral":false}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "--origin", "https://gateway.example.com:8443", "keys", "create", "--name", "dev"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if createOrigin != "" {
		t.Errorf("keys create sent Origin %q, want none", createOrigin)
	}
}

func TestKeysCreateCommandWithPrivateCA(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	var overTLS bool
	var identityUsername string
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/api-keys" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		overTLS = request.TLS != nil
		identityUsername = request.Header.Get("X-MaaS-Username")
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"key":"sk-oai-secret","keyPrefix":"sk-oai-prefix","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-21T12:00:00Z","ephemeral":false}`))
	}))
	caFile := authority.writePEM(t, "ca.pem")

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "--ca-file", caFile, "keys", "create", "--name", "dev"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !overTLS {
		t.Error("keys create did not use TLS")
	}
	if identityUsername != "user@example.com" {
		t.Errorf("X-MaaS-Username = %q, want the configured identity over TLS", identityUsername)
	}
}

func TestKeysCommandsOmitBearerAuthentication(t *testing.T) {
	var authorization, identityUsername string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/api-keys" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		authorization = request.Header.Get("Authorization")
		identityUsername = request.Header.Get("X-MaaS-Username")
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"key":"sk-oai-secret","keyPrefix":"sk-oai-prefix","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-21T12:00:00Z","ephemeral":false}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "--token", "sk-exported-token", "keys", "create", "--name", "dev"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if authorization != "" {
		t.Errorf("keys create sent Authorization %q, want none: the key service authenticates with trusted identity headers", authorization)
	}
	if identityUsername != "user@example.com" {
		t.Errorf("X-MaaS-Username = %q, want the configured identity", identityUsername)
	}
}
