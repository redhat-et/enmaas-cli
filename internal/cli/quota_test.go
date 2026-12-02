package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rcook/enmaas-cli/internal/cli"
)

const quotaMeFixtureFields = `"username":"user@example.com","limit_usd":100,"spent_usd":25,"base_usd":100,"enforced":true,"exempt":false,
	"month":"2026-11","month_ends":"2026-12-01T00:00:00Z","denials_this_month":0`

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
					"exempt":false,
					"base_usd":100,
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
			_, _ = writer.Write([]byte(`{"overview":{"total_requests":9},"quota":{` + quotaMeFixtureFields + `}}`))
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

func TestQuotaCommandsRejectPositionalArguments(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		case "/api/v1/admin/safety-net":
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	tests := [][]string{
		{"quota", "set", "user@example.com", "--monthly-usd", "100"},
		{"quota", "set", "--monthly-usd", "100", "user@example.com"},
		{"quota", "get", "user@example.com"},
		{"quota", "me", "user@example.com"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "maas-key"}, args...))
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want a positional-argument rejection")
			}
			if requests != 0 {
				t.Errorf("invalid invocation initiated %d HTTP request(s), including session login", requests)
			}
		})
	}

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() valid invocation error = %v", err)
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

func TestQuotaCommandsSendConfiguredOrigin(t *testing.T) {
	const configuredOrigin = "https://Gateway.Example.Com:8443"
	var loginOrigin, summaryOrigin, safetyNetOrigin string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if fetchSite := request.Header.Get("Sec-Fetch-Site"); fetchSite != "" {
			t.Errorf("%s Sec-Fetch-Site = %q with explicit management origin, want none", request.URL.Path, fetchSite)
		}
		switch request.URL.Path {
		case "/login":
			loginOrigin = request.Header.Get("Origin")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			summaryOrigin = request.Header.Get("Origin")
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		case "/api/v1/admin/safety-net":
			safetyNetOrigin = request.Header.Get("Origin")
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"default_monthly_tokens":10000000000,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "--origin", configuredOrigin, "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != configuredOrigin {
		t.Errorf("login Origin = %q, want %q sent verbatim", loginOrigin, configuredOrigin)
	}
	if summaryOrigin != "" {
		t.Errorf("usage summary Origin = %q, want none", summaryOrigin)
	}

	loginOrigin = ""
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "--origin", configuredOrigin, "quota", "set", "--monthly-usd", "100"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != configuredOrigin {
		t.Errorf("login Origin = %q, want %q sent verbatim", loginOrigin, configuredOrigin)
	}
	if safetyNetOrigin != configuredOrigin {
		t.Errorf("safety-net Origin = %q, want %q sent verbatim", safetyNetOrigin, configuredOrigin)
	}
}

func TestQuotaCommandsDeriveOriginWhenUnconfigured(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "")
	if err := os.Unsetenv("ENMAAS_ORIGIN"); err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if origin := request.Header.Get("Origin"); origin != server.URL {
			t.Errorf("%s Origin = %q, want server origin %q", request.URL.Path, origin, server.URL)
		}
		if fetchSite := request.Header.Get("Sec-Fetch-Site"); fetchSite != "same-origin" {
			t.Errorf("%s Sec-Fetch-Site = %q, want same-origin", request.URL.Path, fetchSite)
		}
		switch request.URL.Path {
		case "/metering/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/metering/api/v1/admin/safety-net":
			if cookie := request.Header.Get("Cookie"); cookie != "metering_session=session-value" {
				t.Errorf("safety-net Cookie = %q, want metering session", cookie)
			}
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL + "/metering", "--token", "maas-key", "quota", "get"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestQuotaCommandsOmitOriginWhenEnvironmentIsEmpty(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "")
	var loginOrigin, summaryOrigin, safetyNetOrigin string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			loginOrigin = request.Header.Get("Origin")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			summaryOrigin = request.Header.Get("Origin")
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		case "/api/v1/admin/safety-net":
			safetyNetOrigin = request.Header.Get("Origin")
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"default_monthly_tokens":10000000000,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	for name, origin := range map[string]string{
		"login":     loginOrigin,
		"summary":   summaryOrigin,
		"safetyNet": safetyNetOrigin,
	} {
		if origin != "" {
			t.Errorf("%s Origin = %q, want none when unset", name, origin)
		}
	}
}

