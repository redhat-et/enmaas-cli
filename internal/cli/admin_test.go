package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func TestUsersCreateCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/users" {
			t.Errorf("path = %q", request.URL.Path)
		}
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"user_id":"abcdefab-cdef-4abc-8def-abcdefabcdef","active":true,"tags":{"email":"user@example.com"}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "create", "--user-id", "abcdefab-cdef-4abc-8def-abcdefabcdef", "--email", "user@example.com", "--first-name", "Given", "--last-name", "Family"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "abcdefab-cdef-4abc-8def-abcdefabcdef") || !strings.Contains(stdout.String(), "user@example.com") {
		t.Errorf("output = %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "user-token") {
		t.Error("output leaked token")
	}
}

func TestUsersCreateCommandRejectsUnconfirmedCreation(t *testing.T) {
	const id = "abcdefab-cdef-4abc-8def-abcdefabcdef"
	const bearer = "synthetic-partner-token"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/users" ||
			r.Header.Get("Authorization") != "Bearer "+bearer {
			t.Error("unexpected creation request")
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"user_id":"`+bearer+`","active":true}`)
	}))
	defer server.Close()
	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", bearer, "users", "create", "--user-id", id, "--email", "user@example.com", "--json"})
	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "before retrying") ||
		strings.Contains(err.Error()+stderr.String(), bearer) || stdout.Len() != 0 || requests.Load() != 1 {
		t.Fatal("expected safe reconciliation, no success output, and exactly one creation request")
	}
}

func TestUsersCreateCommandReconciliationCredentialPrecedence(t *testing.T) {
	const id = "abcdefab-cdef-4abc-8def-abcdefabcdef"
	const ordinaryCredential = "synthetic-partner-token"
	const mixedID = "abcDEFab-Cdef-4abc-8def-abcdefABCdef"
	upperID := strings.ToUpper(id)
	for _, tc := range []struct {
		name, environment, flag, wantBearer string
		useFlag, omitID                     bool
	}{
		{"environment token", upperID, "", upperID, false, true},
		{"flag token overrides environment", ordinaryCredential, mixedID, mixedID, true, true},
		{"overridden environment still protected", mixedID, ordinaryCredential, ordinaryCredential, true, true},
		{"explicit empty flag still protects environment", upperID, "", "", true, true},
		{"ordinary UUID with overriding token", ordinaryCredential, "synthetic-override-token", "synthetic-override-token", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENMAAS_TOKEN", tc.environment)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				wantAuth := ""
				if tc.wantBearer != "" {
					wantAuth = "Bearer " + tc.wantBearer
				}
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/users" ||
					r.Header.Get("Authorization") != wantAuth {
					t.Error("unexpected creation request or credential precedence")
				}
				w.WriteHeader(http.StatusCreated)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			args := []string{"--server", server.URL, "users", "create", "--user-id", upperID, "--email", "user@example.com", "--json"}
			if tc.useFlag {
				args = append(args, "--token", tc.flag)
			}
			command.SetArgs(args)
			err := command.Execute()
			if err == nil || stdout.Len() != 0 || requests.Load() != 1 ||
				!strings.Contains(err.Error(), "requested account UUID") {
				t.Fatal("expected reconciliation after one creation request and no success output")
			}
			diagnostic := strings.ToLower(err.Error() + stderr.String() + stdout.String())
			for _, credential := range []string{tc.environment, tc.flag} {
				if credential != "" && strings.Contains(diagnostic, strings.ToLower(credential)) {
					t.Error("output exposed a configured credential or its normalized form")
				}
			}
			if strings.Contains(diagnostic, id) == tc.omitID {
				t.Error("unexpected account identifier visibility in the diagnostic")
			}
		})
	}
}

func TestUsersBulkCreateStopsAtUnconfirmedAccount(t *testing.T) {
	for _, confirmed := range []int{0, 1} {
		t.Run(fmt.Sprintf("after %d confirmed", confirmed), func(t *testing.T) {
			userIDs := make(chan string, 3)
			var accounts, keys atomic.Int32
			var mu sync.Mutex
			emails := map[string]string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method != http.MethodPost {
					t.Error("expected POST")
				}
				if r.URL.Path == "/api/v1/users" {
					var body struct {
						UserID string         `json:"user_id"`
						Tags   map[string]any `json:"tags"`
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil || body.UserID == "" {
						t.Error("unexpected account creation request")
					}
					userIDs <- body.UserID
					emails[body.UserID], _ = body.Tags["email"].(string)
					index := accounts.Add(1)
					w.WriteHeader(http.StatusCreated)
					if index <= int32(confirmed) {
						_, _ = fmt.Fprintf(w, `{"user_id":%q,"active":true}`, body.UserID)
					}
					return
				}
				id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/users/"), "/keys")
				var body struct {
					Name string `json:"name"`
				}
				if !strings.HasSuffix(r.URL.Path, "/keys") || emails[id] == "" || json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("unexpected partner key request")
				}
				keys.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]string{"id": "synthetic-key-id", "key": "synthetic-secret", "name": body.Name, "username": emails[id], "status": "active"})
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", "synthetic-partner-token", "users", "bulk-create", "--count", "3", "--create-keys", "--json"})
			err := command.Execute()
			if accounts.Load() != int32(confirmed+1) || keys.Load() != int32(confirmed) {
				t.Fatalf("request counts = %d accounts, %d keys; want %d accounts, %d keys", accounts.Load(), keys.Load(), confirmed+1, confirmed)
			}
			for i := 0; i < confirmed; i++ {
				<-userIDs
			}
			unconfirmedID := <-userIDs
			want := fmt.Sprintf("created_users=%d created_keys=%d", confirmed, confirmed)
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), unconfirmedID) || stdout.Len() != 0 || strings.Contains(err.Error()+stderr.String(), "synthetic-secret") {
				t.Fatal("expected confirmed counts and safe reconciliation, with no success output")
			}
		})
	}
}

func TestUsersBulkCreateCommandCreatesKeys(t *testing.T) {
	for _, tc := range []struct {
		legacy bool
		prefix string
	}{{false, "cli-bulk"}, {true, "cli-bulk"}, {true, "malformed-url"}, {false, "TeamA"}} {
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
				legacyURL := direct.URL + "#ignored-fragment"
				if tc.prefix == "malformed-url" {
					legacyURL = "http://[not-an-ip]:8080"
				}
				args = append(args, "--maas-server", legacyURL, "--maas-username", "admin", "--maas-groups", "GE")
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

func TestUsersBulkCreateCommandWithoutKeys(t *testing.T) {
	validUUID := func(value string) bool {
		parsed, err := uuid.Parse(value)
		return err == nil && parsed.String() == value
	}
	validEmail := func(email string) bool {
		if !strings.HasPrefix(email, "phase53b2-run-") || !strings.HasSuffix(email, "@example.com") {
			return false
		}
		suffix := strings.TrimSuffix(strings.TrimPrefix(email, "phase53b2-run-"), "@example.com")
		if len(suffix) != 12 {
			return false
		}
		for _, character := range suffix {
			if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
				return false
			}
		}
		return true
	}
	var requests int
	created := []struct{ userID, email, firstName, lastName string }{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/users" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		requests++
		var body struct {
			UserID string         `json:"user_id"`
			Tags   map[string]any `json:"tags"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		email, _ := body.Tags["email"].(string)
		firstName, _ := body.Tags["first_name"].(string)
		lastName, _ := body.Tags["last_name"].(string)
		created = append(created, struct{ userID, email, firstName, lastName string }{body.UserID, email, firstName, lastName})
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"user_id":"` + body.UserID + `","active":true,"tags":{}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "bulk-create", "--count", "2", "--email-prefix", "phase53b2-run"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if requests != 2 {
		t.Fatalf("creation requests = %d, want 2", requests)
	}
	if len(created) != 2 {
		t.Fatalf("created records = %d, want 2", len(created))
	}
	if created[0].userID == created[1].userID || !validUUID(created[0].userID) || !validUUID(created[1].userID) {
		t.Errorf("user IDs not distinct valid UUIDs: %q %q", created[0].userID, created[1].userID)
	}
	for _, record := range created {
		if !validEmail(record.email) {
			t.Errorf("email %q does not match the run-prefix format", record.email)
		}
		if record.firstName != "Bulk" {
			t.Errorf("first_name = %q, want Bulk", record.firstName)
		}
	}
	if created[0].lastName == created[1].lastName || (created[0].lastName != "1" && created[0].lastName != "2") ||
		(created[1].lastName != "1" && created[1].lastName != "2") {
		t.Errorf("last_name index tags = %q %q, want distinct 1 and 2", created[0].lastName, created[1].lastName)
	}
	if !strings.Contains(stdout.String(), "created_users=2") || !strings.Contains(stdout.String(), "created_keys=0") {
		t.Errorf("output = %q, want created_users=2 and created_keys=0", stdout.String())
	}
}

