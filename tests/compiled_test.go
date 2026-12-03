//go:build compiled

package tests

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var compiledBinary string

// TestMain selects the binary under test. Without environment variables it
// builds a throwaway binary from the current source (the ordinary offline
// path). With ENMAAS_BIN set it executes exactly that executable. With
// ENMAAS_EXPECTED_VERSION also set — the packaging verification path — the
// supplied executable must exist, be executable and report exactly the
// expected version before any test runs: the harness never rebuilds or
// substitutes another binary on that path.
func TestMain(m *testing.M) {
	expectedVersion := os.Getenv("ENMAAS_EXPECTED_VERSION")
	if expectedVersion != "" && os.Getenv("ENMAAS_BIN") == "" {
		// Packaging verification requires the exact executable: without it
		// the harness would build a substitute and could report a false
		// positive when the expected version matches the development
		// default. Fail closed instead.
		fmt.Fprintln(os.Stderr, "ENMAAS_EXPECTED_VERSION requires ENMAAS_BIN: supply the exact executable to verify")
		os.Exit(1)
	}
	if path := os.Getenv("ENMAAS_BIN"); path != "" {
		if expectedVersion != "" {
			info, err := os.Stat(path)
			if err != nil || info.IsDir() {
				fmt.Fprintf(os.Stderr, "ENMAAS_BIN %q is not an executable file\n", path)
				os.Exit(1)
			}
			output, err := exec.Command(path, "--version").CombinedOutput()
			if err != nil {
				fmt.Fprintf(os.Stderr, "ENMAAS_BIN %q could not be executed: %v\n%s", path, err, output)
				os.Exit(1)
			}
			if want := "enmaas version " + expectedVersion + "\n"; string(output) != want {
				fmt.Fprintf(os.Stderr, "ENMAAS_BIN reports %q, want exactly %q\n", output, want)
				os.Exit(1)
			}
		}
		compiledBinary = path
		code := m.Run()
		os.Exit(code)
	}

	dir, err := os.MkdirTemp("", "enmaas-compiled-test-")
	if err != nil {
		panic(err)
	}

	defer os.RemoveAll(dir)

	compiledBinary = filepath.Join(dir, "enmaas")
	build := exec.Command("go", "build", "-o", compiledBinary, "github.com/rcook/enmaas-cli/cmd/enmaas")
	if output, err := build.CombinedOutput(); err != nil {
		panic(string(output))
	}

	code := m.Run()
	// os.Exit skips the deferred removal above, so the temporary binary is
	// removed explicitly here before exiting. The deferred call remains for
	// the build-failure panic path.
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestCompiledCLI(t *testing.T) {
	t.Run("registry tracing guard", testCompiledRegistryTracingGuard)
	t.Run("registry lifecycle", func(t *testing.T) { testRegistryLifecycle(t, compiledBinary) })
	t.Run("key validation contract", testCompiledKeyValidation)
	t.Run("version", func(t *testing.T) {
		output := runCompiledCLI(t, "--version")
		if expected := os.Getenv("ENMAAS_EXPECTED_VERSION"); expected != "" {
			if want := "enmaas version " + expected + "\n"; output != want {
				t.Fatalf("version output = %q, want exactly %q", output, want)
			}
			return
		}
		if !strings.Contains(output, "enmaas version") {
			t.Fatalf("version output = %q", output)
		}
	})
	t.Run("private CA trust", testCompiledPrivateCATrust)
	t.Run("untrusted certificate rejection", testCompiledUntrustedCertificate)
	t.Run("gateway catalog help", func(t *testing.T) {
		shortHelp := runCompiledCLI(t, "models", "gateway", "-h")
		longHelp := runCompiledCLI(t, "models", "gateway", "--help")
		if shortHelp != longHelp || !strings.Contains(longHelp, "--key-file") ||
			!strings.Contains(longHelp, "advertised models") {
			t.Fatal("gateway catalog help is inconsistent or incomplete")
		}
	})
	t.Run("gateway tracing guard", testCompiledGatewayTracingGuard)
	t.Run("gateway catalog", func(t *testing.T) {
		testGatewayCatalog(t, compiledBinary)
	})

	t.Run("short and long help", func(t *testing.T) {
		shortHelp := runCompiledCLI(t, "-h")
		longHelp := runCompiledCLI(t, "--help")
		for _, expected := range []string{"Usage:", "Available Commands:", "keys", "users", "quota"} {
			if !strings.Contains(shortHelp, expected) {
				t.Fatalf("short help does not contain %q\n%s", expected, shortHelp)
			}
		}
		if shortHelp != longHelp {
			t.Fatalf("short and long help differ\n-h:\n%s\n--help:\n%s", shortHelp, longHelp)
		}
	})
}

func testCompiledGatewayTracingGuard(t *testing.T) {
	const diagnostic = "enmaas: models gateway refuses HTTP/2 debug tracing. Disable it in GODEBUG and retry.\n"
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected HTTP request from tracing test")
	}))
	// Count TCP connections without offering TLS or accepting a credential.
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	origin := "https://" + server.Listener.Addr().String()
	missing := filepath.Join(t.TempDir(), "missing-recipient.key")
	keyFile := writeKeyCredentialFile(t, "synthetic-tracing-guard-recipient")

	for _, tc := range []struct {
		name, debug string
		unsafe      bool
	}{
		{"verbose", "http2debug=1", true},
		{"frame", "http2debug=2", true},
		{"combined", "gctrace=0,http2debug=2,panicnil=0", true},
		{"repeated", "http2debug=0,http2debug=1,http2debug=0", true},
		{"malformed active prefix", "http2debug=10", true},
		{"malformed active name", "prefix-http2debug=2,sentinel=synthetic", true},
		{"disabled", "http2debug=0", false},
		{"malformed inactive value", "http2debug=01", false},
		{"malformed inactive spacing", "http2debug =2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type keyPath struct {
				name, file string
				alsoCA     bool
			}
			paths := []keyPath{{name: "missing file", file: missing}}
			if tc.unsafe {
				paths = append(paths, keyPath{name: "valid file", file: keyFile})
			}
			if tc.name == "verbose" {
				paths = append(paths, keyPath{name: "key file also supplied as CA", file: keyFile, alsoCA: true})
			}
			for _, path := range paths {
				t.Run(path.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					args := []string{"models", "gateway", "--server", origin, "--key-file", path.file}
					if path.alsoCA {
						args = append(args, "--ca-file", path.file)
					}
					command := exec.CommandContext(ctx, compiledBinary, args...)
					command.Env = append(podmanChildEnv(nil), "GODEBUG="+tc.debug)
					var stdout, stderr bytes.Buffer
					command.Stdout, command.Stderr = &stdout, &stderr
					want := "enmaas: cannot read recipient --key-file\n"
					if tc.unsafe {
						want = diagnostic
					}
					err := command.Run()
					if err == nil || ctx.Err() != nil || command.ProcessState == nil ||
						command.ProcessState.ExitCode() != 1 || stdout.Len() != 0 || stderr.String() != want {
						t.Fatal("expected a fixed diagnostic before credential-file processing or network activity")
					}
				})
			}
		})
	}
	if connections.Load() != 0 {
		t.Fatal("a tracing preflight case initiated a connection")
	}
}

