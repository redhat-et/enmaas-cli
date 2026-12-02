package cli_test

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func TestRootHelpHasExpectedCommandGroups(t *testing.T) {
	var stdout, stderr bytes.Buffer

	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--help"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	output := stdout.String()
	for _, expected := range []string{"health", "keys", "models", "policy", "quota", "usage", "users", "--json", "--color"} {
		if !strings.Contains(output, expected) {
			t.Errorf("help output does not contain %q\n%s", expected, output)
		}
	}
}

func TestRootOptionsResolveDefaultsAndEnvironment(t *testing.T) {
	t.Setenv("ENMAAS_SERVER", "https://env.example")
	t.Setenv("ENMAAS_TOKEN", "env-token")
	t.Setenv("ENMAAS_USERNAME", "env-user")
	t.Setenv("ENMAAS_GROUPS", "GE,platform")
	t.Setenv("ENMAAS_TENANT", "env-tenant")

	options := cli.NewRootOptions()
	options.LoadEnvironment()

	if options.Server != "https://env.example" {
		t.Errorf("Server = %q, want environment server", options.Server)
	}
	if options.Token != "env-token" {
		t.Errorf("Token = %q, want environment token", options.Token)
	}
	if options.Username != "env-user" {
		t.Errorf("Username = %q, want environment username", options.Username)
	}
	if strings.Join(options.Groups, ",") != "GE,platform" {
		t.Errorf("Groups = %v, want environment groups", options.Groups)
	}
	if options.Tenant != "env-tenant" {
		t.Errorf("Tenant = %q, want environment tenant", options.Tenant)
	}
	if options.Timeout != 30*time.Second {
		t.Errorf("Timeout = %s, want 30s", options.Timeout)
	}
}

func TestRootCommandAppliesFlagsAndJSONMode(t *testing.T) {
	var stdout, stderr bytes.Buffer

	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", "https://flag.example", "--token", "flag-token", "--username", "flag-user", "--groups", "GE,platform", "--tenant", "flag-tenant", "--timeout", "5s", "--json", "--color", "never", "health"})
	if err := command.Execute(); err == nil {
		t.Fatal("Execute() error = nil, want unimplemented health command error")
	}
	options := cli.RootOptionsFromCommand(command)

	if options.Server != "https://flag.example" {
		t.Errorf("Server = %q, want flag server", options.Server)
	}
	if options.Token != "flag-token" {
		t.Errorf("Token = %q, want flag token", options.Token)
	}
	if options.Username != "flag-user" {
		t.Errorf("Username = %q, want flag username", options.Username)
	}
	if strings.Join(options.Groups, ",") != "GE,platform" {
		t.Errorf("Groups = %v, want flag groups", options.Groups)
	}
	if options.Tenant != "flag-tenant" {
		t.Errorf("Tenant = %q, want flag tenant", options.Tenant)
	}
	if options.Timeout != 5*time.Second {
		t.Errorf("Timeout = %s, want 5s", options.Timeout)
	}
	if !options.JSON {
		t.Error("JSON = false, want true")
	}
	if options.Color != "never" {
		t.Errorf("Color = %q, want never", options.Color)
	}
}

func TestRootCommandValidatesOrigin(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	for _, origin := range []string{
		"https://enmaas.example.com:8443/",
		"https://enmaas.example.com/api",
		"https://enmaas.example.com?foo=bar",
		"https://enmaas.example.com#section",
		"https://user:password@example.com",
		"ftp://example.com",
		"https://example.com:notaport",
		"https://example.com:99999",
		" https://example.com",
		"https://",
	} {
		t.Run(origin, func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--origin", origin, "health"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want an origin validation error")
			}
			if !strings.Contains(err.Error(), "invalid --origin value") {
				t.Errorf("Execute() error = %v, want invalid --origin value", err)
			}
			if requests != 0 {
				t.Errorf("invalid origin initiated %d HTTP request(s)", requests)
			}
		})
	}
}

