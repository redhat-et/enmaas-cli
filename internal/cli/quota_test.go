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

func TestQuotaMeCommandUsesCallerSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			if err := request.ParseForm(); err != nil || request.Form.Get("api_key") != "maas-key" {
				t.Errorf("login form = %v", request.Form)
			}
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			if request.Header.Get("Cookie") != "metering_session=session-value" {
				t.Errorf("Cookie = %q", request.Header.Get("Cookie"))
			}
			_, _ = writer.Write([]byte(`{
				"overview":{"total_requests":0,"total_tokens":0,"total_cost_usd":0},
				"quota":{
					"username":"user@example.com",
					"enforced":true,
					"limit_usd":100,
					"spent_usd":25,
					"token_limit":1000,
					"month":"2026-11",
					"month_ends":"2026-12-01T00:00:00Z",
					"denials_this_month":1
				}
			}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "--username", "other-user@example.com", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	output := stdout.String()
	for _, expected := range []string{"user@example.com", "$100.00", "$25.00", "1000", "2026-12-01T00:00:00Z", "1"} {
		if !strings.Contains(output, expected) {
			t.Errorf("output does not contain %q\n%s", expected, output)
		}
	}
	if strings.Contains(output, "maas-key") {
		t.Error("output leaked API key")
	}
}

func TestQuotaMeCommandEmitsOnlyQuotaJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"overview":{"total_requests":9},"quota":{"username":"user@example.com","limit_usd":100,"spent_usd":25}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if _, present := value["overview"]; present {
		t.Errorf("JSON includes overview: %#v", value)
	}
	if value["username"] != "user@example.com" || value["limit_usd"] != float64(100) || value["spent_usd"] != float64(25) {
		t.Errorf("JSON = %#v", value)
	}
}

func TestQuotaMeCommandRequiresToken(t *testing.T) {
	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"quota", "me"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want missing token error")
	}
	if !strings.Contains(err.Error(), "--token or ENMAAS_TOKEN is required") {
		t.Errorf("Execute() error = %v", err)
	}
}

func TestQuotaGetCommandUsesAdminEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			if request.Method != http.MethodGet || request.Header.Get("Cookie") != "metering_session=session-value" {
				t.Errorf("admin request = %s %s, Cookie = %q", request.Method, request.URL.Path, request.Header.Get("Cookie"))
			}
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"default_monthly_tokens":10000000000,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "admin-key", "quota", "get"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var policy struct {
		DefaultMonthlyUSD    float64 `json:"default_monthly_usd"`
		DefaultMonthlyTokens int64   `json:"default_monthly_tokens"`
		Enforced             bool    `json:"enforced"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &policy); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if policy.DefaultMonthlyUSD != 100 || policy.DefaultMonthlyTokens != 10000000000 || !policy.Enforced {
		t.Errorf("policy = %#v", policy)
	}
}

func TestQuotaGetCommandSurfacesAuthorizationFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			http.Error(writer, "forbidden", http.StatusForbidden)
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-key", "quota", "get"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want authorization failure")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("Execute() error = %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no policy output", stdout.String())
	}
}