func TestUsersBulkCreateCommandPartialFailure(t *testing.T) {
	var requests int
	var persisted []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/users" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		requests++
		var body struct {
			UserID string `json:"user_id"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if requests == 1 {
			persisted = append(persisted, body.UserID)
			writer.WriteHeader(http.StatusCreated)
			_, _ = writer.Write([]byte(`{"user_id":"` + body.UserID + `","active":true,"tags":{}}`))
			return
		}
		http.Error(writer, "create partner user failed", http.StatusInternalServerError)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "bulk-create", "--count", "3", "--email-prefix", "phase53b2-partial"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the creation failure surfaced")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("Execute() error = %v, want the 500 status surfaced", err)
	}
	if requests != 2 {
		t.Fatalf("creation attempts = %d, want exactly 2 (the third requested creation is never attempted)", requests)
	}
	if len(persisted) != 1 {
		t.Fatalf("persisted creations = %d, want the first creation accounted for by the fixture", len(persisted))
	}
	if !strings.Contains(err.Error(), "created_users=1 created_keys=0") {
		t.Errorf("error did not report confirmed progress: %v", err)
	}
	if strings.Contains(stdout.String(), "created_users") {
		t.Errorf("output reported an aggregate result on failure: %q", stdout.String())
	}
}

// TestUsersProvisionCommandConfirmsMutation verifies that provisioning
// success is confirmed by the verified PriceTag response contract: the
// response must carry a non-empty user identifier and explicit role and
// active fields (an absent or null active field is distinct from an
// explicit false), the response must confirm explicitly requested role and
// active values, and the mutation request must never follow a redirect.
// An empty, null, malformed or incomplete 2xx body is an unconfirmed
// mutation, not a success.
func TestUsersProvisionCommandConfirmsMutation(t *testing.T) {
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
		{"missing identifier", http.StatusOK, `{"role":"user","active":true}`},
		{"null identifier", http.StatusOK, `{"user_id":null,"role":"user","active":true}`},
		{"wrong identifier type", http.StatusOK, `{"user_id":7,"role":"user","active":true}`},
		{"whitespace identifier", http.StatusOK, `{"user_id":"  ","role":"user","active":true}`},
		{"missing active field", http.StatusOK, `{"user_id":"user-id","role":"user"}`},
		{"null active field", http.StatusOK, `{"user_id":"user-id","role":"user","active":null}`},
		{"missing role field", http.StatusOK, `{"user_id":"user-id","active":true}`},
		{"blank role", http.StatusOK, `{"user_id":"user-id","role":"","active":true}`},
		{"whitespace role", http.StatusOK, `{"user_id":"user-id","role":"   ","active":true}`},
		{"wrong active type", http.StatusOK, `{"user_id":"user-id","role":"user","active":"yes"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(tc.status)
				_, _ = writer.Write([]byte(tc.body))
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want the unconfirmed mutation rejected")
			}
			if strings.Contains(stdout.String(), "user-id") || strings.Contains(stdout.String(), "Management user provisioned") {
				t.Errorf("rejection produced a success confirmation:\n%s", stdout.String())
			}
		})
	}

	// A valid confirmed response succeeds for creation, update and
	// suspension, including an explicit false active state.
	for _, tc := range []struct {
		name     string
		args     []string
		body     string
		wantRole string
	}{
		{"creation", []string{}, `{"user_id":"user-id","role":"user","active":true,"tags":{}}`, "user"},
		{"explicit false active state", []string{"--active=false"}, `{"user_id":"user-id","role":"user","active":false,"tags":{}}`, "user"},
		{"role update confirmed", []string{"--role", "admin"}, `{"user_id":"user-id","role":"admin","active":true,"tags":{}}`, "admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = writer.Write([]byte(tc.body))
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw"}, tc.args...))
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !strings.Contains(stdout.String(), "user-id") || !strings.Contains(stdout.String(), tc.wantRole) {
				t.Errorf("output = %q", stdout.String())
			}
		})
	}

	// The response must confirm explicitly requested values: the verified
	// storage reads the updated row back inside the same transaction.
	t.Run("requested role not confirmed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"user","active":true,"tags":{}}`))
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw", "--role", "admin"})
		if err := command.Execute(); err == nil {
			t.Fatal("Execute() error = nil, want the unconfirmed role rejected")
		}
	})
	t.Run("requested active state not confirmed", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"user","active":true,"tags":{}}`))
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw", "--active=false"})
		if err := command.Execute(); err == nil {
			t.Fatal("Execute() error = nil, want the unconfirmed active state rejected")
		}
	})

	// A remote failure after the request was sent leaves the mutation
	// outcome uncertain: the diagnostic must preserve the HTTP status,
	// carry reconciliation guidance naming the requested subject, and never
	// echo the untrusted response body (which may contain newly issued or
	// unrelated secrets).
	t.Run("error response with untrusted content", func(t *testing.T) {
		const marker = "synthetic-untrusted-secret"
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			http.Error(writer, `{"error":"`+marker+`"}`, http.StatusBadGateway)
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the failed mutation rejected")
		}
		message := err.Error() + stdout.String() + stderr.String()
		for _, want := range []string{"could not be confirmed", "502", "octo-claw", "before retrying"} {
			if !strings.Contains(message, want) {
				t.Errorf("diagnostic missing %q: %v", want, err)
			}
		}
		if strings.Contains(message, marker) {
			t.Error("diagnostic disclosed untrusted response content")
		}
		if strings.Contains(message, "definitely") || strings.Contains(message, "was not applied") {
			t.Error("diagnostic implied the backend performed no mutation")
		}
	})

	// A transport failure after the request was sent is equally ambiguous
	// and must carry the same guidance.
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
			_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"user","active":true,"tags":{"x":"` + marker))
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
		command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the transport failure rejected")
		}
		if received != 1 {
			t.Fatalf("mutation requests = %d, want exactly one with no retry", received)
		}
		message := err.Error() + stderr.String() + stdout.String()
		for _, want := range []string{"could not be confirmed", "octo-claw", "before retrying", "request failed"} {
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

	// The mutation must not follow redirects, including same-origin ones,
	// and must not retry.
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(fmt.Sprintf("redirect %d", code), func(t *testing.T) {
			const marker = "synthetic-untrusted-secret"
			var requests, destination int
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests++
				if request.URL.Path == "/redirect-destination" {
					destination++
					_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"user","active":true,"tags":{}}`))
					return
				}
				writer.Header().Set("Location", "/redirect-destination")
				http.Error(writer, marker, code)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw"})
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
			message := err.Error() + stdout.String() + stderr.String()
			if strings.Contains(message, marker) || strings.Contains(message, "/redirect-destination") {
				t.Error("redirect diagnostic disclosed untrusted content or the destination")
			}
			if !strings.Contains(message, fmt.Sprintf("%d", code)) {
				t.Errorf("redirect status %d not preserved: %v", code, err)
			}
		})
	}

	// A role mismatch response carrying untrusted content must be rejected
	// without echoing the returned role value.
	t.Run("role mismatch with untrusted content", func(t *testing.T) {
		const marker = "synthetic-untrusted-role"
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"` + marker + `","active":true,"tags":{}}`))
		}))
		defer server.Close()

		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw", "--role", "admin"})
		err := command.Execute()
		if err == nil {
			t.Fatal("Execute() error = nil, want the unconfirmed role rejected")
		}
		message := err.Error() + stdout.String() + stderr.String()
		if strings.Contains(message, marker) {
			t.Error("diagnostic disclosed the untrusted returned role value")
		}
		if !strings.Contains(message, "admin") {
			t.Errorf("diagnostic omitted the safe requested role: %v", err)
		}
		if !strings.Contains(message, "octo-claw") {
			t.Errorf("role-mismatch diagnostic omitted the subject-specific recovery guidance: %v", err)
		}
	})

	// Omitted optional request fields stay omitted; an explicitly supplied
	// false active state is transmitted as an explicit false.
	t.Run("request field omission semantics", func(t *testing.T) {
		var bodies []string
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			body, _ := io.ReadAll(request.Body)
			bodies = append(bodies, string(body))
			// Echo the requested values back — the verified contract reads
			// the updated record — defaulting omitted fields.
			var requested struct {
				Role   *string `json:"role"`
				Active *bool   `json:"active"`
			}
			_ = json.Unmarshal(body, &requested)
			response := `{"user_id":"user-id","role":"user","active":true,"tags":{}}`
			if requested.Role != nil || requested.Active != nil {
				role, active := "user", "true"
				if requested.Role != nil {
					role = *requested.Role
				}
				if requested.Active != nil && !*requested.Active {
					active = "false"
				}
				response = fmt.Sprintf(`{"user_id":"user-id","role":%q,"active":%s,"tags":{}}`, role, active)
			}
			_, _ = writer.Write([]byte(response))
		}))
		defer server.Close()

		run := func(args ...string) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "management-token", "users", "provision", "--subject", "octo-claw", "--name", "Octo Claw"}, args...))
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() with %v: %v", args, err)
			}
		}
		run()
		run("--active=false")
		run("--role", "admin")
		if len(bodies) != 3 {
			t.Fatalf("captured %d request bodies", len(bodies))
		}
		if strings.Contains(bodies[0], "role") || strings.Contains(bodies[0], "active") {
			t.Errorf("omitted fields were transmitted: %s", bodies[0])
		}
		if !strings.Contains(bodies[1], `"active":false`) {
			t.Errorf("explicit false not transmitted: %s", bodies[1])
		}
		if !strings.Contains(bodies[2], `"role":"admin"`) {
			t.Errorf("explicit role not transmitted: %s", bodies[2])
		}
	})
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