func TestQuotaOriginEnvironmentVariableAndFlagPrecedence(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "https://env.example.com:8443")
	var loginOrigin string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			loginOrigin = request.Header.Get("Origin")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != "https://env.example.com:8443" {
		t.Errorf("login Origin = %q, want the environment origin", loginOrigin)
	}

	loginOrigin = ""
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "--origin", "https://flag.example.com:8443", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != "https://flag.example.com:8443" {
		t.Errorf("login Origin = %q, want the flag origin to take precedence", loginOrigin)
	}
}

func TestQuotaSetOriginNotForwardedThroughRedirects(t *testing.T) {
	redirectedRequests := 0
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		redirectedRequests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer target.Close()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			http.Redirect(writer, request, target.URL+"/sink", http.StatusFound)
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "--origin", "https://gateway.example.com:8443", "quota", "set", "--monthly-usd", "100"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the redirect surfaced as an error")
	}
	if !strings.Contains(err.Error(), "302") {
		t.Errorf("Execute() error = %v, want a 302 status", err)
	}
	if redirectedRequests != 0 {
		t.Errorf("redirect was followed to the target with %d request(s), want no follow", redirectedRequests)
	}
}

func TestQuotaOriginEnvironmentPreservedVerbatim(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "https://Env.Example.Com:8443")
	var loginOrigin string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			loginOrigin = request.Header.Get("Origin")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != "https://Env.Example.Com:8443" {
		t.Errorf("login Origin = %q, want the environment value preserved verbatim", loginOrigin)
	}
}

func TestQuotaOriginEmptyFlagOverridesEnvironment(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "https://env.example.com:8443")
	var loginOrigin string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			loginOrigin = request.Header.Get("Origin")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "--origin", "", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != "" {
		t.Errorf("login Origin = %q, want none after an explicit empty --origin override", loginOrigin)
	}
}

func TestQuotaTokenEnvironmentStillResolves(t *testing.T) {
	t.Setenv("ENMAAS_TOKEN", "maas-key")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			if err := request.ParseForm(); err != nil || request.Form.Get("api_key") != "maas-key" {
				t.Errorf("login form = %v", request.Form)
			}
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
}

func TestQuotaWorkflowWithPrivateCA(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	var loginOrigin, summaryCookie string
	var summaryOverTLS bool
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			loginOrigin = request.Header.Get("Origin")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			summaryOverTLS = request.TLS != nil
			summaryCookie = request.Header.Get("Cookie")
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	caFile := authority.writePEM(t, "ca.pem")

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "--origin", "https://gateway.example.com:8443", "--ca-file", caFile, "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if loginOrigin != "https://gateway.example.com:8443" {
		t.Errorf("login Origin = %q, want the configured origin over TLS", loginOrigin)
	}
	if !summaryOverTLS {
		t.Error("usage summary request did not use TLS")
	}
	if summaryCookie != "metering_session=session-value" {
		t.Errorf("summary Cookie = %q, want the session cookie", summaryCookie)
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err == nil || !strings.Contains(err.Error(), "tls certificate verification failed") {
		t.Fatalf("Execute() without --ca-file = %v, want a TLS certificate verification failure", err)
	}
}

func TestQuotaSetRedirectProtectionWithPrivateCA(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	redirectedRequests := 0
	target := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		redirectedRequests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			http.Redirect(writer, request, target.URL+"/sink", http.StatusFound)
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	caFile := authority.writePEM(t, "ca.pem")

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "--origin", "https://gateway.example.com:8443", "--ca-file", caFile, "quota", "set", "--monthly-usd", "100"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the redirect surfaced as an error")
	}
	if !strings.Contains(err.Error(), "302") {
		t.Errorf("Execute() error = %v, want a 302 status", err)
	}
	if redirectedRequests != 0 {
		t.Errorf("redirect was followed to the target with %d request(s), want no follow", redirectedRequests)
	}
}