func TestRootCommandAcceptsValidOrigin(t *testing.T) {
	var requestHeaders []http.Header
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requestHeaders = append(requestHeaders, request.Header.Clone())
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	for _, origin := range []string{
		"https://enmaas.example.com:8443",
		"http://localhost:8080",
		"https://enmaas.example.com",
	} {
		t.Run(origin, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--origin", origin, "health"})
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
		})
	}
	if len(requestHeaders) != 3 {
		t.Fatalf("request count = %d, want 3", len(requestHeaders))
	}
	for _, header := range requestHeaders {
		if got := header.Get("Origin"); got != "" {
			t.Errorf("health request sent Origin %q, want none", got)
		}
	}
}

func TestRootCommandRejectsMalformedOriginDelimitersAndHosts(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	for _, origin := range []string{
		"https://example.com?",
		"https://example.com#",
		"https://example.com:",
		"https://[not-ip]",
		"https://bad..example.com",
	} {
		t.Run(origin, func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--origin", origin, "health"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want an origin validation error")
			}
			if !strings.Contains(err.Error(), "invalid --origin value") {
				t.Errorf("Execute() error = %v, want invalid --origin value", err)
			}
			if requests != 0 {
				t.Errorf("malformed origin initiated %d HTTP request(s)", requests)
			}
		})
	}
}

func TestRootCommandAcceptsStructuredOriginHosts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	for _, origin := range []string{
		"https://enmaas.example.com:8443",
		"http://localhost:8080",
		"http://192.168.1.1:8080",
		"https://[::1]:8443",
		"https://[2001:db8::1]:8443",
	} {
		t.Run(origin, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--origin", origin, "health"})
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
		})
	}
}

func TestRootOriginEnvironmentIsPreservedVerbatim(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", " https://enmaas.example.com ")

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", "http://127.0.0.1:1", "health"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want whitespace-bearing environment origin to be rejected")
	}
	if !strings.Contains(err.Error(), "invalid --origin value") {
		t.Errorf("Execute() error = %v, want invalid --origin value", err)
	}
}

func TestRootHelpOmitsEnvironmentDerivedCredentials(t *testing.T) {
	t.Setenv("ENMAAS_TOKEN", "sk-synthetic-token-value")
	t.Setenv("ENMAAS_ORIGIN", "https://user:secret@host")

	var longHelp, shortHelp string
	for _, args := range [][]string{{"--help"}, {"-h"}, {"quota", "--help"}, {"keys", "--help"}} {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(args)
		if err := command.Execute(); err != nil {
			t.Fatalf("%v Execute() error = %v", args, err)
		}
		output := stdout.String()
		if args[0] == "--help" {
			longHelp = output
		}
		if args[0] == "-h" {
			shortHelp = output
		}
		for _, leaked := range []string{"sk-synthetic-token-value", "user:secret"} {
			if strings.Contains(output, leaked) {
				t.Errorf("%v help output leaked %q\n%s", args, leaked, output)
			}
		}
	}
	if longHelp != shortHelp {
		t.Error("-h and --help output differ")
	}
}

func TestRootCommandOriginValidationContract(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	accepted := []string{
		"https://enmaas.example.com:8443",
		"https://Gateway.Example.Com:8443",
		"https://my-gateway.example.com",
		"https://localhost",
		"http://127.0.0.1:8080",
		"https://[2001:db8::1]:8443",
		"https://xn--nxasmq6b.example.com",
		"https://" + strings.Repeat("a", 63) + ".example.com",
		"https://" + strings.Repeat("a", 62) + "." + strings.Repeat("b", 62) + "." + strings.Repeat("c", 62) + "." + strings.Repeat("d", 62),
		"https://example.com:65535",
	}
	for _, origin := range accepted {
		t.Run("accept "+origin, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--origin", origin, "health"})
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
		})
	}

	rejected := []string{
		"https://-bad.example.com",
		"https://bad-.example.com",
		"https://bad!name.example.com",
		"https://::1",
		"https://[127.0.0.1]",
		"https://[fe80::1%25eth0]",
		"https://[::ffff:127.0.0.1]",
		"https://1.2.3",
		"https://12345",
		"https://192.168.001.1",
		"https://" + strings.Repeat("a", 64) + ".example.com",
		"https://" + strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 63) + ".example.com",
		"https://example.com.",
		"https://exämple.com",
		"https://under_score.example.com",
		"https://example.com:0",
	}
	for _, origin := range rejected {
		t.Run("reject "+origin, func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--origin", origin, "health"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want an origin validation error")
			}
			if !strings.Contains(err.Error(), "invalid --origin value") {
				t.Errorf("Execute() error = %v, want invalid --origin value", err)
			}
			if requests != 0 {
				t.Errorf("invalid origin initiated %d HTTP request(s)", requests)
			}
		})
	}
}