// TestUsersListPaginationContract verifies the pagination contract against
// the pinned partner-user API chain (GET /api/v1/users, HandleUsers,
// handleCollection, store.ListPartnerUsers). Every verified PriceTag
// revision rejects non-positive limits and negative offsets, and enforces a
// revision-specific maximum page size, rejecting oversized limits with
// HTTP 400 and the storage message: 100 on the published single-server
// revision (Ladas/pricetag-metering ce9c6c51, storage partner_users.go),
// 500 on the source build (redhat-et e4ba826d) and the main line. The
// administrator table route clamps to 200 instead, but it is a separate
// super-admin route the CLI never touches. The CLI therefore validates
// only what every revision agrees on and forwards any positive limit
// verbatim, letting the service enforce its own bound.
func TestUsersListPaginationContract(t *testing.T) {
	const page = `{"users":[{"user_id":"user-id","active":true,"tags":{"email":"user@example.com"}}],"next_page":null}`
	// The fixture models the verified partner API: queryInt supplies the
	// documented fallback for an omitted parameter (50 for limit, 0 for
	// offset), and the storage contract rejects non-positive limits,
	// negative offsets, and limits above the revision maximum with 400.
	newService := func(maximum int) (*httptest.Server, *string) {
		queryInt := func(raw string, fallback int) (int, error) {
			if raw == "" {
				return fallback, nil
			}
			return strconv.Atoi(raw)
		}
		forwardedLimit := new(string)
		return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			*forwardedLimit = request.URL.Query().Get("limit")
			limit, err := queryInt(*forwardedLimit, 50)
			if err != nil {
				http.Error(writer, "limit must be an integer", http.StatusBadRequest)
				return
			}
			offset, err := queryInt(request.URL.Query().Get("offset"), 0)
			if err != nil {
				http.Error(writer, "offset must be an integer", http.StatusBadRequest)
				return
			}
			if limit < 1 || offset < 0 {
				http.Error(writer, "limit must be 1 and offset non-negative", http.StatusBadRequest)
				return
			}
			if limit > maximum {
				http.Error(writer, fmt.Sprintf("limit must be 1-%d and offset non-negative", maximum), http.StatusBadRequest)
				return
			}
			_, _ = writer.Write([]byte(page))
		})), forwardedLimit
	}
	run := func(server *httptest.Server, arguments ...string) error {
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs(append([]string{"--server", server.URL, "--token", "user-token", "users", "list"}, arguments...))
		return command.Execute()
	}

	// The source build and the main line accept pages up to 500, so a
	// limit above the previous CLI cap of 200 is forwarded verbatim and
	// succeeds against a compatible service.
	sourceBuild, forwardedLimit := newService(500)
	defer sourceBuild.Close()
	if err := run(sourceBuild, "--limit", "201"); err != nil {
		t.Fatalf("limit 201 rejected by a compatible service: %v", err)
	}
	if *forwardedLimit != "201" {
		t.Errorf("forwarded limit = %q, want 201 verbatim", *forwardedLimit)
	}

	// The published single-server revision caps pages at 100 and rejects
	// an oversized limit with HTTP 400; the CLI surfaces the backend error.
	published, _ := newService(100)
	defer published.Close()
	if err := run(published, "--limit", "101"); err == nil || !strings.Contains(err.Error(), "400") ||
		!strings.Contains(err.Error(), "limit must be 1-100") {
		t.Errorf("published-line oversized limit not surfaced: %v", err)
	}

	// The source build and the main line cap pages at 500.
	if err := run(sourceBuild, "--limit", "501"); err == nil || !strings.Contains(err.Error(), "400") ||
		!strings.Contains(err.Error(), "limit must be 1-500") {
		t.Errorf("source-build oversized limit not surfaced: %v", err)
	}

	// Invalid local pagination values are rejected before any request.
	*forwardedLimit = ""
	for _, arguments := range [][]string{{"--limit", "0"}, {"--limit", "-1"}, {"--offset", "-1"}} {
		if err := run(sourceBuild, arguments...); err == nil || !strings.Contains(err.Error(), arguments[0]) {
			t.Errorf("%s not rejected locally: %v", strings.Join(arguments, " "), err)
		}
	}
	if *forwardedLimit != "" {
		t.Fatal("invalid pagination input reached the service")
	}
}