func TestQuotaCommandsOmitBearerAuthentication(t *testing.T) {
	var loginAuthorization, summaryAuthorization, safetyNetAuthorization string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			loginAuthorization = request.Header.Get("Authorization")
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			summaryAuthorization = request.Header.Get("Authorization")
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		case "/api/v1/admin/safety-net":
			safetyNetAuthorization = request.Header.Get("Authorization")
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	for name, authorization := range map[string]string{
		"login":     loginAuthorization,
		"summary":   summaryAuthorization,
		"safetyNet": safetyNetAuthorization,
	} {
		if authorization != "" {
			t.Errorf("%s request sent Authorization %q, want none: quota sessions authenticate with the login form and session cookie", name, authorization)
		}
	}
}

func TestQuotaGetCommandOmittedTokenPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "get"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Monthly token quota: unavailable") {
		t.Errorf("output does not report the token quota as unavailable:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "Monthly token quota: 0") {
		t.Errorf("output invents a zero token quota:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "get"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, present := value["default_monthly_tokens"]; present {
		t.Errorf("JSON invents default_monthly_tokens: %#v", value)
	}
}

func TestQuotaGetCommandExplicitZeroTokenPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"default_monthly_tokens":0,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "get"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Monthly token quota: 0") {
		t.Errorf("output does not preserve the explicit zero token quota:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "get"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if value["default_monthly_tokens"] != float64(0) {
		t.Errorf("default_monthly_tokens = %#v, want an explicit zero", value["default_monthly_tokens"])
	}
}

func TestQuotaMeCommandOmittedTokenLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Monthly token limit: unavailable") {
		t.Errorf("output does not report the token limit as unavailable:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, present := value["token_limit"]; present {
		t.Errorf("JSON invents token_limit: %#v", value)
	}
}

func TestQuotaSetCommandMutationFieldHandling(t *testing.T) {
	for _, tc := range []struct {
		name, usd, tokens, policy, output string
	}{
		{"USD only on older backend", "100", "", `{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`, `"allowed_over_limit_models": []`},
		{"explicit zero tokens", "100", "0", `{"default_monthly_usd":100,"default_monthly_tokens":0,"enforced":false,"allowed_over_limit_models":[]}`, `"default_monthly_tokens": 0`},
		{"positive tokens", "100", "5000", `{"default_monthly_usd":100,"default_monthly_tokens":5000,"enforced":true,"allowed_over_limit_models":["fixture"]}`, `"default_monthly_tokens": 5000`},
		{"half cent rounds up", "1.005", "", `{"default_monthly_usd":1.01,"enforced":true,"allowed_over_limit_models":[]}`, `"default_monthly_usd": 1.01`},
		{"below half cent rounds down", "1.0049", "", `{"default_monthly_usd":1.00,"enforced":false,"allowed_over_limit_models":null}`, `"allowed_over_limit_models": null`},
		{"positive subcent rounds to zero", "0.004", "", `{"default_monthly_usd":0,"enforced":false,"allowed_over_limit_models":[]}`, `"default_monthly_usd": 0`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var puts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch {
				case request.Method == http.MethodPost && request.URL.Path == "/login":
					http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
					writer.WriteHeader(http.StatusFound)
				case request.Method == http.MethodPut && request.URL.Path == "/api/v1/admin/safety-net":
					puts.Add(1)
					var update map[string]json.Number
					err := json.NewDecoder(request.Body).Decode(&update)
					tokens, sendsTokens := update["default_monthly_tokens"]
					if err != nil || update["default_monthly_usd"].String() != tc.usd ||
						sendsTokens != (tc.tokens != "") || tokens.String() != tc.tokens {
						t.Errorf("unexpected quota update payload: %v", update)
					}
					_, _ = writer.Write([]byte(tc.policy))
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			args := []string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", tc.usd}
			if tc.tokens != "" {
				args = append(args, "--monthly-tokens", tc.tokens)
			}
			command.SetArgs(args)
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error: %v", err)
			}
			if puts.Load() != 1 || !strings.Contains(stdout.String(), tc.output) {
				t.Errorf("PUT count = %d, output = %q, want one PUT and %q", puts.Load(), stdout.String(), tc.output)
			}
		})
	}
}

