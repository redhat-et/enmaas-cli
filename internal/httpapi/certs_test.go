package httpapi_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

// testCertificateAuthority is a locally generated certificate authority for
// deterministic TLS tests. Nothing here contacts an external service.
type testCertificateAuthority struct {
	certificate *x509.Certificate
	privateKey  *ecdsa.PrivateKey
}

func newTestCertificateAuthority(t *testing.T, name string) testCertificateAuthority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	return testCertificateAuthority{certificate: certificate, privateKey: key}
}

func (ca testCertificateAuthority) writePEM(t *testing.T, name string) string {
	t.Helper()
	return writePEMBundle(t, name, ca.certificate.Raw)
}

func writePEMBundle(t *testing.T, name string, certificates ...[]byte) string {
	t.Helper()
	var content []byte
	for _, der := range certificates {
		content = append(content, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write PEM bundle: %v", err)
	}
	return path
}

func writeTestFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write test file: %v", err)
	}
	return path
}

func (ca testCertificateAuthority) issue(t *testing.T, notBefore, notAfter time.Time, hostnames ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "server"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, hostname := range hostnames {
		if ip := net.ParseIP(hostname); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, hostname)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.certificate, &key.PublicKey, ca.privateKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func (ca testCertificateAuthority) issueLoopback(t *testing.T) tls.Certificate {
	t.Helper()
	return ca.issue(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "127.0.0.1", "localhost")
}

func (ca testCertificateAuthority) issueExpiredLoopback(t *testing.T) tls.Certificate {
	t.Helper()
	return ca.issue(t, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour), "127.0.0.1", "localhost")
}

func (ca testCertificateAuthority) issueWrongHostnameLoopback(t *testing.T) tls.Certificate {
	t.Helper()
	return ca.issue(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "other.example.com")
}

func startTLSServer(t *testing.T, leaf tls.Certificate, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func TestNewWithCACertPoolTrustsConfiguredCA(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))

	pool, err := httpapi.LoadCACertPool(authority.writePEM(t, "ca.pem"))
	if err != nil {
		t.Fatalf("LoadCACertPool() error = %v", err)
	}
	client := httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, pool)
	if _, err := client.Do(context.Background(), httpapi.Request{Path: "/health"}); err != nil {
		t.Fatalf("Do() with the configured CA: %v", err)
	}
}

func TestNewWithCACertPoolRejectsUntrustedAndUnrelatedCA(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))

	client := httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, nil)
	_, err := client.Do(context.Background(), httpapi.Request{Path: "/health"})
	requireCertificateVerificationError(t, err)

	unrelated := newTestCertificateAuthority(t, "Unrelated CA")
	pool, err := httpapi.LoadCACertPool(unrelated.writePEM(t, "unrelated.pem"))
	if err != nil {
		t.Fatalf("LoadCACertPool() error = %v", err)
	}
	client = httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, pool)
	_, err = client.Do(context.Background(), httpapi.Request{Path: "/health"})
	requireUnknownAuthorityError(t, err)
}

func TestNewWithCACertPoolPreservesHostnameVerification(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	server := startTLSServer(t, authority.issueWrongHostnameLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))

	pool, err := httpapi.LoadCACertPool(authority.writePEM(t, "ca.pem"))
	if err != nil {
		t.Fatalf("LoadCACertPool() error = %v", err)
	}
	client := httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, pool)
	_, err = client.Do(context.Background(), httpapi.Request{Path: "/health"})
	requireHostnameError(t, err)
}

func TestNewWithCACertPoolPreservesExpiryVerification(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	server := startTLSServer(t, authority.issueExpiredLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	}))

	pool, err := httpapi.LoadCACertPool(authority.writePEM(t, "ca.pem"))
	if err != nil {
		t.Fatalf("LoadCACertPool() error = %v", err)
	}
	client := httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, pool)
	_, err = client.Do(context.Background(), httpapi.Request{Path: "/health"})
	requireCertificateInvalidError(t, err, x509.Expired)
}

func TestNewWithCACertPoolTrustsPEMBundle(t *testing.T) {
	first := newTestCertificateAuthority(t, "First CA")
	second := newTestCertificateAuthority(t, "Second CA")
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = writer.Write([]byte(`{}`))
	})
	firstServer := startTLSServer(t, first.issueLoopback(t), handler)
	secondServer := startTLSServer(t, second.issueLoopback(t), handler)

	pool, err := httpapi.LoadCACertPool(writePEMBundle(t, "bundle.pem", first.certificate.Raw, second.certificate.Raw))
	if err != nil {
		t.Fatalf("LoadCACertPool() error = %v", err)
	}
	for _, server := range []*httptest.Server{firstServer, secondServer} {
		client := httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, pool)
		if _, err := client.Do(context.Background(), httpapi.Request{Path: "/health"}); err != nil {
			t.Fatalf("Do() against %s with the bundled CAs: %v", server.URL, err)
		}
	}
}

