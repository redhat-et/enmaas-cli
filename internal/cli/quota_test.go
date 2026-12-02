package cli_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