func TestQuotaSetCommandRequiresPolicyConfirmation(t *testing.T) {
	const session = "synthetic-quota-confirmation-session"
	for _, tc := range []struct {
		name, body, detail string
		status             int
		truncated          bool
	}{
		{name: "empty 200"},
		{name: "empty 204", status: http.StatusNoContent},
		{name: "JSON null", body: `null`},
		{name: "empty object", body: `{}`},
		{name: "malformed JSON", body: `{"default_monthly_usd":`},
		{name: "USD absent", body: `{"default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "USD null", body: `{"default_monthly_usd":null,"default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "USD wrong type", body: `{"default_monthly_usd":"100","default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "USD mismatched", body: `{"default_monthly_usd":100.01,"default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "USD has unconfirmed extra precision", body: `{"default_monthly_usd":100.000000000000001,"default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "token absent", body: `{"default_monthly_usd":100,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "token null", body: `{"default_monthly_usd":100,"default_monthly_tokens":null,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "token mismatch", body: `{"default_monthly_usd":100,"default_monthly_tokens":4999,"enforced":false,"allowed_over_limit_models":[]}`},
		{name: "enforcement absent", body: `{"default_monthly_usd":100,"default_monthly_tokens":5000,"allowed_over_limit_models":[]}`},
		{name: "enforcement null", body: `{"default_monthly_usd":100,"default_monthly_tokens":5000,"enforced":null,"allowed_over_limit_models":[]}`},
		{name: "enforcement wrong type", body: `{"default_monthly_usd":100,"default_monthly_tokens":5000,"enforced":0,"allowed_over_limit_models":[]}`},
		{name: "model list absent", body: `{"default_monthly_usd":100,"default_monthly_tokens":5000,"enforced":false}`},
		{name: "model list wrong type", body: `{"default_monthly_usd":100,"default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":{}}`},
		{name: "model list null element", body: `{"default_monthly_usd":100,"default_monthly_tokens":5000,"enforced":false,"allowed_over_limit_models":[null]}`},
		{name: "readback failure mapped to 400", status: 400, body: "policy readback failed for " + session, detail: "400: policy readback failed for [redacted]"},
		{name: "server failure", status: 500, body: "upstream error", detail: "500: upstream error"},
		{name: "truncated response", body: `{"default_monthly_usd":`, truncated: true, detail: "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var puts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch {
				case request.Method == http.MethodPost && request.URL.Path == "/login":
					http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: session})
					writer.WriteHeader(http.StatusFound)
				case request.Method == http.MethodPut && request.URL.Path == "/api/v1/admin/safety-net":
					puts.Add(1)
					if tc.truncated {
						writer.Header().Set("Content-Length", fmt.Sprint(len(tc.body)+10))
					}
					if tc.status != 0 {
						writer.WriteHeader(tc.status)
					}
					_, _ = writer.Write([]byte(tc.body))
				default:
					t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100", "--monthly-tokens", "5000"})
			err := command.Execute()
			if err == nil {
				t.Errorf("unconfirmed write returned success: %s", stdout.String())
			} else if !strings.Contains(err.Error(), "could not confirm quota policy update") ||
				!strings.Contains(err.Error(), "enmaas quota get") || !strings.Contains(err.Error(), tc.detail) ||
				strings.Contains(err.Error(), session) {
				t.Errorf("missing redacted reconciliation diagnostic: %v", err)
			}
			if puts.Load() != 1 || stdout.Len() != 0 {
				t.Errorf("PUT count = %d, output = %q, want exactly one PUT and no policy output", puts.Load(), stdout.String())
			}
		})
	}
}