func TestRootCAFileConfiguration(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))
	caFile := authority.writePEM(t, "ca.pem")

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--ca-file", caFile, "health"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() with --ca-file: %v", err)
	}

	t.Setenv("ENMAAS_CA_FILE", caFile)
	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "health"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() with ENMAAS_CA_FILE: %v", err)
	}

	unrelated := newTestCertificateAuthority(t, "Unrelated CA")
	t.Setenv("ENMAAS_CA_FILE", unrelated.writePEM(t, "unrelated.pem"))
	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--ca-file", caFile, "health"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() with the flag overriding the environment: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--ca-file", "", "health"})
	if err := command.Execute(); err == nil {
		t.Fatal("Execute() with an empty flag override = nil error, want a TLS verification failure")
	}

	t.Setenv("ENMAAS_CA_FILE", " "+caFile+" ")
	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", "http://127.0.0.1:1", "health"})
	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "CA certificate file") {
		t.Fatalf("Execute() error = %v, want a CA certificate file error for the padded environment path", err)
	}
}

func TestRootCAFileInvalidFailsBeforeRequests(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	invalid := []string{
		filepath.Join(t.TempDir(), "missing.pem"),
		t.TempDir(),
		writeTestFile(t, "empty.pem", ""),
		writeTestFile(t, "garbage.pem", "not a certificate"),
		writeTestFile(t, "keys.pem", "-----BEGIN PRIVATE KEY-----\ndGVzdA==\n-----END PRIVATE KEY-----\n"),
	}
	for _, caFile := range invalid {
		t.Run(caFile, func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--ca-file", caFile, "health"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want a CA certificate file error")
			}
			if !strings.Contains(err.Error(), "CA certificate file") {
				t.Errorf("Execute() error = %v, want a CA certificate file error", err)
			}
			if requests != 0 {
				t.Errorf("invalid CA configuration initiated %d HTTP request(s)", requests)
			}
		})
	}
}

func TestRootTimeoutEnvironment(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer slow.Close()
	requests := 0
	counting := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer counting.Close()

	// A valid environment duration applies to requests.
	t.Setenv("ENMAAS_TIMEOUT", "50ms")
	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", slow.URL, "health"})
	if err := command.Execute(); err == nil {
		t.Fatal("Execute() error = nil, want a timeout failure under ENMAAS_TIMEOUT=50ms")
	}

	// Invalid, zero, and negative environment durations are rejected before
	// any request when the flag is not set.
	for _, value := range []string{"bogus", "0s", "-5s"} {
		t.Run("reject "+value, func(t *testing.T) {
			requests = 0
			t.Setenv("ENMAAS_TIMEOUT", value)
			stdout.Reset()
			stderr.Reset()
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", counting.URL, "health"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want a timeout configuration error")
			}
			if !strings.Contains(err.Error(), "ENMAAS_TIMEOUT") {
				t.Errorf("Execute() error = %v, want an ENMAAS_TIMEOUT error", err)
			}
			if requests != 0 {
				t.Errorf("invalid timeout configuration initiated %d HTTP request(s)", requests)
			}
		})
	}

	// An explicit valid flag overrides an invalid environment value.
	t.Setenv("ENMAAS_TIMEOUT", "bogus")
	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", counting.URL, "--timeout", "30s", "health"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() with --timeout overriding invalid ENMAAS_TIMEOUT: %v", err)
	}

	// An explicit flag takes precedence over a valid environment value, and
	// the environment value applies when the flag is not set.
	t.Setenv("ENMAAS_TIMEOUT", "15s")
	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", counting.URL, "--timeout", "45s", "health"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if options := cli.RootOptionsFromCommand(command); options.Timeout != 45*time.Second {
		t.Errorf("Timeout = %s, want the flag value 45s over the environment value", options.Timeout)
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", counting.URL, "health"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if options := cli.RootOptionsFromCommand(command); options.Timeout != 15*time.Second {
		t.Errorf("Timeout = %s, want the environment value 15s", options.Timeout)
	}
}