// TestUsersMutationsRejectSameOriginRedirects verifies that partner-user
// mutating requests never follow redirects, including same-origin ones: a
// followed redirect could silently mutate another resource while the CLI
// reports success. The redirect destination must receive zero requests.
func TestUsersMutationsRejectSameOriginRedirects(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		arguments  []string
		method     string
		path       string
	}{
		{"create 307", http.StatusTemporaryRedirect, []string{"users", "create", "--email", "user@example.com"}, http.MethodPost, "/api/v1/users"},
		{"create 308", http.StatusPermanentRedirect, []string{"users", "create", "--email", "user@example.com"}, http.MethodPost, "/api/v1/users"},
		{"deactivate 307", http.StatusTemporaryRedirect, []string{"users", "deactivate", "user-id"}, http.MethodDelete, "/api/v1/users/user-id"},
		{"deactivate 308", http.StatusPermanentRedirect, []string{"users", "deactivate", "user-id"}, http.MethodDelete, "/api/v1/users/user-id"},
		{"reactivate 307", http.StatusTemporaryRedirect, []string{"users", "reactivate", "user-id"}, http.MethodPost, "/api/v1/users/user-id/reactivate"},
		{"reactivate 308", http.StatusPermanentRedirect, []string{"users", "reactivate", "user-id"}, http.MethodPost, "/api/v1/users/user-id/reactivate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirected := 0
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case tc.path:
					if request.Method != tc.method {
						t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
					}
					http.Redirect(writer, request, "/redirected-destination", tc.statusCode)
				case "/redirected-destination":
					redirected++
					_, _ = writer.Write([]byte(`{"user_id":"redirected-user","active":true,"tags":{}}`))
				default:
					t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
				}
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "user-token"}, tc.arguments...))
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want the mutation to reject the redirect")
			}
			if !strings.Contains(err.Error(), strconv.Itoa(tc.statusCode)) {
				t.Errorf("Execute() error = %v, want redirect status %d surfaced", err, tc.statusCode)
			}
			if redirected != 0 {
				t.Fatalf("redirect destination received %d request(s)", redirected)
			}
		})
	}
}

