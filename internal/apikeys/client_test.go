package apikeys_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rcook/enmaas-cli/internal/apikeys"
	"github.com/rcook/enmaas-cli/internal/httpapi"
)

func identity() apikeys.Identity {
	return apikeys.Identity{
		Username: "user@example.com",
		Groups:   []string{"GE", "platform"},
		Tenant:   "models-as-a-service",
	}
}

func TestCreateSendsContractRequest(t *testing.T) {
	var method, path, username, groups, tenant string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		username = request.Header.Get("X-MaaS-Username")
		groups = request.Header.Get("X-MaaS-Group")
		tenant = request.Header.Get("X-MaaS-Tenant")
		_ = json.NewDecoder(request.Body).Decode(&body)
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"key":"sk-oai-test_secret","keyPrefix":"sk-oai-test_","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-21T12:00:00Z","ephemeral":false,"labels":{"team":"enmaas"}}`))
	}))
	defer server.Close()

	client := apikeys.New(httpapi.New(server.URL, "bearer", time.Second), identity())
	response, err := client.Create(context.Background(), apikeys.CreateRequest{
		Name:        "dev",
		Description: "development key",
		ExpiresIn:   "1h",
		Labels:      map[string]string{"team": "enmaas"},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if method != http.MethodPost || path != "/v1/api-keys" {
		t.Errorf("request = %s %s, want POST /v1/api-keys", method, path)
	}
	if username != "user@example.com" {
		t.Errorf("username header = %q", username)
	}
	if groups != `["GE","platform"]` {
		t.Errorf("groups header = %q", groups)
	}
	if tenant != "models-as-a-service" {
		t.Errorf("tenant header = %q", tenant)
	}
	if body["name"] != "dev" || body["description"] != "development key" || body["expiresIn"] != "1h" {
		t.Errorf("request body = %#v", body)
	}
	if response.Key != "sk-oai-test_secret" || response.ID != "key-id" {
		t.Errorf("response = %#v", response)
	}
}

func TestSearchSendsFiltersSortAndPagination(t *testing.T) {
	var body apikeys.SearchRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/api-keys/search" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"key-id","name":"dev","username":"user@example.com","subscription":"","tenant":"models-as-a-service","creationDate":"2026-11-21T12:00:00Z","status":"active","ephemeral":false}],"has_more":false}`))
	}))
	defer server.Close()

	client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
	response, err := client.Search(context.Background(), apikeys.SearchRequest{
		Filters:    &apikeys.SearchFilters{Username: "user@example.com", Status: []string{"active"}},
		Sort:       &apikeys.SortParams{By: "created_at", Order: "desc"},
		Pagination: &apikeys.PaginationParams{Limit: 10, Offset: 2},
	})
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}

	if body.Filters == nil || body.Filters.Username != "user@example.com" || len(body.Filters.Status) != 1 {
		t.Errorf("filters = %#v", body.Filters)
	}
	if body.Pagination.Limit != 10 || body.Pagination.Offset != 2 {
		t.Errorf("pagination = %#v", body.Pagination)
	}
	if len(response.Data) != 1 || response.Data[0].ID != "key-id" {
		t.Errorf("response = %#v", response)
	}
}

func TestConfigReadsExpirationLimits(t *testing.T) {
	var method, path string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		_, _ = writer.Write([]byte(`{"max_expiration_days":30,"ephemeral_max_expiration":"1h0m0s"}`))
	}))
	defer server.Close()

	client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
	config, err := client.Config(context.Background())
	if err != nil {
		t.Fatalf("Config() error = %v", err)
	}
	if method != http.MethodGet || path != "/v1/api-keys/config" {
		t.Errorf("request = %s %s, want GET /v1/api-keys/config", method, path)
	}
	if config.MaxExpirationDays != 30 || config.EphemeralMaxExpiration != "1h0m0s" {
		t.Errorf("config = %#v", config)
	}
}

