package cli_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func TestUsersCreateCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/users" {
			t.Errorf("path = %q", request.URL.Path)
		}
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":true,"tags":{"email":"user@example.com"}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "create", "--user-id", "user-id", "--email", "user@example.com", "--first-name", "Given", "--last-name", "Family"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "user-id") || !strings.Contains(stdout.String(), "user@example.com") {
		t.Errorf("output = %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "user-token") {
		t.Error("output leaked token")
	}
}

func TestUsersBulkCreateCommandCreatesKeys(t *testing.T) {
	var users, keys atomic.Int32
	var keyExpiresIn string
	userServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		users.Add(1)
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":true}`))
	}))
	defer userServer.Close()
	keyServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		keys.Add(1)
		var body struct {
			Name      string `json:"name"`
			ExpiresIn string `json:"expiresIn"`
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		keyExpiresIn = body.ExpiresIn
		_, _ = writer.Write([]byte(`{"key":"sk-secret","id":"key-id","name":"` + body.Name + `"}`))
	}))
	defer keyServer.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", userServer.URL, "--token", "user-token", "users", "bulk-create", "--count", "3", "--email-prefix", "cli-bulk", "--create-keys", "--maas-server", keyServer.URL, "--maas-username", "admin", "--maas-groups", "GE"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if users.Load() != 3 || keys.Load() != 3 {
		t.Fatalf("users = %d, keys = %d, want 3 and 3", users.Load(), keys.Load())
	}
	if keyExpiresIn != "30d" {
		t.Errorf("keyExpiresIn = %q, want 30d", keyExpiresIn)
	}
	if !strings.Contains(stdout.String(), "created_users=3") || !strings.Contains(stdout.String(), "created_keys=3") {
		t.Errorf("output = %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "sk-secret") {
		t.Error("output leaked generated key")
	}
}

func TestUsersProvisionCommandUsesManagementContract(t *testing.T) {
	var request struct {
		Subject string `json:"subject"`
		Name    string `json:"name"`
		Role    string `json:"role"`
		Active  *bool  `json:"active"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPut || req.URL.Path != "/api/v1/management/users" {
			t.Errorf("request = %s %s", req.Method, req.URL.Path)
		}
		if req.Header.Get("Authorization") != "Bearer management-token" {
			t.Errorf("Authorization header missing")
		}
		_ = json.NewDecoder(req.Body).Decode(&request)
		_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"super_admin","active":true,"tags":{"email":"octo-claw@example.com"}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw", "--role", "super_admin", "--active"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if request.Subject != "octo-claw" || request.Name != "Octo Claw" || request.Role != "super_admin" || request.Active == nil || !*request.Active {
		t.Errorf("request = %#v", request)
	}
	if !strings.Contains(stdout.String(), "user-id") || !strings.Contains(stdout.String(), "super_admin") {
		t.Errorf("output = %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "management-token") {
		t.Error("output leaked management token")
	}
}

func TestUsersDeactivateCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete || request.URL.Path != "/api/v1/users/user-id" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":false,"tags":{}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "deactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "user-id") || !strings.Contains(stdout.String(), "false") {
		t.Errorf("output = %q", stdout.String())
	}
}

func TestUsersListCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/users" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		if request.URL.Query().Get("limit") != "10" || request.URL.Query().Get("offset") != "20" || request.URL.Query().Get("include_inactive") != "true" {
			t.Errorf("query = %s", request.URL.RawQuery)
		}
		_, _ = writer.Write([]byte(`{"users":[{"user_id":"user-id","active":true,"tags":{"email":"user@example.com"}}],"next_page":null}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "list", "--limit", "10", "--offset", "20", "--include-inactive"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "user-id") || !strings.Contains(stdout.String(), "user@example.com") {
		t.Errorf("output = %q", stdout.String())
	}
}

func TestUsersReactivateCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/users/user-id/reactivate" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":true,"tags":{}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "reactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "user-id") || !strings.Contains(stdout.String(), "true") {
		t.Errorf("output = %q", stdout.String())
	}
}

func TestQuotaSetCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"default_monthly_tokens":10000000000,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var policy struct {
		DefaultMonthlyUSD float64 `json:"default_monthly_usd"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &policy); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if policy.DefaultMonthlyUSD != 100 {
		t.Errorf("policy = %#v", policy)
	}
}