// TestUsersDeactivatePartialFailureSurfacesState verifies that the backend's
// partial-deactivation failures — the user is deactivated but key
// revocation or its completion remains pending — surface their status and
// pending-state diagnostics verbatim. The fixture deliberately echoes the
// bearer credential back in the error body, so the test also proves the
// transport's redaction replaces it with [redacted] before the diagnostic
// reaches the operator.
func TestUsersDeactivatePartialFailureSurfacesState(t *testing.T) {
	const marker = "synthetic-user-management-credential"
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"maas revocation pending", http.StatusBadGateway, "user deactivated; MaaS key revocation is pending"},
		{"completion pending", http.StatusInternalServerError, "user deactivated; key revocation completion is pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				// A misbehaving server echoes the caller's bearer credential
				// back in the error body.
				http.Error(writer, tc.body+" echoed "+request.Header.Get("Authorization"), tc.status)
			}))
			defer server.Close()

			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs([]string{"--server", server.URL, "--token", marker, "users", "deactivate", "user-id"})
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want the partial-failure diagnostic")
			}
			if !strings.Contains(err.Error(), strconv.Itoa(tc.status)) || !strings.Contains(err.Error(), tc.body) {
				t.Errorf("Execute() error = %v, want status %d and the pending-state diagnostic", err, tc.status)
			}
			if !strings.Contains(err.Error(), "[redacted]") {
				t.Errorf("Execute() error = %v, want the echoed credential replaced with [redacted]", err)
			}
			if strings.Contains(err.Error(), marker) || strings.Contains(stderr.String(), marker) || strings.Contains(stdout.String(), marker) {
				t.Error("diagnostic disclosed the credential")
			}
		})
	}
}

// TestUsersReactivateRevocationPendingDiagnostic verifies that the backend's
// 409 revocation-pending rejection — the precondition for reactivation is a
// fully completed deactivation — surfaces its diagnostic verbatim.
func TestUsersReactivateRevocationPendingDiagnostic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "user key revocation is pending", http.StatusConflict)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "reactivate", "user-id"})
	err := command.Execute()
	if err == nil {
		t.Fatal("Execute() error = nil, want the revocation-pending diagnostic")
	}
	if !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), "user key revocation is pending") {
		t.Errorf("Execute() error = %v, want status 409 and the pending-revocation diagnostic", err)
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

func TestUsersBulkCreateCommandWithPrivateCA(t *testing.T) {
	authority := newTestCertificateAuthority(t, "Test Root CA")
	var users, keys atomic.Int32
	var mu sync.Mutex
	var email string
	server := startTLSServer(t, authority.issueLoopback(t), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.TLS == nil {
			t.Error("partner request did not use TLS")
		}
		if r.Method != http.MethodPost {
			t.Error("expected POST")
		}
		if r.URL.Path == "/api/v1/users" {
			var body struct {
				UserID string         `json:"user_id"`
				Tags   map[string]any `json:"tags"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || uuid.Validate(body.UserID) != nil {
				t.Error("expected generated UUID")
			}
			email, _ = body.Tags["email"].(string)
			users.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"user_id": body.UserID, "active": true})
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/v1/users/") || !strings.HasSuffix(r.URL.Path, "/keys") {
			t.Error("unexpected key route")
		}
		var body struct {
			Name string `json:"name"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid key request")
		}
		keys.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "key-id", "key": "sk-oai-secret", "name": body.Name, "username": email, "status": "active"})
	}))
	caFile := authority.writePEM(t, "ca.pem")
	for _, invalid := range []bool{false, true} {
		users.Store(0)
		keys.Store(0)
		file := caFile
		if invalid {
			file = filepath.Join(t.TempDir(), "missing.pem")
		}
		var stdout, stderr bytes.Buffer
		command := cli.NewRootCommand(&stdout, &stderr)
		command.SetArgs([]string{"--server", server.URL, "--ca-file", file, "users", "bulk-create", "--count", "1", "--create-keys"})
		err := command.Execute()
		if invalid {
			if err == nil || !strings.Contains(err.Error(), "CA certificate file") || users.Load() != 0 || keys.Load() != 0 {
				t.Fatal("invalid CA reached the partner service or lacked diagnostic")
			}
		} else if err != nil || users.Load() != 1 || keys.Load() != 1 {
			t.Fatalf("TLS bulk creation: users=%d keys=%d error=%v", users.Load(), keys.Load(), err)
		}
	}
}