func TestGetRevokeAndValidateUseCorrectPaths(t *testing.T) {
	tests := []struct {
		name   string
		invoke func(client *apikeys.Client) error
		method string
		path   string
		body   string
	}{
		{
			name: "get",
			invoke: func(client *apikeys.Client) error {
				_, err := client.Get(context.Background(), "key-id")
				return err
			},
			method: http.MethodGet,
			path:   "/v1/api-keys/key-id",
			body:   `{"id":"key-id","status":"active"}`,
		},
		{
			name: "revoke",
			invoke: func(client *apikeys.Client) error {
				_, err := client.Revoke(context.Background(), "key-id")
				return err
			},
			method: http.MethodDelete,
			path:   "/v1/api-keys/key-id",
			body:   `{"id":"key-id","status":"revoked"}`,
		},
		{
			name: "validate",
			invoke: func(client *apikeys.Client) error {
				_, err := client.Validate(context.Background(), "secret")
				return err
			},
			method: http.MethodPost,
			path:   "/internal/v1/api-keys/validate",
			body:   `{"valid":true}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var method, path string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				method = request.Method
				path = request.URL.Path
				_, _ = writer.Write([]byte(test.body))
			}))
			defer server.Close()

			client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
			if err := test.invoke(client); err != nil {
				t.Fatalf("invoke() error = %v", err)
			}
			if method != test.method || path != test.path {
				t.Errorf("request = %s %s, want %s %s", method, path, test.method, test.path)
			}
		})
	}
}

func TestExactKeyRequestsRejectRedirects(t *testing.T) {
	const keyPath = "/v1/api-keys/key-id"
	operations := []struct {
		method string
		run    func(*apikeys.Client, context.Context, string) (apikeys.APIKey, error)
	}{
		{http.MethodGet, (*apikeys.Client).Get},
		{http.MethodDelete, (*apikeys.Client).Revoke},
	}
	for _, operation := range operations {
		for _, status := range []int{
			http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
			http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
		} {
			t.Run(operation.method+"/"+strconv.Itoa(status), func(t *testing.T) {
				var otherRequests atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != keyPath {
						otherRequests.Add(1)
						w.WriteHeader(http.StatusNotFound)
						return
					}
					if r.Method != operation.method {
						t.Errorf("request method = %s, want %s", r.Method, operation.method)
					}
					w.Header().Set("Location", "/unexpected")
					w.WriteHeader(status)
				}))
				defer server.Close()

				client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
				_, err := operation.run(client, context.Background(), "key-id")
				var responseErr httpapi.APIError
				if !errors.As(err, &responseErr) || responseErr.StatusCode != status {
					t.Errorf("request error = %v, want the original HTTP %d", err, status)
				}
				if count := otherRequests.Load(); count != 0 {
					t.Errorf("unexpected requests after redirect: %d", count)
				}
			})
		}
	}
}

func TestValidateRequiresExplicitBoolean(t *testing.T) {
	const key = "synthetic-validation-marker"
	for _, tc := range []struct {
		name, body string
		status     int
		want       *bool
	}{
		{"valid", `{"valid":true,"username":"caller"}`, 200, boolPointer(true)},
		{"invalid", `{"valid":false}`, 200, boolPointer(false)},
		{"missing", `{}`, 200, nil},
		{"null", `{"valid":null}`, 200, nil},
		{"empty", "", 200, nil},
		{"broken", `{"valid":`, 200, nil},
		{"wrong type", `{"valid":"` + key + `"}`, 200, nil},
		{"backend", "rejected " + key, 403, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			result, err := apikeys.New(httpapi.New(server.URL, "", time.Second), identity()).Validate(context.Background(), key)
			if tc.want != nil {
				if err != nil || result.Valid != *tc.want || (*tc.want && result.Username != "caller") {
					t.Fatal("explicit result did not preserve validity and identity")
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), key) {
				t.Fatal("expected a credential-safe error")
			}
			var apiErr httpapi.APIError
			if errors.As(err, &apiErr) != (tc.status != 200) || (tc.status != 200 && apiErr.StatusCode != tc.status) {
				t.Fatal("incorrect backend failure classification")
			}
		})
	}
}

func boolPointer(value bool) *bool { return &value }

func TestExactKeyResponsesRequireConfirmation(t *testing.T) {
	const id = "opaque-Key_1"
	const revoked = "{\"id\":\"" + id + "\",\"status\":\"revoked\"}"
	for _, tc := range []struct {
		name, method, body, wantState string
		status                        int
	}{
		{"get active", http.MethodGet, "{\"id\":\"" + id + "\",\"status\":\"active\"}", "active", 200},
		{"get expired", http.MethodGet, "{\"id\":\"" + id + "\",\"status\":\"expired\"}", "expired", 200},
		{"get revoked", http.MethodGet, revoked, "revoked", 200},
		{"get nonmatching id", http.MethodGet, "{\"id\":\"opaque-key_1\",\"status\":\"revoked\"}", "", 200},
		{"get missing id", http.MethodGet, "{\"status\":\"active\"}", "", 200},
		{"get empty", http.MethodGet, "", "", 200},
		{"get accepted", http.MethodGet, revoked, "", 202},
		{"get no content", http.MethodGet, "", "", 204},
		{"get missing", http.MethodGet, "untrusted-response-marker", "", 404},
		{"revoke confirmed", http.MethodDelete, revoked, "revoked", 200},
		{"revoke nonmatching id", http.MethodDelete, "{\"id\":\"untrusted-response-marker\",\"status\":\"revoked\"}", "", 200},
		{"revoke missing id", http.MethodDelete, "{\"status\":\"revoked\"}", "", 200},
		{"revoke empty", http.MethodDelete, "", "", 200},
		{"revoke malformed", http.MethodDelete, "{\"untrusted-response-marker\":", "", 200},
		{"revoke active", http.MethodDelete, "{\"id\":\"" + id + "\",\"status\":\"active\"}", "", 200},
		{"revoke missing status", http.MethodDelete, "{\"id\":\"" + id + "\"}", "", 200},
		{"revoke accepted", http.MethodDelete, revoked, "", 202},
		{"revoke no content", http.MethodDelete, "", "", 204},
		{"revoke missing", http.MethodDelete, "untrusted-response-marker", "", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != tc.method || r.URL.Path != "/v1/api-keys/"+id {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
			operation := client.Get
			if tc.method == http.MethodDelete {
				operation = client.Revoke
			}
			key, err := operation(context.Background(), id)
			if requests.Load() != 1 {
				t.Errorf("got %d requests, want one", requests.Load())
			}
			if tc.wantState != "" {
				if err != nil || key.ID != id || key.Status != tc.wantState {
					t.Fatalf("got %#v, %v, want matching key with status %q", key, err, tc.wantState)
				}
				return
			}
			if err == nil || key.ID != "" || strings.Contains(err.Error(), "untrusted-response-marker") ||
				!strings.Contains(err.Error(), strconv.Itoa(tc.status)) {
				t.Fatalf("expected a safe HTTP %d diagnostic and no result, got %#v, %v", tc.status, key, err)
			}
			if tc.method == http.MethodDelete {
				for _, want := range []string{"requested API key", "could not be confirmed", "keys get", "same MaaS endpoint", "tenant"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("diagnostic %q missing %q", err, want)
					}
				}
			}
		})
	}
}

func TestExactKeyPreservesStrictIdentityCode(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantCode   bool
	}{
		{"strict identity", `{"exceptionCode":"AUTH_FAILURE","error":"untrusted-marker"}`, 500, true},
		{"free-form text", `{"error":"AUTH_FAILURE untrusted-marker"}`, 500, false},
		{"unexpected status", `{"exceptionCode":"AUTH_FAILURE","error":"untrusted-marker"}`, 404, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
			for _, operation := range []func(context.Context, string) (apikeys.APIKey, error){client.Get, client.Revoke} {
				_, err := operation(context.Background(), "fixture-id")
				if err == nil || strings.Contains(err.Error(), "AUTH_FAILURE") != tc.wantCode ||
					strings.Contains(err.Error(), "untrusted-marker") {
					t.Fatalf("got %v, want safe diagnostic with AUTH_FAILURE=%t", err, tc.wantCode)
				}
			}
		})
	}
}

func TestExactKeyDiagnosticsOmitIdentifier(t *testing.T) {
	const id = "opaque-\u202e-exact-ID"
	for _, tc := range []struct {
		name, body, location, detail string
		status                       int
	}{
		{"not found", id, "", "404", 404},
		{"strict identity", "{\"exceptionCode\":\"AUTH_FAILURE\",\"error\":" + strconv.Quote(id) + "}", "", "AUTH_FAILURE", 500},
		{"unconfirmed", "{}", "", "HTTP 200", 200},
		{"redirect", id, "/unexpected", "307", 307},
		{"malformed redirect", id, "/%" + id, "request failed", 307},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path != "/v1/api-keys/"+id {
					t.Error("exact-key request changed path or followed a redirect")
				}
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
			for _, action := range []func(context.Context, string) (apikeys.APIKey, error){client.Get, client.Revoke} {
				requests.Store(0)
				_, err := action(context.Background(), id)
				if err == nil || !strings.Contains(err.Error(), tc.detail) || requests.Load() != 1 {
					t.Fatalf("expected %q and one request, got %v (%d requests)", tc.detail, err, requests.Load())
				}
				for _, form := range []string{id, strconv.QuoteToASCII(id), url.PathEscape(id)} {
					if strings.Contains(err.Error(), form) {
						t.Error("exact-key diagnostic disclosed raw, quoted or URL-escaped identifier")
					}
				}
			}
		})
	}
}

func TestCreateDiagnosticsGuardCredentialOverlap(t *testing.T) {
	const marker = "synthetic-8f1a-bearer-marker"
	// A credential with two backslashes equals the quoted form of a name or
	// caller with one backslash, so the raw checks alone would miss it.
	const quotedCredential = `synthetic\\marker`
	const quotedIdentifier = `synthetic\marker`
	for _, tc := range []struct {
		name, token, caller, keyName string
		ephemeral                    bool
		wantContains, wantAbsent     []string
	}{
		{
			name: "credential reused as key name", token: marker, caller: "alice", keyName: marker,
			wantContains: []string{"for alice", "exact requested key name"},
			wantAbsent:   []string{marker, strconv.Quote(marker)},
		},
		{
			name: "credential overlaps quoted key name", token: quotedCredential, caller: "alice", keyName: quotedIdentifier,
			wantContains: []string{"for alice", "exact requested key name"},
			wantAbsent:   []string{quotedCredential, strconv.Quote(quotedIdentifier)},
		},
		{
			name: "credential reused as username", token: marker, caller: marker, keyName: "safe-key",
			wantContains: []string{"the caller's keys", `"safe-key"`},
			wantAbsent:   []string{marker, "for " + marker},
		},
		{
			name: "credential overlaps quoted username", token: quotedCredential, caller: quotedIdentifier, keyName: "safe-key",
			wantContains: []string{"the caller's keys", `"safe-key"`},
			wantAbsent:   []string{quotedCredential, "for " + quotedIdentifier},
		},
		{
			name: "ephemeral caller reuse", token: marker, caller: marker, ephemeral: true,
			wantContains: []string{"ephemeral entries", "the caller's recent keys"},
			wantAbsent:   []string{marker, "for " + marker},
		},
		{
			name: "safe identifiers preserved", token: marker, caller: "alice", keyName: "safe-key",
			wantContains: []string{"for alice", `"safe-key"`},
			wantAbsent:   []string{marker},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const upstreamBody = "upstream-secret-body"
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != http.MethodPost || r.URL.Path != "/v1/api-keys" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				http.Error(w, upstreamBody, http.StatusBadGateway)
			}))
			defer server.Close()
			client := apikeys.New(httpapi.New(server.URL, "", time.Second), apikeys.Identity{
				Username: tc.caller,
				Groups:   []string{"GE"},
			})
			_, err := client.Create(context.Background(), apikeys.CreateRequest{Name: tc.keyName, Ephemeral: tc.ephemeral}, tc.token)
			if err == nil {
				t.Fatal("Create() error = nil, want the ambiguous failure")
			}
			if requests != 1 {
				t.Fatalf("requests = %d, want exactly one with no retry", requests)
			}
			message := err.Error()
			for _, want := range tc.wantContains {
				if !strings.Contains(message, want) {
					t.Errorf("diagnostic missing %q: %v", want, err)
				}
			}
			for _, secret := range append(tc.wantAbsent, upstreamBody) {
				if secret != "" && strings.Contains(message, secret) {
					t.Errorf("diagnostic exposed %q: %v", secret, err)
				}
			}
		})
	}
}

func TestCreateDiagnosticsProtectAllConfiguredCredentials(t *testing.T) {
	const effective = "synthetic-effective-token"
	const ambient = "synthetic-ambient-token"
	for _, tc := range []struct {
		name, caller, keyName string
		ephemeral             bool
	}{
		{name: "ambient reused as name", caller: "alice", keyName: ambient},
		{name: "effective reused as name", caller: "alice", keyName: effective},
		{name: "ambient reused as caller", caller: ambient, keyName: "safe-key"},
		{name: "effective reused as caller", caller: effective, keyName: "safe-key"},
		{name: "both reused", caller: ambient, keyName: effective},
		{name: "ephemeral ambient caller", caller: ambient, ephemeral: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "upstream-body", http.StatusBadGateway)
			}))
			defer server.Close()
			client := apikeys.New(httpapi.New(server.URL, "", time.Second), apikeys.Identity{Username: tc.caller, Groups: []string{"GE"}})
			_, err := client.Create(context.Background(), apikeys.CreateRequest{Name: tc.keyName, Ephemeral: tc.ephemeral}, effective, ambient)
			if err == nil {
				t.Fatal("Create() error = nil, want the ambiguous failure")
			}
			for _, secret := range []string{effective, ambient, "upstream-body"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("diagnostic exposed %q: %v", secret, err)
				}
			}
		})
	}
}

func TestCreateDiagnosticEscapesNonPrintableCaller(t *testing.T) {
	const token = "synthetic-effective-token"
	const caller = "alice\x01bob"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream-body", http.StatusBadGateway)
	}))
	defer server.Close()
	client := apikeys.New(httpapi.New(server.URL, "", time.Second), apikeys.Identity{Username: caller, Groups: []string{"GE"}})
	_, err := client.Create(context.Background(), apikeys.CreateRequest{Name: "safe-key"}, token)
	if err == nil {
		t.Fatal("Create() error = nil, want the ambiguous failure")
	}
	message := err.Error()
	if strings.Contains(message, caller) || strings.ContainsRune(message, '\x01') {
		t.Errorf("diagnostic rendered a raw control character: %q", message)
	}
	if !strings.Contains(message, `\x01`) {
		t.Errorf("diagnostic did not escape the control character: %q", message)
	}
	if !strings.Contains(message, `"safe-key"`) || strings.Contains(message, token) {
		t.Errorf("diagnostic lost safe guidance or exposed the token: %q", message)
	}
}

func TestCreateDiagnosticEscapesNonBreakingSpaceCaller(t *testing.T) {
	const token = "synthetic-effective-token"
	const caller = "alice\u00a0bob"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream-body", http.StatusBadGateway)
	}))
	defer server.Close()
	client := apikeys.New(httpapi.New(server.URL, "", time.Second), apikeys.Identity{Username: caller, Groups: []string{"GE"}})
	_, err := client.Create(context.Background(), apikeys.CreateRequest{Name: "safe-key"}, token)
	if err == nil {
		t.Fatal("Create() error = nil, want the ambiguous failure")
	}
	message := err.Error()
	if !utf8.ValidString(message) {
		t.Error("diagnostic is not valid UTF-8")
	}
	if strings.ContainsRune(message, '\u00a0') {
		t.Errorf("diagnostic rendered a literal non-breaking space: %q", message)
	}
	if !strings.Contains(message, `\u00a0`) {
		t.Errorf("diagnostic did not escape the non-breaking space: %q", message)
	}
	if !strings.Contains(message, `"safe-key"`) || strings.Contains(message, token) {
		t.Errorf("diagnostic lost safe guidance or exposed the token: %q", message)
	}
}

func TestCreateDiagnosticEscapesInvalidUTF8Caller(t *testing.T) {
	const token = "synthetic-effective-token"
	const caller = "alice\xffbob"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream-body", http.StatusBadGateway)
	}))
	defer server.Close()
	client := apikeys.New(httpapi.New(server.URL, "", time.Second), apikeys.Identity{Username: caller, Groups: []string{"GE"}})
	_, err := client.Create(context.Background(), apikeys.CreateRequest{Name: "safe-key"}, token)
	if err == nil {
		t.Fatal("Create() error = nil, want the ambiguous failure")
	}
	message := err.Error()
	if !utf8.ValidString(message) {
		t.Error("diagnostic is not valid UTF-8")
	}
	if strings.Contains(message, string([]byte{0xff})) {
		t.Errorf("diagnostic rendered an invalid UTF-8 byte: %q", message)
	}
	if !strings.Contains(message, `\xff`) {
		t.Errorf("diagnostic did not escape the invalid byte: %q", message)
	}
	if !strings.Contains(message, `"safe-key"`) || strings.Contains(message, token) {
		t.Errorf("diagnostic lost safe guidance or exposed the token: %q", message)
	}
}