func runCompiledCLI(t *testing.T, arguments ...string) string {
	t.Helper()
	command := exec.Command(compiledBinary, arguments...)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		t.Fatalf("run %v: %v\n%s", arguments, err, output.String())
	}
	return output.String()
}

// compiledTestCA issues throwaway certificates for the compiled TLS
// smoke tests. It is deliberately self-contained: the shared TLS fixtures
// live in package-scoped test files that this build tag does not include.
type compiledTestCA struct {
	certificate *x509.Certificate
	privateKey  *ecdsa.PrivateKey
}

func newCompiledTestCA(t *testing.T) *compiledTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "enmaas-compiled-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &compiledTestCA{certificate: certificate, privateKey: key}
}

func (ca *compiledTestCA) writePEM(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	pem := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.certificate.Raw})
	if err := os.WriteFile(path, pem, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// issueLoopback issues a server certificate valid for 127.0.0.1.
func (ca *compiledTestCA) issueLoopback(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.certificate, key.Public(), ca.privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// startCompiledHealthServer serves the verified empty-body health
// contract over TLS with the supplied leaf certificate.
func startCompiledHealthServer(t *testing.T, leaf tls.Certificate) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func runCompiledCLIExpectFailure(t *testing.T, arguments ...string) string {
	t.Helper()
	command := exec.Command(compiledBinary, arguments...)
	command.Env = podmanChildEnv(nil)
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("run %v: expected a nonzero exit\n%s", arguments, output)
	}
	return string(output)
}

// testCompiledPrivateCATrust verifies a representative successful API
// command over TLS against a loopback fixture whose certificate is issued
// by a private CA trusted through --ca-file.
func testCompiledPrivateCATrust(t *testing.T) {
	ca := newCompiledTestCA(t)
	server := startCompiledHealthServer(t, ca.issueLoopback(t))
	output := runCompiledCLI(t, "--ca-file", ca.writePEM(t), "--server", server.URL, "--json", "health")
	if !strings.Contains(output, `"status": ""`) {
		t.Fatalf("health output = %q, want the verified empty status", output)
	}
}

// testCompiledUntrustedCertificate verifies that a server certificate
// issued by a different CA is rejected by TLS verification.
func testCompiledUntrustedCertificate(t *testing.T) {
	trusted := newCompiledTestCA(t)
	untrusted := newCompiledTestCA(t)
	server := startCompiledHealthServer(t, untrusted.issueLoopback(t))
	output := runCompiledCLIExpectFailure(t, "--ca-file", trusted.writePEM(t), "--server", server.URL, "--json", "health")
	if !strings.Contains(output, "certificate") {
		t.Fatalf("failure output = %q, want a certificate verification diagnostic", output)
	}
}

func testCompiledKeyValidation(t *testing.T) {
	const key = "synthetic-compiled-key"
	for _, tc := range []struct{ name, body, output string }{
		{"valid", `{"valid":true}`, `"valid": true`},
		{"invalid", `{"valid":false}`, `"valid": false`},
		{"empty", "", ""},
		{"missing", `{}`, ""},
		{"null", `{"valid":null}`, ""},
		{"invalid JSON", `{"valid":`, ""},
		{"wrong type", `{"valid":"` + key + `"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			cmd := exec.Command(compiledBinary, keyValidateArguments(server.URL, writeKeyCredentialFile(t, key))...)
			cmd.Env = podmanChildEnv(nil)
			output, err := cmd.CombinedOutput()
			if strings.Contains(string(output), key) {
				t.Fatal("validation disclosed the submitted key")
			}
			if tc.output == "" {
				if err == nil || !strings.Contains(string(output), "validation response") {
					t.Fatal("expected a nonzero exit and a validation response diagnostic")
				}
			} else if err != nil || !strings.Contains(string(output), tc.output) {
				t.Fatal("explicit validity was not preserved in CLI JSON")
			}
		})
	}
}

func testCompiledRegistryTracingGuard(t *testing.T) {
	for _, action := range []string{"register", "registered", "unregister"} {
		t.Run(action, func(t *testing.T) {
			command := exec.Command(compiledBinary, "--token", "synthetic-registry-secret", "models", action)
			command.Env = append(podmanChildEnv(nil), "GODEBUG=http2debug=2")
			var out, errout bytes.Buffer
			command.Stdout = &out
			command.Stderr = &errout
			err := command.Run()
			if err == nil || out.Len() != 0 || !strings.Contains(errout.String(), "registry refuses HTTP/2 debug tracing") || strings.Contains(errout.String(), "synthetic-registry-secret") {
				t.Fatal("registry tracing guard did not reject safely")
			}
		})
	}
}