func TestUsersCreateCommandRetainsBearerAuthentication(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/users" {
			t.Errorf("path = %q", request.URL.Path)
		}
		authorization = request.Header.Get("Authorization")
		respondWithCreatedPartner(t, writer, request)
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "create", "--email", "user@example.com"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if authorization != "Bearer user-token" {
		t.Errorf("Authorization = %q, want the partner bearer token", authorization)
	}
}

func TestUsersDeactivateCommandReportsRevokedKeys(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete || request.URL.Path != "/api/v1/users/user-id" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":false,"keys_revoked":3}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "deactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Keys revoked: 3") {
		t.Errorf("output does not report revoked keys:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "user-token", "users", "deactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if value["keys_revoked"] != float64(3) {
		t.Errorf("keys_revoked = %#v, want 3", value["keys_revoked"])
	}
}

func TestUsersDeactivateCommandZeroRevokedKeys(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete || request.URL.Path != "/api/v1/users/user-id" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":false,"keys_revoked":0}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "deactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(stdout.String(), "Keys revoked: 0") {
		t.Errorf("output does not preserve the explicit zero revocation count:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "user-token", "users", "deactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if value["keys_revoked"] != float64(0) {
		t.Errorf("keys_revoked = %#v, want an explicit zero", value["keys_revoked"])
	}
}

func TestUsersReactivateCommandOmitsRevokedKeys(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/users/user-id/reactivate" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":true,"tags":{"email":"user@example.com"}}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", server.URL, "--token", "user-token", "users", "reactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if strings.Contains(stdout.String(), "Keys revoked") {
		t.Errorf("output fabricated a revocation count:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	command = cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--json", "--server", server.URL, "--token", "user-token", "users", "reactivate", "user-id"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	var value map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &value); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, present := value["keys_revoked"]; present {
		t.Errorf("JSON fabricated keys_revoked: %#v", value)
	}
}

func TestUsersListCommandValidatesPagination(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{"users":[],"next_page":null}`))
	}))
	defer server.Close()

	// Local rejection covers exactly what every verified PriceTag revision
	// rejects: non-positive limits and negative offsets. Larger limits are
	// forwarded for the service to enforce its revision-specific maximum;
	// TestUsersListPaginationContract proves they are sent verbatim and
	// that oversized-limit rejections surface.
	for _, args := range [][]string{
		{"--limit", "0"},
		{"--limit", "-1"},
		{"--offset", "-1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			requests = 0
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "user-token", "users", "list"}, args...))
			err := command.Execute()
			if err == nil {
				t.Fatal("Execute() error = nil, want a pagination validation error")
			}
			if !strings.Contains(err.Error(), "limit") && !strings.Contains(err.Error(), "offset") {
				t.Errorf("Execute() error = %v, want a pagination error", err)
			}
			if requests != 0 {
				t.Errorf("invalid pagination initiated %d HTTP request(s)", requests)
			}
		})
	}

	for _, args := range [][]string{
		{"--limit", "1"},
		{"--limit", "200"},
		{"--limit", "201"},
		{"--offset", "0"},
	} {
		t.Run("accept "+strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := cli.NewRootCommand(&stdout, &stderr)
			command.SetArgs(append([]string{"--server", server.URL, "--token", "user-token", "users", "list"}, args...))
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
		})
	}
}

func TestFlagOnlyMutationsRejectUnexpectedArgs(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
		args                     []string
	}{
		{
			name: "keys create", method: http.MethodPost, path: "/v1/api-keys",
			body: `{"id":"fixture-key-id","name":"fixture","key":"synthetic-key"}`,
			args: []string{"keys", "create", "--name", "fixture", "--username", "fixture", "--groups", "fixture"},
		},
		{
			name: "users create", method: http.MethodPost, path: "/api/v1/users",
			args: []string{"users", "create", "--email", "fixture@example.com"},
		},
		{
			name: "users bulk-create", method: http.MethodPost, path: "/api/v1/users",
			args: []string{"users", "bulk-create", "--count", "1"},
		},
		{
			name: "users provision", method: http.MethodPut, path: "/api/v1/management/users",
			body: `{"user_id":"fixture-user-id","role":"user","active":true}`,
			args: []string{"users", "provision", "--subject", "fixture", "--name", "Fixture"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				if request.Method != tc.method || request.URL.Path != tc.path {
					t.Errorf("request = %s %s, want %s %s", request.Method, request.URL.Path, tc.method, tc.path)
				}
				if tc.path == "/api/v1/users" {
					respondWithCreatedPartner(t, writer, request)
					return
				}
				_, _ = io.WriteString(writer, tc.body)
			}))
			defer server.Close()
			run := func(args []string) (string, error) {
				var stdout, stderr bytes.Buffer
				command := cli.NewRootCommand(&stdout, &stderr)
				command.SetArgs(append([]string{"--json", "--server", server.URL, "--token", "fixture-token"}, args...))
				err := command.Execute()
				return stdout.String(), err
			}

			for _, args := range [][]string{
				slices.Concat(tc.args[:2], []string{"unexpected"}, tc.args[2:]),
				slices.Concat(tc.args, []string{"unexpected"}),
			} {
				before := requests.Load()
				output, err := run(args)
				if err == nil || !strings.Contains(err.Error(), "unexpected") {
					t.Errorf("Execute() error = %v, want unexpected positional argument error", err)
				}
				if requests.Load() != before || output != "" {
					t.Error("invalid invocation issued a request or produced success output")
				}
			}

			before := requests.Load()
			output, err := run(tc.args)
			if err != nil || !json.Valid([]byte(output)) || requests.Load() != before+1 {
				t.Fatalf("valid invocation: error = %v, valid JSON = %t, requests = %d", err, json.Valid([]byte(output)), requests.Load()-before)
			}
		})
	}
}

func TestUsersLifecycleRejectsUnconfirmedResponses(t *testing.T) {
	const id = "cab00000-0000-4000-8000-000000000001"
	for _, tc := range []struct {
		verb, name, body string
		status           int
	}{
		{"deactivate", "missing active", "{\"user_id\":\"" + id + "\"}", 200},
		{"deactivate", "active", "{\"user_id\":\"" + id + "\",\"active\":true}", 200},
		{"deactivate", "no content", "", 204},
		{"reactivate", "wrong account", "{\"user_id\":\"other-account\",\"active\":true}", 200},
		{"reactivate", "inactive", "{\"user_id\":\"" + id + "\",\"active\":false}", 200},
	} {
		t.Run(tc.verb+"/"+tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			cmd := cli.NewRootCommand(&stdout, &stderr)
			cmd.SetArgs([]string{"--server", server.URL, "--token", "fixture", "--json", "users", tc.verb, id})
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "may have applied") ||
				strings.Contains(err.Error(), "other-account") || stdout.Len() != 0 || requests.Load() != 1 {
				t.Fatalf("got %d requests, stdout %q, error %v", requests.Load(), stdout.String(), err)
			}
		})
	}
}

func respondWithCreatedPartner(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var body struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || uuid.Validate(body.UserID) != nil {
		t.Error("expected a valid account UUID in the creation request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusCreated)
	_, _ = fmt.Fprintf(w, `{"user_id":%q,"active":true}`, body.UserID)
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
					respondWithCreatedPartner(t, w, r)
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

func TestUsersBulkCreateRejectsMismatchedKeyResponse(t *testing.T) {
	for _, field := range []string{"id", "name", "username", "key"} {
		t.Run(field, func(t *testing.T) {
			var email string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/users" {
					var body struct {
						UserID string         `json:"user_id"`
						Tags   map[string]any `json:"tags"`
					}
					_ = json.NewDecoder(r.Body).Decode(&body)
					email, _ = body.Tags["email"].(string)
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(map[string]any{"user_id": body.UserID, "active": true})
					return
				}
				var body struct {
					Name string `json:"name"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				value := map[string]string{"id": "key-id", "name": body.Name, "username": email, "key": "sk-secret", "status": "active"}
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
			if err == nil || !strings.Contains(err.Error(), "could not be confirmed") {
				t.Fatal("invalid ownership/metadata reported success")
			}
			if stdout.Len() != 0 || strings.Contains(err.Error()+stderr.String(), "sk-secret") {
				t.Error("failure emitted result or secret")
			}
		})
	}
}