func TestQuotaSetCommandUnsupportedTokenFieldFailsOnce(t *testing.T) {
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			puts++
			body, _ := io.ReadAll(request.Body)
			if strings.Contains(string(body), "default_monthly_tokens") {
				http.Error(writer, `{"error":"unknown field default_monthly_tokens"}`, http.StatusBadRequest)
				return
			}
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100", "--monthly-tokens", "5000"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the unsupported field to fail")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Errorf("Execute() error = %v, want the 400 status surfaced", err)
	}
	if puts != 1 {
		t.Errorf("mutation attempts = %d, want exactly one request with no silent retry", puts)
	}
}

func TestQuotaSetCommandValidatesInputBeforeLogin(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	tests := [][]string{
		{"--monthly-usd", "100", "--monthly-tokens", "-5"},
		{"--monthly-usd", "NaN"},
		{"--monthly-usd", "Inf"},
		{"--monthly-usd", "-1"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "maas-key", "quota", "set"}, args...))
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want an input validation error")
			}
			if requests != 0 {
				t.Errorf("invalid input initiated %d HTTP request(s), including session login", requests)
			}
		})
	}
}

func TestQuotaLoginErrorRedactsAPIKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "authentication failed for key maas-secret-key", http.StatusForbidden)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-secret-key", "quota", "me"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want a login failure")
	}
	if strings.Contains(err.Error(), "maas-secret-key") {
		t.Errorf("Execute() error leaked the API key: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("Execute() error = %v, want the API key redacted", err)
	}
}

func TestQuotaSessionRefusesCrossOriginRedirects(t *testing.T) {
	requests := 0
	destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			http.Redirect(writer, request, destination.URL+"/summary", http.StatusFound)
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer source.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", source.URL, "--token", "maas-key", "quota", "me"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the cross-origin redirect to be refused")
	}
	if !strings.Contains(err.Error(), "302") && !strings.Contains(err.Error(), "redirect") {
		t.Errorf("Execute() error = %v, want a meaningful redirect failure", err)
	}
	if requests != 0 {
		t.Errorf("prohibited redirect destination received %d request(s) carrying the session cookie", requests)
	}
}

func TestQuotaSetRefusesRedirectsWithoutOrigin(t *testing.T) {
	requests := 0
	destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			http.Redirect(writer, request, destination.URL+"/safety-net", http.StatusFound)
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer source.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", source.URL, "--token", "maas-key", "quota", "set", "--monthly-usd", "100"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the redirect to be refused")
	}
	if !strings.Contains(err.Error(), "302") && !strings.Contains(err.Error(), "redirect") {
		t.Errorf("Execute() error = %v, want a meaningful redirect failure", err)
	}
	if requests != 0 {
		t.Errorf("redirect destination received %d request(s) carrying the session cookie", requests)
	}
}

func TestQuotaMeCommandExplicitZeroTokenLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			_, _ = writer.Write([]byte(`{"quota":{` + quotaMeFixtureFields + `,"token_limit":0}}`))
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Monthly token limit: 0") {
		t.Errorf("output does not preserve the explicit zero token limit:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "maas-key", "quota", "me"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if value["token_limit"] != float64(0) {
		t.Errorf("token_limit = %#v, want an explicit zero", value["token_limit"])
	}
}

