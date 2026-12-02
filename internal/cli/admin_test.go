package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	for _, tc := range []struct {
		legacy bool
		prefix string
	}{{false, "cli-bulk"}, {true, "cli-bulk"}, {false, "TeamA"}} {
		legacy := tc.legacy
		t.Run(fmt.Sprintf("%s_legacy_flags_%t", tc.prefix, legacy), func(t *testing.T) {
			var mu sync.Mutex
			users := map[string]string{}
			minted := map[string]bool{}
			var directCalls atomic.Int32
			direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				directCalls.Add(1)
				http.Error(w, "must not mint directly", 500)
			}))
			defer direct.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer user-token" {
					t.Error("missing partner POST authentication")
				}
				if r.Header.Get("X-MaaS-Username") != "" || r.Header.Get("X-MaaS-Group") != "" {
					t.Error("caller identity forwarded to partner endpoint")
				}
				if r.URL.Path == "/api/v1/users" {
					var body struct {
						UserID string         `json:"user_id"`
						Tags   map[string]any `json:"tags"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					users[body.UserID], _ = body.Tags["email"].(string)
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(map[string]any{"user_id": body.UserID, "active": true, "tags": body.Tags})
					return
				}
				id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/users/"), "/keys")
				email, ok := users[id]
				if !ok || !strings.HasSuffix(r.URL.Path, "/keys") {
					t.Errorf("unexpected key route %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				name, _ := body["name"].(string)
				if len(body) != 1 || !strings.HasPrefix(name, "enmaas-cli-") {
					t.Errorf("key body = %#v", body)
				}
				if minted[id] {
					t.Error("duplicate key mint")
				}
				minted[id] = true
				_ = json.NewEncoder(w).Encode(map[string]any{"key": "sk-secret", "id": "key-" + id, "name": name, "username": email, "status": "active"})
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			args := []string{"--json", "--server", server.URL, "--token", "user-token", "users", "bulk-create", "--count", "3", "--email-prefix", tc.prefix, "--create-keys"}
			if legacy {
				args = append(args, "--maas-server", direct.URL, "--maas-username", "admin", "--maas-groups", "GE")
			}
			command.SetArgs(args)
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(users) != 3 || len(minted) != 3 || directCalls.Load() != 0 {
				t.Fatalf("users=%d partner keys=%d direct calls=%d", len(users), len(minted), directCalls.Load())
			}
			var result struct {
				Users int `json:"created_users"`
				Keys  int `json:"created_keys"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Users != 3 || result.Keys != 3 {
				t.Errorf("invalid result: %s", stdout.String())
			}
			for _, secret := range []string{"sk-secret", "user-token"} {
				if strings.Contains(stdout.String()+stderr.String(), secret) {
					t.Error("output leaked secret")
				}
			}
		})
	}
}

func TestUsersBulkCreateKeyFailureDoesNotFallBack(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var users, keys, directCalls atomic.Int32
			direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { directCalls.Add(1) }))
			defer direct.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/users" {
					users.Add(1)
					w.WriteHeader(201)
					_, _ = w.Write([]byte(`{"user_id":"user-id","active":true}`))
					return
				}
				keys.Add(1)
				http.Error(w, "key mint unavailable", status)
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "bulk-create", "--count", "2", "--create-keys", "--maas-server", direct.URL, "--maas-username", "admin", "--maas-groups", "GE"})
			if err := command.Execute(); err == nil {
				t.Fatal("unavailable partner mint reported success")
			}
			if users.Load() != 1 || keys.Load() != 1 || directCalls.Load() != 0 || stdout.Len() != 0 {
				t.Fatalf("users=%d partner=%d direct=%d stdout=%q", users.Load(), keys.Load(), directCalls.Load(), stdout.String())
			}
		})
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

func TestUsersBulkCreateRejectsMismatchedKeyResponse(t *testing.T) {
	for _, field := range []string{"id", "name", "username", "key"} {
		t.Run(field, func(t *testing.T) {
			var email string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/users" {
					var body struct {
						Tags map[string]any `json:"tags"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					email, _ = body.Tags["email"].(string)
					_, _ = w.Write([]byte(`{"active":true}`))
					return
				}
				var body struct {
					Name string `json:"name"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				value := map[string]string{"id": "key-id", "name": body.Name, "username": email, "key": "sk-secret"}
				if field == "username" {
					value[field] = "admin"
				} else {
					value[field] = ""
				}
				_ = json.NewEncoder(w).Encode(value)
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			cmd := cli.NewRootCommand(&stdout, &stderr)
			cmd.SetArgs([]string{"--server", server.URL, "--token", "partner-token", "users", "bulk-create", "--create-keys"})
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "mismatched response") {
				t.Fatal("invalid ownership/metadata reported success")
			}
			if stdout.Len() != 0 || strings.Contains(err.Error()+stderr.String(), "sk-secret") {
				t.Error("failure emitted result or secret")
			}
		})
	}
}

func TestUsersBulkCreateWithoutKeys(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/users" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"user_id":"user-id","active":true}`))
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	cmd := cli.NewRootCommand(&stdout, &stderr)
	cmd.SetArgs([]string{"--server", server.URL, "--token", "partner-token", "users", "bulk-create", "--count", "2"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || !strings.Contains(stdout.String(), "created_keys=0") {
		t.Error("user-only bulk creation changed")
	}
}