// TestUsersBulkCreateRejectsUnconfirmedKeyResponses converts the four
// synthetic review probes into regression coverage: a same-origin redirect
// on the key mutation must not be followed, a failure body carrying
// one-time key material must not reach diagnostics, and accepted-but-
// unconfirmed or revoked key responses must not increment created_keys.
// Confirmed account progress stays accurate in every failure diagnostic.
func TestUsersBulkCreateRejectsUnconfirmedKeyResponses(t *testing.T) {
	const responseMarker = "test-only-new-key-marker"
	for _, tc := range []struct {
		name     string
		status   int
		keyState string
	}{
		{"redirect refused", http.StatusTemporaryRedirect, "active"},
		{"failure response sanitized", http.StatusBadGateway, "active"},
		{"revoked key not counted", http.StatusOK, "revoked"},
		{"noncontract success not counted", http.StatusAccepted, "active"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var followups, keyRequests atomic.Int32
			var email string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/users":
					var body struct {
						ID   string            `json:"user_id"`
						Tags map[string]string `json:"tags"`
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("unexpected account payload")
						return
					}
					email = body.Tags["email"]
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(map[string]any{"user_id": body.ID, "active": true})
					return
				case r.URL.Path == "/alternate":
					followups.Add(1)
				case strings.HasSuffix(r.URL.Path, "/keys"):
					keyRequests.Add(1)
					if tc.status == http.StatusTemporaryRedirect {
						w.Header().Set("Location", "/alternate")
						w.WriteHeader(tc.status)
						return
					}
					if tc.status == http.StatusBadGateway {
						http.Error(w, responseMarker, tc.status)
						return
					}
					var request struct {
						Name string `json:"name"`
					}
					if json.NewDecoder(r.Body).Decode(&request) != nil {
						t.Error("unexpected key payload")
						return
					}
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(map[string]string{"id": "test-id", "key": responseMarker,
						"name": request.Name, "username": email, "status": tc.keyState})
				default:
					t.Error("unexpected path")
					return
				}
			}))
			defer server.Close()

			var out, diagnostic bytes.Buffer
			cmd := cli.NewRootCommand(&out, &diagnostic)
			cmd.SetArgs([]string{"--server", server.URL, "--token", "test-only-partner-bearer", "--json", "users", "bulk-create", "--create-keys"})
			err := cmd.Execute()
			if err == nil {
				t.Fatal("reported confirmed key creation for an unconfirmed response")
			}
			if hits := followups.Load(); hits != 0 {
				t.Errorf("followed a same-origin redirect on the key mutation (%d extra requests)", hits)
			}
			if keyRequests.Load() != 1 {
				t.Errorf("key requests = %d, want exactly one with no retry", keyRequests.Load())
			}
			message := err.Error() + diagnostic.String() + out.String()
			if strings.Contains(message, responseMarker) {
				t.Error("failure diagnostic included synthetic response key marker")
			}
			if !strings.Contains(message, "created_users=1 created_keys=0") {
				t.Errorf("failure diagnostic lost confirmed progress counts: %v", err)
			}
			if out.Len() != 0 {
				t.Errorf("failure produced success output: %q", out.String())
			}
		})
	}
}