func TestQuotaReadResponseContract(t *testing.T) {
	const marker = "synthetic-credential-marker"
	for _, tc := range []struct {
		command, path, valid string
		optionalTokens       string
	}{
		{
			command: "me",
			path:    "/api/v1/me/usage/summary",
			valid: `{"username":"user@example.com","enforced":false,"exempt":false,
				"base_usd":0,"limit_usd":0,"spent_usd":0,"month":"2026-11",
				"month_ends":"2026-12-01T00:00:00Z","denials_this_month":0}`,
			optionalTokens: "token_limit",
		},
		{
			command:        "get",
			path:           "/api/v1/admin/safety-net",
			valid:          `{"default_monthly_usd":0,"enforced":false,"allowed_over_limit_models":null}`,
			optionalTokens: "default_monthly_tokens",
		},
	} {
		t.Run(tc.command, func(t *testing.T) {
			run := func(t *testing.T, body string, want map[string]any) {
				t.Helper()
				var requests atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					requests.Add(1)
					switch {
					case request.Method == http.MethodPost && request.URL.Path == "/login":
						http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: marker})
						writer.WriteHeader(http.StatusFound)
					case request.Method == http.MethodGet && request.URL.Path == tc.path:
						_, _ = io.WriteString(writer, body)
					default:
						t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
						writer.WriteHeader(http.StatusNotFound)
					}
				}))
				defer server.Close()

				var stdout, stderr bytes.Buffer
				command := cli.NewRootCommand(&stdout, &stderr)
				command.SetArgs([]string{"--json", "--server", server.URL, "--token", marker, "quota", tc.command})
				err := command.Execute()
				if requests.Load() != 2 {
					t.Errorf("received %d requests, want one login and one quota read", requests.Load())
				}
				if want == nil {
					if err == nil || !strings.Contains(err.Error(), "quota") {
						t.Errorf("Execute() error = %v, want a quota response error", err)
					}
					if stdout.Len() != 0 {
						t.Errorf("invalid response produced %d stdout bytes", stdout.Len())
					}
					if (err != nil && strings.Contains(err.Error(), marker)) || strings.Contains(stderr.String(), marker) {
						t.Error("diagnostic exposed credential marker")
					}
					return
				}
				if err != nil {
					t.Fatalf("Execute() error = %v", err)
				}
				var got map[string]any
				if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
					t.Fatalf("invalid output JSON: %v", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("output = %#v, want %#v", got, want)
				}
			}

			var valid map[string]any
			if err := json.Unmarshal([]byte(tc.valid), &valid); err != nil {
				t.Fatal(err)
			}
			response := func(fields map[string]any) string {
				t.Helper()
				if tc.command == "me" {
					fields = map[string]any{"quota": fields, "overview": map[string]any{"total_requests": 0}}
				}
				data, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}

			t.Run("legacy zero and false", func(t *testing.T) {
				run(t, response(valid), valid)
			})
			for _, value := range []float64{0, 1000} {
				t.Run(fmt.Sprintf("explicit token limit %g", value), func(t *testing.T) {
					want := maps.Clone(valid)
					want[tc.optionalTokens] = value
					fields := maps.Clone(want)
					fields["future_field"] = "ignored"
					run(t, response(fields), want)
				})
			}
			if tc.command == "get" {
				for _, models := range [][]any{{}, {"fixture"}} {
					t.Run(fmt.Sprintf("allowed models length %d", len(models)), func(t *testing.T) {
						want := maps.Clone(valid)
						want["allowed_over_limit_models"] = models
						run(t, response(want), want)
					})
				}
				t.Run("null model entry", func(t *testing.T) {
					fields := maps.Clone(valid)
					fields["allowed_over_limit_models"] = []any{nil}
					run(t, response(fields), nil)
				})
			}

			for _, field := range slices.Sorted(maps.Keys(valid)) {
				t.Run(field, func(t *testing.T) {
					fields := maps.Clone(valid)
					t.Run("missing", func(t *testing.T) {
						delete(fields, field)
						run(t, response(fields), nil)
					})
					if field != "allowed_over_limit_models" {
						t.Run("null", func(t *testing.T) {
							fields[field] = nil
							run(t, response(fields), nil)
						})
					}
					t.Run("wrong type", func(t *testing.T) {
						fields[field] = map[string]any{"invalid": marker}
						run(t, response(fields), nil)
					})
				})
			}
			for _, malformed := range []string{"", "{}", "null", "["} {
				t.Run(fmt.Sprintf("incomplete body %q", malformed), func(t *testing.T) {
					run(t, malformed, nil)
				})
			}
			if tc.command == "me" {
				t.Run("invalid date does not echo its value", func(t *testing.T) {
					fields := maps.Clone(valid)
					fields["month_ends"] = marker
					run(t, response(fields), nil)
				})
			}
		})
	}
}
