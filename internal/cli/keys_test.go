package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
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

// TestKeysValidateKeyFile covers the behavioral contract of `keys validate
// --key-file`: the file content is read and trimmed, validation succeeds,
// and the missing-file and no-credential errors are clear. The complete key
// never needs to appear in the process argument list.
func TestKeysValidateKeyFile(t *testing.T) {
	var submittedKey string
	server := keyServiceServer(t, func(method, path string, body []byte) {
		if path != "/internal/v1/api-keys/validate" {
			return
		}
		var request struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("unmarshal validation body: %v", err)
		}
		submittedKey = request.Key
	})
	defer server.Close()

	keyPath := filepath.Join(t.TempDir(), "api-key")
	// Surrounding whitespace is trimmed, matching hand-edited key files.
	if err := os.WriteFile(keyPath, []byte(" sk-file-key\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "keys", "validate", "--key-file", keyPath})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if submittedKey != "sk-file-key" {
		t.Errorf("submitted key = %q, want the trimmed file content", submittedKey)
	}
	var result struct {
		Valid bool   `json:"valid"`
		KeyID string `json:"keyId"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode validation result: %v", err)
	}
	if !result.Valid || result.KeyID != "key-id" {
		t.Errorf("validation result = %+v, want valid with the key id", result)
	}

	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "keys", "validate", "--key-file", filepath.Join(t.TempDir(), "missing")})
	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "read key file") {
		t.Fatalf("missing key file error = %v, want the read error", err)
	}

	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "keys", "validate"})
	err = command.Execute()
	if err == nil || !strings.Contains(err.Error(), "set --key or --key-file") {
		t.Fatalf("no credential error = %v, want the --key or --key-file error", err)
	}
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

	const want = `API key created
  ID: key-id
  Name: dev
  Key: sk-oai-secret
  Prefix: sk-oai-prefix
  Created: 2026-11-21T12:00:00Z
`
	if stdout.String() != want || stderr.Len() != 0 {
		t.Error("successful text output differs from the key creation contract")
	}
}

type limitedKeyOutput struct {
	limit    int
	written  int
	attempts int
	failure  error
}

func (output *limitedKeyOutput) Write(data []byte) (int, error) {
	output.attempts++
	written := min(len(data), output.limit-output.written)
	output.written += written
	if written < len(data) {
		return written, output.failure
	}
	return written, nil
}

func TestKeysCreateCommandOutputFailure(t *testing.T) {
	const key = "synthetic-one-time-output-key"
	const deliveredHeader = len("API key created\n")
	const confirmed = "API key creation was confirmed, but credential delivery failed. "
	const recovery = "Reconcile key ID \"fixture-id\" before retrying."
	const recentKeys = "Reconcile the caller's recent keys, including ephemeral keys, before retrying."
	sinkFailure := fmt.Errorf("synthetic writer detail containing %s", key)
	for _, tc := range []struct {
		name              string
		args              []string
		limit, writes     int
		failure           error
		id, key, guidance string
	}{
		{"text zero bytes", []string{"--name", "dev"}, 0, 1, sinkFailure, "fixture-id", key, recovery},
		{"text partial write with error", []string{"--name", "dev"}, deliveredHeader + 3, 2, sinkFailure, "fixture-id", key, recovery},
		{"text short write without error", []string{"--ephemeral"}, deliveredHeader + 3, 2, nil, "fixture-id", key, recovery},
		{"JSON write error", []string{"--name", "dev", "--json"}, 0, 1, sinkFailure, "fixture-id", key, recovery},
		{"JSON short write without error", []string{"--ephemeral", "--json"}, 3, 1, nil, "fixture-id", key, recovery},
		{"identifier echoes key", []string{"--ephemeral", "--json"}, 0, 1, sinkFailure, "id-" + key, key, recentKeys},
		{"quoted identifier echoes key", []string{"--ephemeral", "--json"}, 0, 1, sinkFailure, "sk-oai-fixture\u202eid", `sk-oai-fixture\u202eid`, recentKeys},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/api-keys" {
					t.Error("unexpected request after key creation")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusCreated)
				fmt.Fprintf(w, `{"id":%q,"key":%q}`, tc.id, tc.key)
			}))
			defer server.Close()

			stdout := &limitedKeyOutput{limit: tc.limit, failure: tc.failure}
			var stderr bytes.Buffer
			command := cli.NewRootCommand(stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create"}, tc.args...))
			err := command.Execute()
			if err == nil || err.Error() != confirmed+tc.guidance {
				t.Error("expected confirmed-creation guidance after output failure")
			}
			diagnostic := stderr.String()
			if err != nil {
				diagnostic += "\n" + err.Error()
			}
			if strings.Contains(diagnostic, tc.key) {
				t.Error("diagnostic exposed the one-time key")
			}
			if strings.Contains(diagnostic, sinkFailure.Error()) {
				t.Error("diagnostic exposed the writer error")
			}
			if stdout.written != tc.limit || stdout.attempts != tc.writes {
				t.Errorf("wrote %d bytes in %d attempts, want %d bytes in %d attempts", stdout.written, stdout.attempts, tc.limit, tc.writes)
			}
			if count := requests.Load(); count != 1 {
				t.Errorf("made %d requests, want exactly one POST", count)
			}
		})
	}
}

func TestKeysCreateCommandProtectsConfiguredCredentials(t *testing.T) {
	const effective = "synthetic-effective-token"
	const ambient = "synthetic-ambient-token"
	for _, tc := range []struct {
		name, wantUser string
		global, local  []string
	}{
		{
			name: "ambient reused as name after override", wantUser: "alice",
			global: []string{"--token", effective, "--username", "alice", "--groups", "GE"},
			local:  []string{"--name", ambient},
		},
		{
			name: "ambient reused as caller after empty override", wantUser: ambient,
			global: []string{"--token", "", "--username", ambient, "--groups", "GE"},
			local:  []string{"--name", "safe-key"},
		},
		{
			name: "both configured credentials reused", wantUser: ambient,
			global: []string{"--token", effective, "--username", ambient, "--groups", "GE"},
			local:  []string{"--name", effective},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENMAAS_TOKEN", ambient)
			var requests atomic.Int32
			var authorization, username string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				authorization = r.Header.Get("Authorization")
				username = r.Header.Get("X-MaaS-Username")
				http.Error(w, "upstream-body", http.StatusBadGateway)
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			args := append([]string{"--server", server.URL}, tc.global...)
			args = append(args, "keys", "create")
			args = append(args, tc.local...)
			command.SetArgs(args)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), "could not be confirmed") {
				t.Fatalf("Execute() error = %v, want the ambiguous failure", err)
			}
			if requests.Load() != 1 {
				t.Fatalf("requests = %d, want one", requests.Load())
			}
			if authorization != "" || username != tc.wantUser {
				t.Errorf("request headers changed: authorization=%q username=%q", authorization, username)
			}
			diagnostic := err.Error() + stderr.String()
			for _, secret := range []string{effective, ambient} {
				if strings.Contains(diagnostic, secret) {
					t.Errorf("diagnostic exposed %q: %v", secret, err)
				}
			}
		})
	}
}

func TestKeysCreateCommandOutputFailureGuardsConfiguredCredentials(t *testing.T) {
	const effective = "synthetic-effective-token"
	const ambient = "synthetic-ambient-token"
	const key = "synthetic-one-time-output-key"
	const confirmed = "API key creation was confirmed, but credential delivery failed. "
	const recentKeys = "Reconcile the caller's recent keys, including ephemeral keys, before retrying."
	const safeID = "Reconcile key ID \"fixture-id\" before retrying."
	sinkFailure := fmt.Errorf("synthetic writer detail containing %s", key)
	for _, tc := range []struct {
		name, flagToken, envToken, id, guidance string
	}{
		{"effective token in returned ID", effective, ambient, effective, recentKeys},
		{"ambient token in returned ID", effective, ambient, ambient, recentKeys},
		{"quoted ID overlaps configured quote", `"`, "", "fixture-id", recentKeys},
		{"returned ID contains issued key", effective, ambient, "id-" + key, recentKeys},
		{"safe returned ID preserved", effective, ambient, "fixture-id", safeID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENMAAS_TOKEN", tc.envToken)
			var requests atomic.Int32
			var authorization string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				authorization = r.Header.Get("Authorization")
				w.WriteHeader(http.StatusCreated)
				fmt.Fprintf(w, `{"id":%q,"key":%q}`, tc.id, key)
			}))
			defer server.Close()
			stdout := &limitedKeyOutput{limit: 0, failure: sinkFailure}
			var stderr bytes.Buffer
			command := cli.NewRootCommand(stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", tc.flagToken, "--username", "alice", "--groups", "GE", "--json", "keys", "create", "--name", "dev"})
			err := command.Execute()
			if err == nil || err.Error() != confirmed+tc.guidance {
				t.Fatalf("Execute() error = %v, want %q", err, confirmed+tc.guidance)
			}
			if requests.Load() != 1 || authorization != "" {
				t.Errorf("requests=%d authorization=%q, want one request with no bearer", requests.Load(), authorization)
			}
			diagnostic := err.Error() + stderr.String()
			for _, secret := range []string{tc.flagToken, tc.envToken, key, sinkFailure.Error()} {
				if secret != "" && strings.Contains(diagnostic, secret) {
					t.Errorf("diagnostic exposed %q: %v", secret, err)
				}
			}
		})
	}
}