// TestUsersBulkCreateGuardsKeyNamesInDiagnostics holds the bulk key
// diagnostics to the credential-safety contract: a generated key name —
// built from --key-name-prefix — that overlaps the effective bearer, the
// configured ENMAAS_TOKEN bearer, or only the quoted rendering of the
// name must be withheld from failure diagnostics, while a safe name is
// preserved as the operator's reconciliation handle. Confirmed counts
// stay accurate in every failure diagnostic.
func TestUsersBulkCreateGuardsKeyNamesInDiagnostics(t *testing.T) {
	const effectiveBearer = "synthetic-active-bearer-fixture"
	const configuredBearer = "synthetic-configured-bearer-fixture"
	const oneTimeKey = "synthetic-new-api-key-fixture"
	for _, tc := range []struct {
		name, prefix, outcome string
	}{
		{"effective bearer name overlap", effectiveBearer, "gateway"},
		{"configured bearer name overlap on name mismatch", configuredBearer, "name"},
		{"quoted name overlap", `synthetic\formatted-bearer-fixture`, "gateway"},
		{"safe name preserved", "ordinary-name", "gateway"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bearer := effectiveBearer
			if tc.name == "quoted name overlap" {
				bearer = `synthetic\\formatted-bearer-fixture`
			}
			t.Setenv("ENMAAS_TOKEN", configuredBearer)
			var mu sync.Mutex
			var accounts, keys int
			emails := map[string]string{}
			requestedNames := []string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+bearer {
					t.Error("unexpected method or authorization")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.URL.Path == "/api/v1/users" {
					var request struct {
						ID   string            `json:"user_id"`
						Tags map[string]string `json:"tags"`
					}
					if json.NewDecoder(r.Body).Decode(&request) != nil || request.ID == "" || request.Tags["email"] == "" {
						t.Error("invalid account request")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					accounts++
					emails[request.ID] = request.Tags["email"]
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(map[string]any{"user_id": request.ID, "active": true})
					return
				}
				id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/users/"), "/keys")
				email, ok := emails[id]
				var request struct {
					Name string `json:"name"`
				}
				if !ok || !strings.HasSuffix(r.URL.Path, "/keys") || json.NewDecoder(r.Body).Decode(&request) != nil {
					t.Error("unexpected key request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				keys++
				name := request.Name
				requestedNames = append(requestedNames, name)
				if keys == 2 {
					switch tc.outcome {
					case "gateway":
						http.Error(w, oneTimeKey, http.StatusBadGateway)
						return
					case "name":
						name = "different-name"
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"id": "key-" + strconv.Itoa(keys), "key": oneTimeKey, "name": name, "username": email, "status": "active"})
			}))
			defer server.Close()
			var stdout, stderr bytes.Buffer
			cmd := cli.NewRootCommand(&stdout, &stderr)
			cmd.SetArgs([]string{"--server", server.URL, "--token", bearer, "--json", "users", "bulk-create", "--count", "3", "--create-keys", "--email-prefix", "Team", "--key-name-prefix", tc.prefix, "--maas-server", server.URL + "/direct"})
			err := cmd.Execute()
			if err == nil {
				t.Fatal("second mint should remain unconfirmed")
			}
			diagnostic := err.Error() + stderr.String() + stdout.String()
			for _, secret := range []string{oneTimeKey, bearer, configuredBearer} {
				if strings.Contains(diagnostic, secret) {
					t.Errorf("diagnostic exposed synthetic credential material %q", secret)
				}
			}
			if !strings.Contains(diagnostic, "created_users=2 created_keys=1") || stdout.Len() != 0 {
				t.Errorf("expected two confirmed accounts, one confirmed key, and no success result: %v", err)
			}
			if tc.name == "safe name preserved" {
				if len(requestedNames) != 2 || !strings.Contains(diagnostic, `"`+requestedNames[1]+`"`) {
					t.Errorf("diagnostic omitted the safe reconciliation key name %v: %v", requestedNames, err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if accounts != 2 || keys != 2 {
				t.Errorf("expected two account and two key requests, got %d and %d", accounts, keys)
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
		respondWithCreatedPartner(t, w, r)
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