func TestServiceURLCredentialSafety(t *testing.T) {
	const marker = "synthetic-url-secret"
	requests := make(chan struct{}, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected authentication on health or readiness")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	for _, tc := range []struct {
		name    string
		url     string
		args    []string
		success bool
		request bool
	}{
		{"help", server.URL + "?credential=" + marker, []string{"health", "--help"}, true, false},
		{"malformed", "http://bad host/" + marker, []string{"health"}, false, false},
		{"userinfo", strings.Replace(server.URL, "://", "://user:"+marker+"@", 1), []string{"ready"}, false, false},
		{"query", server.URL + "?credential=" + marker, []string{"health"}, false, false},
		{"empty query", server.URL + "?", []string{"health"}, false, false},
		{"fragment", server.URL + "#" + marker, []string{"health"}, false, false},
		{"scheme", "ftp://example.invalid", []string{"health"}, false, false},
		{"bracketed non-IPv6 host", "http://[not-an-ip]:8080/" + marker, []string{"health"}, false, false},
		{"ambiguous colons", "http://example.test:bad:8080/" + marker, []string{"health"}, false, false},
		{"unbracketed IPv6", "http://2001:db8::1:8080/" + marker, []string{"health"}, false, false},
		{"valid base path", server.URL + "/prefix", []string{"ready"}, true, true},
		{"DNS name", strings.Replace(server.URL, "127.0.0.1", "localhost", 1), []string{"health"}, true, true},
		{"secondary MaaS URL", server.URL, []string{"users", "bulk-create", "--create-keys",
			"--maas-server", server.URL + "#" + marker, "--maas-username", "operator", "--maas-groups", "GE"}, false, false},
		{"secondary MaaS malformed host", server.URL, []string{"users", "bulk-create", "--create-keys",
			"--maas-server", "http://[not-an-ip]:8080", "--maas-username", "operator", "--maas-groups", "GE"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENMAAS_SERVER", tc.url)
			var output bytes.Buffer
			cmd := cli.NewRootCommand(&output, &output)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if (err == nil) != tc.success {
				t.Error("unexpected command result")
			}
			if strings.Contains(output.String(), marker) || (err != nil && strings.Contains(err.Error(), marker)) {
				t.Error("configured URL secret appeared in output")
			}
			select {
			case <-requests:
				if !tc.request {
					t.Error("unexpected request with invalid or unused server configuration")
				}
			default:
				if tc.request {
					t.Error("supported server configuration did not reach the server")
				}
			}
		})
	}
}

// TestServiceURLBracketedIPv6Supported proves that a legitimate bracketed
// IPv6 service URL remains accepted end to end once malformed bracketed
// hosts are rejected.
func TestServiceURLBracketedIPv6Supported(t *testing.T) {
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("IPv6 loopback unavailable")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	server.Listener = listener
	server.Start()
	defer server.Close()
	if !strings.Contains(server.URL, "[::1]") {
		t.Fatalf("fixture URL = %q, want a bracketed IPv6 loopback address", server.URL)
	}
	t.Setenv("ENMAAS_SERVER", server.URL)
	var output bytes.Buffer
	cmd := cli.NewRootCommand(&output, &output)
	cmd.SetArgs([]string{"health"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("health through a bracketed IPv6 URL failed: %v", err)
	}
}