func TestKeysCreateCommandEscapesNonPrintableCaller(t *testing.T) {
	const token = "synthetic-effective-token"
	caller := "alice\x01bob"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream-body", http.StatusBadGateway)
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", token, "--username", caller, "--groups", "GE", "keys", "create", "--name", "safe-key"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the ambiguous failure")
	}
	diagnostic := err.Error() + stderr.String()
	if strings.ContainsRune(diagnostic, '\x01') {
		t.Error("diagnostic rendered a raw control character")
	}
	if !strings.Contains(diagnostic, `\x01`) {
		t.Errorf("diagnostic did not escape the control character: %q", diagnostic)
	}
	if !strings.Contains(diagnostic, `"safe-key"`) || strings.Contains(diagnostic, token) {
		t.Errorf("diagnostic lost safe guidance or exposed the token: %q", diagnostic)
	}
}

// TestKeysCreateCommandConfirmsMutation verifies that key creation success
// is confirmed by the verified MaaS response contract: the created record
// must carry a safe non-empty identifier and the one-time key value, and
// the mutation request must never follow a redirect. An empty, null,
// malformed or incomplete 2xx body is an unconfirmed mutation, not a
// success, and the one-time key value must never reach error output.
func TestKeysCreateCommandConfirmsMutation(t *testing.T) {
	const marker = "sk-oai-synthetic-marker"
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"empty 200 body", http.StatusOK, ""},
		{"204 without confirmation", http.StatusNoContent, ""},
		{"empty JSON object", http.StatusOK, "{}"},
		{"JSON null", http.StatusOK, "null"},
		{"malformed JSON", http.StatusOK, "{"},
		{"missing identifier", http.StatusOK, `{"key":"` + marker + `"}`},
		{"missing one-time key", http.StatusOK, `{"id":"key-id"}`},
		{"null identifier", http.StatusOK, `{"id":null,"key":"` + marker + `"}`},
		{"null one-time key", http.StatusOK, `{"id":"key-id","key":null}`},
		{"wrong identifier type", http.StatusOK, `{"id":7,"key":"` + marker + `"}`},
		{"whitespace identifier", http.StatusOK, `{"id":"  ","key":"` + marker + `"}`},
		{"whitespace one-time key", http.StatusOK, `{"id":"key-id","key":"   "}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(tc.status)
				_, _ = writer.Write([]byte(tc.body))
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want the unconfirmed mutation rejected")
			}
			combined := stdout.String() + stderr.String() + err.Error()
			if strings.Contains(combined, marker) {
				t.Error("rejection disclosed the one-time key value")
			}
			if strings.Contains(stdout.String(), `"id"`) || strings.Contains(stdout.String(), "Created API key") {
				t.Errorf("rejection produced a success confirmation:\n%s", stdout.String())
			}
		})
	}

	t.Run("valid confirmed response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusCreated)
			_, _ = writer.Write([]byte(`{"key":"` + marker + `","keyPrefix":"sk-oai-","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-30T12:00:00Z","ephemeral":false}`))
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), marker) {
			t.Errorf("output omitted the intentional one-time key delivery:\n%s", stdout.String())
		}
	})

	// The mutation must not follow redirects, including same-origin ones: a
	// followed redirect could act on another resource while the CLI reports
	// success. The destination must receive zero requests and the command
	// must not retry. The diagnostic preserves the redirect status, names
	// the requested key for reconciliation, and never discloses the
	// destination or untrusted body content.
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(fmt.Sprintf("redirect %d", code), func(t *testing.T) {
			var requests, destination int
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests++
				if request.URL.Path == "/redirect-destination" {
					destination++
					writer.WriteHeader(http.StatusOK)
					_, _ = writer.Write([]byte(`{"key":"` + marker + `","id":"key-id","name":"dev"}`))
					return
				}
				writer.Header().Set("Location", "/redirect-destination")
				http.Error(writer, marker, code)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want the redirect rejected")
			}
			if destination != 0 {
				t.Fatalf("redirect destination received %d request(s)", destination)
			}
			if requests != 1 {
				t.Fatalf("total requests = %d, want exactly one with no retry", requests)
			}
			message := stdout.String() + stderr.String() + err.Error()
			if strings.Contains(message, marker) || strings.Contains(message, "/redirect-destination") {
				t.Error("redirect rejection disclosed the one-time key value or the destination")
			}
			if !strings.Contains(message, fmt.Sprintf("%d", code)) {
				t.Errorf("redirect status %d not preserved: %v", code, err)
			}
			if !strings.Contains(message, `"dev"`) {
				t.Errorf("named-key reconciliation guidance missing the requested name: %v", err)
			}
		})
	}

	// A remote failure after the request was sent leaves the creation
	// outcome uncertain: the diagnostic must preserve the HTTP status, carry
	// reconciliation guidance naming the requested key, and never echo an
	// error body that may contain a newly issued credential.
	t.Run("error response with a newly issued credential", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			http.Error(writer, `{"error":"`+marker+`"}`, http.StatusBadGateway)
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the failed mutation rejected")
		}
		message := err.Error() + stdout.String() + stderr.String()
		for _, want := range []string{"could not be confirmed", "502", `"dev"`, "before retrying"} {
			if !strings.Contains(message, want) {
				t.Errorf("diagnostic missing %q: %v", want, err)
			}
		}
		if strings.Contains(message, marker) {
			t.Error("diagnostic disclosed the newly issued credential")
		}
		if strings.Contains(message, "definitely") || strings.Contains(message, "was not applied") {
			t.Error("diagnostic implied the backend performed no mutation")
		}
	})

	// Nameless ephemeral creation cannot name the key — the service
	// generated it — so the guidance directs the operator to the caller's
	// recent keys, including ephemeral entries.
	t.Run("nameless ephemeral guidance", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			http.Error(writer, "unavailable", http.StatusServiceUnavailable)
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--ephemeral"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the failed mutation rejected")
		}
		message := err.Error() + stderr.String()
		for _, want := range []string{"could not be confirmed", "ephemeral", "recent keys", "user@example.com"} {
			if !strings.Contains(message, want) {
				t.Errorf("ephemeral guidance missing %q: %v", want, err)
			}
		}
	})

	// An ambiguous response-body failure carries the same reconciliation
	// guidance without implying the backend performed no mutation. The
	// fixture records that the intended mutation request was received and
	// then fails mid-body with untrusted content in the stream, so the
	// rejection cannot be an unrelated HTTP error short-circuiting the
	// handler, and the untrusted text must not reach the diagnostic.
	t.Run("ambiguous transport failure", func(t *testing.T) {
		const marker = "synthetic-untrusted-secret"
		var received int
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			received++
			// The intended handler executed: acknowledge the request, then
			// fail mid-body with a Content-Length longer than the body
			// actually written, so reading the response fails after
			// untrusted content has entered the stream.
			writer.Header().Set("Content-Type", "application/json")
			writer.Header().Set("Content-Length", "4096")
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write([]byte(`{"key":"` + marker + `","id":"key-i`))
			if flusher, ok := writer.(http.Flusher); ok {
				flusher.Flush()
			}
			if hijacker, ok := writer.(http.Hijacker); ok {
				if connection, _, err := hijacker.Hijack(); err == nil {
					_ = connection.Close()
					return
				}
			}
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "create", "--name", "dev"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the transport failure rejected")
		}
		if received != 1 {
			t.Fatalf("mutation requests = %d, want exactly one with no retry", received)
		}
		message := err.Error() + stderr.String() + stdout.String()
		for _, want := range []string{"could not be confirmed", `"dev"`, "before retrying", "request failed"} {
			if !strings.Contains(message, want) {
				t.Errorf("diagnostic missing %q: %v", want, err)
			}
		}
		if strings.Contains(message, marker) {
			t.Error("body-read failure disclosed untrusted stream content")
		}
		if strings.Contains(message, "definitely") || strings.Contains(message, "was not applied") {
			t.Error("diagnostic implied the backend performed no mutation")
		}
	})

	// The synthetic bulk-create workflow must surface the generated key
	// name in its failure diagnostics.
	t.Run("bulk create guidance names the generated key", func(t *testing.T) {
		var createdName string
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			switch request.URL.Path {
			case "/api/v1/users":
				respondWithCreatedPartner(t, writer, request)
			default:
				if !strings.HasPrefix(request.URL.Path, "/api/v1/users/") || !strings.HasSuffix(request.URL.Path, "/keys") {
					t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
					return
				}
				var body struct {
					Name string `json:"name"`
				}
				_ = json.NewDecoder(request.Body).Decode(&body)
				createdName = body.Name
				http.Error(writer, "key service unavailable", http.StatusBadGateway)
			}
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "bulk-create", "--count", "1", "--create-keys", "--maas-server", server.URL, "--maas-username", "bulk@example.com", "--maas-groups", "GE"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the failed bulk creation rejected")
		}
		if createdName == "" {
			t.Fatal("the fixture did not capture the generated key name")
		}
		if !strings.Contains(err.Error(), createdName) {
			t.Errorf("bulk failure diagnostic omitted the generated key name %q: %v", createdName, err)
		}
		if !strings.Contains(err.Error(), "created_users=1 created_keys=0") {
			t.Errorf("bulk failure diagnostic omitted confirmed progress: %v", err)
		}
	})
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

	const want = `{
  "key": "sk-oai-secret",
  "keyPrefix": "sk-oai-prefix",
  "id": "key-id",
  "name": "dev",
  "subscription": "",
  "createdAt": "2026-11-21T12:00:00Z",
  "ephemeral": false
}
`
	if stdout.String() != want || stderr.Len() != 0 {
		t.Error("successful JSON output differs from the key creation contract")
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

func TestKeysPositionalArgumentValidation(t *testing.T) {
	requests := 0
	server := keyServiceServer(t, func(method, path string, body []byte) {
		requests++
	})
	defer server.Close()

	tests := [][]string{
		{"keys", "get"},
		{"keys", "get", "key-id", "unexpected"},
		{"keys", "revoke"},
		{"keys", "revoke", "key-id", "unexpected"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE"}, args...))
			var err error
			func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						t.Errorf("command panicked instead of validating arguments: %v", recovered)
					}
				}()
				err = command.Execute()
			}()
			if err == nil {
				t.Fatal("Execute() error = nil, want an argument validation error")
			}
			if !strings.Contains(err.Error(), "arg") {
				t.Errorf("Execute() error = %v, want an argument count error", err)
			}
		})
	}
	if requests != 0 {
		t.Errorf("invalid invocations initiated %d HTTP request(s)", requests)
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

// TestKeysListIdentityAndFilterSeparation verifies the final separated
// semantics: the caller identity comes from the persistent --username flag
// or ENMAAS_USERNAME in either flag position, and the search filter comes
// only from --filter-username.
// TestKeysListCommandPaginationMetadata verifies the search pagination
// contract at the MaaS boundary: the pinned service always serializes
// has_more, so a missing, null or incorrectly typed value is a contract
// violation that fails closed instead of decoding to a false "complete"
// listing. Explicit true and false remain valid.
func TestKeysListCommandPaginationMetadata(t *testing.T) {
	const body = `{"object":"list","data":[{"id":"key-id","name":"dev","username":"user@example.com","subscription":"","tenant":"t","creationDate":"2026-11-30T12:00:00Z","status":"active","ephemeral":false}]`
	for _, tc := range []struct {
		name     string
		body     string
		succeeds bool
		more     string
	}{
		{"explicit false", body + `,"has_more":false}`, true, `"has_more": false`},
		{"explicit true", body + `,"has_more":true}`, true, `"has_more": true`},
		{"missing has_more", body + `}`, false, ""},
		{"null has_more", body + `,"has_more":null}`, false, ""},
		{"incorrectly typed has_more", body + `,"has_more":"yes"}`, false, ""},
		{"empty body", "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				_, _ = writer.Write([]byte(tc.body))
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "--json", "keys", "list"})
			err := command.Execute()
			if tc.succeeds {
				if err != nil {
					t.Fatalf("Execute() error = %v", err)
				}
				if !strings.Contains(stdout.String(), tc.more) || !strings.Contains(stdout.String(), "key-id") {
					t.Errorf("listing output = %q", stdout.String())
				}
				return
			}
			if err == nil {
				t.Fatal("Execute() error = nil, want invalid pagination metadata rejected")
			}
			if strings.Contains(stdout.String(), "key-id") {
				t.Errorf("rejected response produced listing output: %q", stdout.String())
			}
			message := err.Error() + stderr.String()
			if strings.Contains(message, "unexpected end") || strings.Contains(message, "cannot unmarshal") || strings.Contains(message, "key-id") {
				t.Errorf("diagnostic is not controlled: %v", err)
			}
		})
	}
}