func TestAppendCACertFileAugmentsBasePool(t *testing.T) {
	base := newTestCertificateAuthority(t, "Base CA")
	added := newTestCertificateAuthority(t, "Added CA")
	basePool := x509.NewCertPool()
	basePool.AddCert(base.certificate)

	pool, err := httpapi.AppendCACertFile(basePool, added.writePEM(t, "added.pem"))
	if err != nil {
		t.Fatalf("AppendCACertFile() error = %v", err)
	}
	for name, authority := range map[string]testCertificateAuthority{"base": base, "added": added} {
		leaf, err := x509.ParseCertificate(authority.issueLoopback(t).Certificate[0])
		if err != nil {
			t.Fatalf("parse %s leaf: %v", name, err)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
			t.Errorf("verify leaf signed by the %s CA against the augmented pool: %v", name, err)
		}
	}

	// The caller's pool is cloned, not mutated: the base pool alone must
	// still not verify the added authority's certificates.
	addedLeaf, err := x509.ParseCertificate(added.issueLoopback(t).Certificate[0])
	if err != nil {
		t.Fatalf("parse added leaf: %v", err)
	}
	if _, err := addedLeaf.Verify(x509.VerifyOptions{Roots: basePool}); err == nil {
		t.Error("the base pool was mutated by AppendCACertFile")
	}
}

func TestLoadCACertPoolRejectsInvalidFiles(t *testing.T) {
	invalid := map[string]string{
		"missing file":     filepath.Join(t.TempDir(), "missing.pem"),
		"directory":        t.TempDir(),
		"empty file":       writeTestFile(t, "empty.pem", ""),
		"invalid PEM":      writeTestFile(t, "garbage.pem", "not a certificate"),
		"private key only": writeTestFile(t, "keys.pem", "-----BEGIN PRIVATE KEY-----\ndGVzdA==\n-----END PRIVATE KEY-----\n"),
	}
	for name, path := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := httpapi.LoadCACertPool(path); err == nil || !strings.Contains(err.Error(), "CA certificate file") {
				t.Errorf("LoadCACertPool(%s) error = %v, want a CA certificate file error", name, err)
			}
		})
	}
}

func TestLoadCACertPoolEmptyPathReturnsNil(t *testing.T) {
	pool, err := httpapi.LoadCACertPool("")
	if err != nil {
		t.Fatalf("LoadCACertPool(\"\") error = %v", err)
	}
	if pool != nil {
		t.Errorf("pool = %v, want nil for an empty path", pool)
	}
}

// requireCertificateVerificationError asserts that err is (or wraps) a TLS
// certificate verification failure, distinguishing it from unrelated network
// or connection errors. It is used for the default-trust scenario, where the
// inner error type is platform-dependent: operating systems with a system
// verifier, such as macOS, report their own error instead of
// x509.UnknownAuthorityError.
func requireCertificateVerificationError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("Do() error = nil, want a certificate verification failure")
	}
	var verification *tls.CertificateVerificationError
	if !errors.As(err, &verification) {
		t.Fatalf("Do() error = %v, want a TLS certificate verification failure", err)
	}
}

// requireUnknownAuthorityError asserts that err is (or wraps)
// x509.UnknownAuthorityError. Custom certificate pools always use the
// pure-Go verifier, so the type is deterministic across platforms.
func requireUnknownAuthorityError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("Do() error = nil, want an unknown-authority verification failure")
	}
	var unknownAuthority x509.UnknownAuthorityError
	if !errors.As(err, &unknownAuthority) {
		t.Fatalf("Do() error = %v, want x509.UnknownAuthorityError", err)
	}
}

func requireHostnameError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("Do() error = nil, want a hostname verification failure")
	}
	var hostname x509.HostnameError
	if !errors.As(err, &hostname) {
		t.Fatalf("Do() error = %v, want x509.HostnameError", err)
	}
}

func requireCertificateInvalidError(t *testing.T, err error, reason x509.InvalidReason) {
	t.Helper()
	if err == nil {
		t.Fatalf("Do() error = nil, want a certificate-invalid error with reason %v", reason)
	}
	var invalid x509.CertificateInvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("Do() error = %v, want x509.CertificateInvalidError", err)
	}
	if invalid.Reason != reason {
		t.Fatalf("certificate invalid reason = %v, want %v", invalid.Reason, reason)
	}
}

// TestVerificationErrorAssertionsRejectUnrelatedFailures is a negative
// control for the typed assertions: a plain connection failure must not
// satisfy any of them, so the strengthened tests can only pass on genuine
// certificate verification errors.
func TestVerificationErrorAssertionsRejectUnrelatedFailures(t *testing.T) {
	client := httpapi.New("http://127.0.0.1:1", "", 5*time.Second)
	_, err := client.Do(context.Background(), httpapi.Request{Path: "/health"})
	if err == nil {
		t.Fatal("Do() error = nil, want a connection failure")
	}
	var verification *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	for name, matched := range map[string]bool{
		"*tls.CertificateVerificationError": errors.As(err, &verification),
		"x509.UnknownAuthorityError":        errors.As(err, &unknownAuthority),
		"x509.HostnameError":                errors.As(err, &hostname),
		"x509.CertificateInvalidError":      errors.As(err, &invalid),
	} {
		if matched {
			t.Errorf("a connection failure matched %s", name)
		}
	}
}
