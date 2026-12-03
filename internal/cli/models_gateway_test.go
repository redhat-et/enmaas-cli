package cli_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/cli"
	"github.com/rcook/enmaas-cli/internal/clitest"
)

const gatewayFixtureKey = "synthetic-recipient-model-key"

func runGatewayCommand(args ...string) clitest.Result {
	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs(append([]string{"models", "gateway"}, args...))
	err := command.Execute()
	return clitest.Result{Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
}

func TestModelsGatewayRequiresExplicitTarget(t *testing.T) {
	t.Setenv("ENMAAS_SERVER", "https://ambient-gateway.invalid")
	t.Setenv("ENMAAS_TIMEOUT", "5s")
	t.Setenv("ENMAAS_CA_FILE", "")
	t.Setenv("ENMAAS_ORIGIN", "")
	keyFile := writeTestFile(t, "recipient.key", gatewayFixtureKey)
	result := runGatewayCommand("--key-file", keyFile)
	if result.Err == nil || !strings.Contains(result.Err.Error(), "explicit --server") {
		t.Fatalf("expected an explicit server requirement, got %v", result.Err)
	}
}

func TestModelsGatewayUsesOnlyRecipientKey(t *testing.T) {
	t.Setenv("ENMAAS_TIMEOUT", "5s")
	t.Setenv("ENMAAS_ORIGIN", "https://management.example.test")
	t.Setenv("ENMAAS_TOKEN", "synthetic-ambient-management-token")
	t.Setenv("ENMAAS_USERNAME", "ambient-operator")
	t.Setenv("ENMAAS_GROUPS", "ambient-group")
	t.Setenv("ENMAAS_TENANT", "ambient-tenant")

	ca := newTestCertificateAuthority(t, "gateway fixture CA")
	var requests atomic.Int32
	server := startTLSServer(t, ca.issueLoopback(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/models" || r.Header.Get("Accept") != "application/json" {
			t.Error("did not send the expected catalog GET")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 {
			t.Error("catalog request must have no body")
		}
		if values := r.Header.Values("Authorization"); len(values) != 1 || values[0] != "Bearer "+gatewayFixtureKey {
			t.Error("did not send exactly the recipient file credential")
		}
		for _, name := range []string{"X-Api-Key", "X-MaaS-Username", "X-MaaS-Group", "X-MaaS-Tenant", "Origin", "Cookie"} {
			if len(r.Header.Values(name)) != 0 {
				t.Errorf("unexpected %s header", name)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"fixture","object":"model","created":0,"owned_by":"praxis"}]}`)
	}))
	keyFile := writeTestFile(t, "recipient.key", gatewayFixtureKey+"\r\n")
	args := []string{"--server", server.URL + "/", "--ca-file", ca.writePEM(t, "ca.pem"), "--key-file", keyFile}
	for _, json := range []bool{false, true} {
		commandArgs := append([]string(nil), args...)
		if json {
			commandArgs = append(commandArgs, "--json")
		}
		result := runGatewayCommand(commandArgs...)
		if result.Err != nil {
			t.Fatalf("catalog command failed: %v", result.Err)
		}
		if strings.Contains(result.Stdout+result.Stderr, gatewayFixtureKey) || result.Stderr != "" {
			t.Fatal("catalog command emitted an unexpected diagnostic or credential")
		}
		if json {
			result.Contains(t, `"object": "list"`, `"id": "fixture"`, `"created": 0`, `"owned_by": "praxis"`)
		} else if result.Stdout != "ID  OWNER\nfixture  praxis\n" {
			t.Fatal("unexpected human-readable catalog output")
		}
	}
	if requests.Load() != 2 {
		t.Fatalf("expected one request per invocation, got %d", requests.Load())
	}
}

func TestModelsGatewayRejectsInvalidInputsWithoutRequest(t *testing.T) {
	t.Setenv("ENMAAS_TIMEOUT", "5s")
	t.Setenv("ENMAAS_ORIGIN", "")
	t.Setenv("ENMAAS_CA_FILE", "")
	key := writeTestFile(t, "valid.key", gatewayFixtureKey)
	empty := writeTestFile(t, "empty.key", "\n \t")
	oversized := writeTestFile(t, "oversized.key", strings.Repeat("x", (16<<10)+1))
	multiple := writeTestFile(t, "multiple.key", "first\nsecond")
	control := writeTestFile(t, "control.key", "first\x00second")
	prefixed := writeTestFile(t, "prefixed.key", "Bearer "+gatewayFixtureKey)
	dir := t.TempDir()
	missing := dir + "/does-not-exist"

	var calls atomic.Int32
	ca := newTestCertificateAuthority(t, "input verification fixture CA")
	server := startTLSServer(t, ca.issueLoopback(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	caFile := ca.writePEM(t, "ca.pem")
	for _, tt := range []struct {
		name, origin, keyFile, want string
		extra                       []string
	}{
		{"plain HTTP", strings.Replace(server.URL, "https:", "http:", 1), key, "HTTPS gateway origin", nil},
		{"base path", server.URL + "/v1", key, "without a base path", nil},
		{"escaped slash", server.URL + "/%2f", key, "without a base path", nil},
		{"query", server.URL + "?secret=hidden", key, "without credentials, a query, or a fragment", nil},
		{"fragment", server.URL + "#hidden", key, "without credentials, a query, or a fragment", nil},
		{"userinfo", strings.Replace(server.URL, "https://", "https://user:secret@", 1), key, "without credentials, a query, or a fragment", nil},
		{"ambiguous host", "https://[wrong.test]:8443", key, "--server or ENMAAS_SERVER: service URL host must be a DNS name, an IPv4 address, or a bracketed IPv6 address", nil},
		{"no key", server.URL, "", "requires --key-file", nil},
		{"extraneous argument", server.URL, key, "unknown command", []string{"unexpected"}},
		{"explicit token", server.URL, key, "only --key-file", []string{"--token", "synthetic-disallowed-token"}},
		{"missing file", server.URL, missing, "cannot read recipient --key-file", nil},
		{"directory", server.URL, dir, "must be a regular file", nil},
		{"empty file", server.URL, empty, "one nonempty bare inference key", nil},
		{"oversized file", server.URL, oversized, "exceeds 16 KiB", nil},
		{"multiple tokens", server.URL, multiple, "one nonempty bare inference key", nil},
		{"control character", server.URL, control, "one nonempty bare inference key", nil},
		{"bearer-prefixed token", server.URL, prefixed, "one nonempty bare inference key", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := []string{"--server", tt.origin, "--ca-file", caFile}
			if tt.keyFile != "" {
				args = append(args, "--key-file", tt.keyFile)
			}
			result := runGatewayCommand(append(args, tt.extra...)...)
			matches := result.Err != nil && strings.Contains(result.Err.Error(), tt.want)
			if tt.name == "ambiguous host" && result.Err != nil {
				// Go 1.26 rejects the bracketed hostname during URL parsing.
				diagnostic := result.Err.Error()
				matches = diagnostic == tt.want ||
					diagnostic == "--server or ENMAAS_SERVER: expected an HTTP or HTTPS service URL without credentials, a query, or a fragment"
			}
			if !matches {
				t.Fatalf("expected %q diagnostic, got %v", tt.want, result.Err)
			}
			if result.Stdout != "" || strings.Contains(result.Err.Error()+result.Stderr, gatewayFixtureKey) {
				t.Fatal("validation failure unexpectedly emitted data")
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatal("invalid input reached the gateway")
	}
}

func TestModelsGatewayVerifiesCertificateAndHostname(t *testing.T) {
	t.Setenv("ENMAAS_TIMEOUT", "5s")
	t.Setenv("ENMAAS_ORIGIN", "")
	keyFile := writeTestFile(t, "recipient.key", gatewayFixtureKey)
	ca := newTestCertificateAuthority(t, "gateway verification fixture CA")
	otherCA := newTestCertificateAuthority(t, "untrusted fixture CA")
	var calls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	trustedServer := startTLSServer(t, ca.issueLoopback(t), handler)
	mismatchedServer := startTLSServer(t, ca.issue(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "wrong.example.test"), handler)
	for _, tt := range []struct{ name, server, caFile string }{
		{"untrusted certificate", trustedServer.URL, otherCA.writePEM(t, "wrong-ca.pem")},
		{"hostname mismatch", mismatchedServer.URL, ca.writePEM(t, "ca.pem")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := runGatewayCommand("--server", tt.server, "--key-file", keyFile, "--ca-file", tt.caFile)
			if result.Err == nil || !strings.Contains(result.Err.Error(), "tls certificate verification failed") {
				t.Fatal("expected a controlled TLS verification failure")
			}
			if result.Stdout != "" || strings.Contains(result.Stderr+result.Err.Error(), gatewayFixtureKey) {
				t.Fatal("TLS failure exposed information")
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatal("sent a credential to a TLS endpoint that failed verification")
	}
}

func TestModelsGatewayHelpAndOperationalCount(t *testing.T) {
	t.Setenv("ENMAAS_TOKEN", gatewayFixtureKey)
	t.Setenv("ENMAAS_SERVER", "https://ambient-gateway.invalid")
	short := runGatewayCommand("-h").Success(t)
	long := runGatewayCommand("--help").Success(t)
	if short.Stdout != long.Stdout || !strings.Contains(long.Stdout, "--key-file") ||
		strings.Contains(long.Stdout, gatewayFixtureKey) || strings.Contains(long.Stdout, "ambient-gateway.invalid") {
		t.Fatal("gateway help did not preserve meaningful credential-safe output")
	}
	root := cli.NewRootCommand(nil, nil)
	group, _, err := root.Find([]string{"models"})
	if err != nil || len(group.Commands()) != 6 {
		t.Fatal("expected three model discovery and three registry operations")
	}
	count := 0
	for _, path := range collectVisibleCommandPaths(root) {
		command, _, err := root.Find(path)
		if err != nil {
			t.Fatal("could not resolve a documented command")
		}
		if !command.HasSubCommands() {
			count++
		}
	}
	if count != 26 {
		t.Fatalf("operational commands = %d, want 26", count)
	}
}

func TestModelsGatewayHonorsTimeout(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "")
	ca := newTestCertificateAuthority(t, "gateway timeout fixture CA")
	server := startTLSServer(t, ca.issueLoopback(t), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	result := runGatewayCommand("--server", server.URL, "--ca-file", ca.writePEM(t, "ca.pem"),
		"--key-file", writeTestFile(t, "recipient.key", gatewayFixtureKey), "--timeout", "150ms")
	if result.Err == nil || !strings.Contains(result.Err.Error(), "request timed out") || result.Stdout != "" {
		t.Fatal("gateway timeout was not reported safely")
	}
}

func TestModelsGatewayStopsOnTextOutputFailure(t *testing.T) {
	t.Setenv("ENMAAS_TIMEOUT", "5s")
	t.Setenv("ENMAAS_ORIGIN", "")
	keyFile := writeTestFile(t, "recipient.key", gatewayFixtureKey)
	ca := newTestCertificateAuthority(t, "gateway output fixture CA")
	var requests atomic.Int32
	server := startTLSServer(t, ca.issueLoopback(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/models" ||
			r.Header.Get("Authorization") != "Bearer "+gatewayFixtureKey {
			t.Error("unexpected authenticated catalog request")
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"alpha","owned_by":"praxis"},{"id":"beta","owned_by":"praxis"}]}`)
	}))
	args := []string{"models", "gateway", "--server", server.URL, "--ca-file", ca.writePEM(t, "ca.pem"), "--key-file", keyFile}

	writeError := errors.New("synthetic destination failure")
	for _, tc := range []struct {
		name    string
		failAt  int
		failure error
	}{
		{"header error", 1, writeError},
		{"header short write", 1, nil},
		{"row error", 2, writeError},
		{"row short write", 2, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests.Store(0)
			output := &catalogOutput{failAt: tc.failAt, failure: tc.failure}
			command := cli.NewRootCommand(output, io.Discard)
			command.SetArgs(args)

			want := tc.failure
			if want == nil {
				want = io.ErrShortWrite
			}
			if err := command.Execute(); !errors.Is(err, want) || output.attempts != tc.failAt || requests.Load() != 1 {
				t.Fatalf("got %d requests, %d write attempts and error %v, want one request, %d attempts and %v",
					requests.Load(), output.attempts, err, tc.failAt, want)
			}
		})
	}
}