func TestKeysListIdentityAndFilterSeparation(t *testing.T) {
	var identityHeader string
	var requestBody map[string]any
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodPost || request.URL.Path != "/v1/api-keys/search" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		identityHeader = request.Header.Get("X-MaaS-Username")
		body, _ := io.ReadAll(request.Body)
		requestBody = map[string]any{}
		_ = json.Unmarshal(body, &requestBody)
		_, _ = writer.Write([]byte(`{"object":"list","data":[],"has_more":false}`))
	}))
	defer server.Close()

	filterOf := func(t *testing.T) any {
		t.Helper()
		filters, _ := requestBody["filters"].(map[string]any)
		if filters == nil {
			return nil
		}
		return filters["username"]
	}
	run := func(t *testing.T, env map[string]string, args ...string) {
		t.Helper()
		for key, value := range env {
			t.Setenv(key, value)
		}
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(append([]string{"--server", server.URL}, args...))
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
	}
	assertPair := func(t *testing.T, identity string, filter any) {
		t.Helper()
		if identityHeader != identity {
			t.Errorf("X-MaaS-Username = %q, want %q", identityHeader, identity)
		}
		if filterOf(t) != filter {
			t.Errorf("filters.username = %v, want %v", filterOf(t), filter)
		}
	}

	t.Run("persistent flag before the command", func(t *testing.T) {
		run(t, nil, "--username", "admin@example.com", "keys", "list")
		assertPair(t, "admin@example.com", nil)
	})

	t.Run("persistent flag after the command", func(t *testing.T) {
		run(t, nil, "keys", "list", "--username", "admin@example.com")
		assertPair(t, "admin@example.com", nil)
	})

	t.Run("environment identity", func(t *testing.T) {
		run(t, map[string]string{"ENMAAS_USERNAME": "env-admin@example.com"}, "keys", "list")
		assertPair(t, "env-admin@example.com", nil)
	})

	t.Run("explicit flag overrides environment identity", func(t *testing.T) {
		run(t, map[string]string{"ENMAAS_USERNAME": "env-admin@example.com"}, "--username", "flag-admin@example.com", "keys", "list")
		assertPair(t, "flag-admin@example.com", nil)
	})

	t.Run("independent filter with flag identity", func(t *testing.T) {
		run(t, nil, "--username", "admin@example.com", "keys", "list", "--filter-username", "target@example.com")
		assertPair(t, "admin@example.com", "target@example.com")
	})

	t.Run("independent filter with environment identity", func(t *testing.T) {
		run(t, map[string]string{"ENMAAS_USERNAME": "env-admin@example.com"}, "keys", "list", "--filter-username", "target@example.com")
		assertPair(t, "env-admin@example.com", "target@example.com")
	})

	t.Run("explicit empty filter is omitted", func(t *testing.T) {
		run(t, nil, "--username", "admin@example.com", "keys", "list", "--filter-username", "")
		assertPair(t, "admin@example.com", nil)
	})

	t.Run("missing identity rejected before requests", func(t *testing.T) {
		before := requests
		t.Setenv("ENMAAS_USERNAME", "")
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "keys", "list"})
		err := command.Execute()
		if err == nil || !strings.Contains(err.Error(), "--username is required") {
			t.Fatalf("Execute() error = %v, want a missing-username error", err)
		}
		if requests != before {
			t.Errorf("missing identity initiated %d HTTP request(s)", requests-before)
		}
	})
}

func TestKeysListAuthorizationFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var searchRequest struct {
			Filters struct {
				Username string `json:"username"`
			} `json:"filters"`
		}
		_ = json.Unmarshal(body, &searchRequest)
		if searchRequest.Filters.Username != "" && searchRequest.Filters.Username != request.Header.Get("X-MaaS-Username") {
			http.Error(writer, `{"error":"cannot search another user's keys"}`, http.StatusForbidden)
			return
		}
		_, _ = writer.Write([]byte(`{"object":"list","data":[],"has_more":false}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--username", "admin@example.com", "keys", "list", "--filter-username", "other@example.com"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the server's authorization rejection to surface")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "cannot search another user's keys") {
		t.Errorf("Execute() error = %v, want the 403 authorization failure", err)
	}
}

func TestKeysGetRevokeIdentity(t *testing.T) {
	var method, path, identityHeader string
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		method = request.Method
		path = request.URL.Path
		identityHeader = request.Header.Get("X-MaaS-Username")
		status := "active"
		if request.Method == http.MethodDelete {
			status = "revoked"
		}
		_, _ = fmt.Fprintf(writer, `{"id":"key-id","status":%q}`, status)
	}))
	defer server.Close()

	t.Setenv("ENMAAS_USERNAME", "")
	for _, args := range [][]string{
		{"keys", "get", "key-id"},
		{"keys", "revoke", "key-id"},
	} {
		t.Run("missing identity "+strings.Join(args, " "), func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL}, args...))
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want a missing-username error")
			}
			if !strings.Contains(err.Error(), "--username is required") {
				t.Errorf("Execute() error = %v", err)
			}
			if requests != 0 {
				t.Errorf("missing identity initiated %d HTTP request(s)", requests)
			}
		})
	}

	t.Run("explicit username", func(t *testing.T) {
		requests = 0
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "flag-user@example.com", "keys", "get", "key-id"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if method != http.MethodGet || path != "/v1/api-keys/key-id" || identityHeader != "flag-user@example.com" {
			t.Errorf("request = %s %s identity %q", method, path, identityHeader)
		}
	})

	t.Run("environment username", func(t *testing.T) {
		requests = 0
		t.Setenv("ENMAAS_USERNAME", "env-user@example.com")
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "keys", "revoke", "key-id"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if method != http.MethodDelete || path != "/v1/api-keys/key-id" || identityHeader != "env-user@example.com" {
			t.Errorf("request = %s %s identity %q", method, path, identityHeader)
		}
	})

	t.Run("username only without groups", func(t *testing.T) {
		requests = 0
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "solo-user@example.com", "keys", "get", "key-id"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if identityHeader != "solo-user@example.com" {
			t.Errorf("X-MaaS-Username = %q", identityHeader)
		}
	})
}

func TestKeysGetRevokeValidateKeyID(t *testing.T) {
	var method, path string
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		method = request.Method
		path = request.URL.Path
		status := "active"
		if request.Method == http.MethodDelete {
			status = "revoked"
		}
		_, _ = fmt.Fprintf(writer, `{"id":"key-id","status":%q}`, status)
	}))
	defer server.Close()

	invalid := []string{"", "   ", "key/id", "../key", "key?id=1", "key#frag", "key%2Fid", ".", "..", "key id", "\x01key"}
	for _, id := range invalid {
		for _, verb := range []string{"get", "revoke"} {
			t.Run(verb+" "+strconv.Quote(id), func(t *testing.T) {
				requests = 0
				var stdout, stderr bytes.Buffer
				command := cli.NewRootCommand(&stdout, &stderr)
				command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "keys", verb, id})
				err := command.Execute()
				if err == nil {
					t.Fatal("Execute() error = nil, want an invalid-identifier rejection")
				}
				if !strings.Contains(err.Error(), "invalid API key ID") {
					t.Errorf("Execute() error = %v, want an invalid API key ID rejection", err)
				}
				if strings.Contains(err.Error(), id) && strings.TrimSpace(id) != "" {
					t.Errorf("Execute() error echoed the malformed identifier: %v", err)
				}
				if requests != 0 {
					t.Errorf("invalid identifier initiated %d HTTP request(s)", requests)
				}
			})
		}
	}

	t.Run("valid identifiers construct the intended paths", func(t *testing.T) {
		requests = 0
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "get", "key-id"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if method != http.MethodGet || path != "/v1/api-keys/key-id" {
			t.Errorf("get request = %s %s", method, path)
		}
		command = cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--username", "user@example.com", "--groups", "GE", "keys", "revoke", "key-id"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if method != http.MethodDelete || path != "/v1/api-keys/key-id" {
			t.Errorf("revoke request = %s %s", method, path)
		}
	})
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

func TestKeysValidateErrorRedactsKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "validation failed for sk-validate-secret", http.StatusInternalServerError)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "keys", "validate", "--key", "sk-validate-secret"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want a validation failure")
	}
	if strings.Contains(err.Error(), "sk-validate-secret") {
		t.Errorf("Execute() error leaked the API key: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("Execute() error = %v, want the key redacted", err)
	}
}

func TestKeysValidateRefusesRedirects(t *testing.T) {
	requests := 0
	destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, destination.URL+"/validate", http.StatusTemporaryRedirect)
	}))
	defer source.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", source.URL, "keys", "validate", "--key", "sk-validate-secret"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the redirect to be refused")
	}
	if !strings.Contains(err.Error(), "307") && !strings.Contains(err.Error(), "redirect") {
		t.Errorf("Execute() error = %v, want a meaningful redirect failure", err)
	}
	if requests != 0 {
		t.Errorf("redirect destination received %d request(s) carrying the API key body", requests)
	}
	if strings.Contains(err.Error(), "sk-validate-secret") {
		t.Errorf("Execute() error leaked the API key: %v", err)
	}
}

func TestKeysGetAndRevokeRejectUnconfirmedOutput(t *testing.T) {
	for _, tc := range []struct {
		verb, id, body string
		status         int
	}{
		{"get", "expected-id", "{\"id\":\"untrusted-response-marker\",\"status\":\"active\"}", 200},
		{"revoke", "expected-id", "{\"id\":\"expected-id\",\"status\":\"active\"}", 200},
		{"revoke", "expected-id", "", 204},
		{"revoke", "fixture\u202eID", "untrusted-response-marker", 404},
	} {
		t.Run(tc.verb+"/"+strconv.Itoa(tc.status), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			for _, format := range [][]string{nil, {"--json"}} {
				requests.Store(0)
				var stdout, stderr bytes.Buffer
				cmd := cli.NewRootCommand(&stdout, &stderr)
				args := []string{"--server", server.URL, "--username", "fixture", "keys", tc.verb, tc.id}
				cmd.SetArgs(append(args, format...))
				err := cmd.Execute()
				if err == nil || stdout.Len() != 0 || requests.Load() != 1 {
					t.Fatalf("got %d requests, stdout %q, error %v", requests.Load(), stdout.String(), err)
				}
				if strings.ContainsAny(err.Error(), "\u202e") || strings.Contains(err.Error(), "untrusted-response-marker") {
					t.Fatalf("diagnostic included unsafe material: %q", err)
				}
			}
		})
	}
}

func TestExactKeyRejectsConfiguredBearerIdentifiers(t *testing.T) {
	const envToken = "synthetic-env-bearer"
	const flagToken = "synthetic-explicit-bearer"
	const opaqueID = "synthetic-opaque+key"
	for _, verb := range []string{"get", "revoke"} {
		for _, tc := range []struct {
			name, env, id string
			flags         []string
			reject        bool
		}{
			{"environment", " " + envToken + " ", envToken, nil, true},
			{"explicit override", envToken, flagToken, []string{"--token", flagToken}, true},
			{"overridden environment", envToken, envToken, []string{"--token", flagToken}, true},
			{"cleared override", envToken, envToken, []string{"--token="}, true},
			{"different opaque ID", envToken, opaqueID, []string{"--token", flagToken}, false},
		} {
			t.Run(verb+"/"+tc.name, func(t *testing.T) {
				t.Setenv("ENMAAS_TOKEN", tc.env)
				var requests atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if tc.reject {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					method := http.MethodGet
					if verb == "revoke" {
						method = http.MethodDelete
					}
					if r.Method != method || r.URL.Path != "/v1/api-keys/"+opaqueID ||
						r.Header.Get("Authorization") != "" {
						t.Error("unexpected exact-key request")
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"id": opaqueID, "status": "revoked"})
				}))
				defer server.Close()

				var stdout, stderr bytes.Buffer
				cmd := cli.NewRootCommand(&stdout, &stderr)
				args := []string{"--server", server.URL, "--username", "fixture", "--json"}
				args = append(args, tc.flags...)
				cmd.SetArgs(append(args, "keys", verb, tc.id))
				err := cmd.Execute()
				if tc.reject {
					if err == nil || !strings.Contains(err.Error(), "key identifier") ||
						!strings.Contains(err.Error(), "authentication credential") {
						t.Error("expected controlled key identifier guidance")
					}
					for _, output := range []string{fmt.Sprint(err), stdout.String(), stderr.String()} {
						if strings.Contains(output, envToken) || strings.Contains(output, flagToken) {
							t.Error("credential reached diagnostic or output")
						}
					}
					if requests.Load() != 0 || stdout.Len() != 0 {
						t.Errorf("rejected identifier made %d requests and produced %d stdout bytes", requests.Load(), stdout.Len())
					}
					return
				}
				if err != nil || requests.Load() != 1 || !strings.Contains(stdout.String(), opaqueID) {
					t.Fatalf("opaque identifier did not succeed with one request: %v", err)
				}
			})
		}
	}
}
