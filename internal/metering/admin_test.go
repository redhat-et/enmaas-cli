package metering_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/httpapi"
	"github.com/rcook/enmaas-cli/internal/metering"
)

func TestCreatePartnerUserSendsContract(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/users" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"user_id":"abcdefab-cdef-4abc-8def-abcdefabcdef","active":true,"tags":{"email":"user@example.com"}}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "user-token", time.Second))
	user, err := client.CreatePartnerUser(context.Background(), metering.CreatePartnerUserRequest{
		UserID: "abcdefab-cdef-4abc-8def-abcdefabcdef",
		Tags:   map[string]any{"email": "user@example.com"},
	})
	if err != nil {
		t.Fatalf("CreatePartnerUser() error = %v", err)
	}
	if body["user_id"] != "abcdefab-cdef-4abc-8def-abcdefabcdef" || body["tags"].(map[string]any)["email"] != "user@example.com" {
		t.Errorf("request = %#v", body)
	}
	if user.UserID != "abcdefab-cdef-4abc-8def-abcdefabcdef" || !user.Active {
		t.Errorf("user = %#v", user)
	}
}

func TestCreatePartnerUserConfirmsResponse(t *testing.T) {
	const id = "abcdefab-cdef-4abc-8def-abcdefabcdef"
	const bearer = "synthetic-partner-token"
	const valid = `{"user_id":"` + id + `","active":true,"tags":{"email":"user@example.com"}}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"confirmed", http.StatusCreated, valid},
		{"wrong success status", http.StatusOK, valid},
		{"no content", http.StatusNoContent, ""},
		{"empty", http.StatusCreated, ""},
		{"malformed", http.StatusCreated, `{"error":"` + bearer},
		{"null", http.StatusCreated, "null"},
		{"missing ID", http.StatusCreated, `{"active":true}`},
		{"wrong ID", http.StatusCreated, `{"user_id":"` + bearer + `","active":true}`},
		{"missing active", http.StatusCreated, `{"user_id":"` + id + `"}`},
		{"null active", http.StatusCreated, `{"user_id":"` + id + `","active":null}`},
		{"invalid active", http.StatusCreated, `{"user_id":"` + id + `","active":"true"}`},
		{"inactive", http.StatusCreated, `{"user_id":"` + id + `","active":false}`},
		{"denied", http.StatusForbidden, "denied " + bearer},
		{"server error after possible commit", http.StatusInternalServerError, "readback failed " + bearer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var req metering.CreatePartnerUserRequest
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/users" ||
					r.Header.Get("Authorization") != "Bearer "+bearer ||
					json.NewDecoder(r.Body).Decode(&req) != nil || req.UserID != " "+strings.ToUpper(id)+" " {
					t.Error("unexpected account creation request")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			client := metering.New(httpapi.New(server.URL, bearer, time.Second))
			got, err := client.CreatePartnerUser(context.Background(), metering.CreatePartnerUserRequest{
				UserID: " " + strings.ToUpper(id) + " ", Tags: map[string]any{"email": "user@example.com"},
			})
			if requests.Load() != 1 {
				t.Fatalf("requests = %d, want exactly one", requests.Load())
			}
			if tc.name == "confirmed" {
				if err != nil || got.UserID != id || !got.Active || got.Tags["email"] != "user@example.com" {
					t.Fatalf("unexpected confirmed result: %#v, %v", got, err)
				}
				return
			}
			if err == nil || got.UserID != "" || strings.Contains(err.Error(), bearer) {
				t.Fatal("creation returned an unconfirmed account or an unsafe diagnostic")
			}
			if tc.name == "denied" {
				if !strings.Contains(err.Error(), "403: denied [redacted]") {
					t.Fatal("the existing HTTP denial diagnostic was lost")
				}
				return
			}
			if !strings.Contains(err.Error(), "creation could not be confirmed") ||
				!strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "before retrying") {
				t.Fatalf("expected safe account reconciliation guidance, got %v", err)
			}
			if tc.status == http.StatusInternalServerError && !strings.Contains(err.Error(), "500: readback failed [redacted]") {
				t.Fatal("the existing server error diagnostic was lost")
			}
		})
	}
}

func TestCreatePartnerUserReconciliationDoesNotEchoBearer(t *testing.T) {
	const id = "abcdefab-cdef-4abc-8def-abcdefabcdef"
	const mixedID = "abcDEFab-Cdef-4abc-8def-abcdefABCdef"
	for _, tc := range []struct {
		name, requestedID, bearer string
		omitID                    bool
	}{
		{"lowercase match", id, id, true},
		{"uppercase match", strings.ToUpper(id), strings.ToUpper(id), true},
		{"mixed-case credential", id, mixedID, true},
		{"padded mixed-case identifier", " " + mixedID + " ", id, true},
		{"case-folded credential substring", mixedID, "4ABC-8dEF", true},
		{"UUID inside longer credential", id, "synthetic-" + mixedID + "-token", true},
		{"ordinary UUID", strings.ToUpper(id), "synthetic-partner-token", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/users" ||
					r.Header.Get("Authorization") != "Bearer "+tc.bearer {
					t.Error("unexpected authenticated creation request")
				}
				w.WriteHeader(http.StatusCreated)
			}))
			defer server.Close()
			client := metering.New(httpapi.New(server.URL, tc.bearer, time.Second))
			_, err := client.CreatePartnerUser(context.Background(), metering.CreatePartnerUserRequest{UserID: tc.requestedID})
			if err == nil || requests.Load() != 1 || !strings.Contains(err.Error(), "requested account UUID") {
				t.Fatal("expected reconciliation guidance after one creation request")
			}
			diagnostic := strings.ToLower(err.Error())
			if strings.Contains(diagnostic, strings.ToLower(tc.bearer)) {
				t.Error("diagnostic exposed a configured bearer or its normalized form")
			}
			if strings.Contains(diagnostic, id) == tc.omitID {
				t.Error("unexpected account identifier visibility in the diagnostic")
			}
		})
	}
}

func TestQuotaPolicyUsesAPIKeySession(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			if err := request.ParseForm(); err != nil || request.Form.Get("api_key") != "maas-key" {
				t.Errorf("login form = %v", request.Form)
			}
			if request.Header.Get("Origin") != server.URL {
				t.Errorf("login Origin = %q, want %q", request.Header.Get("Origin"), server.URL)
			}
			if request.Header.Get("Sec-Fetch-Site") != "same-origin" {
				t.Errorf("login Sec-Fetch-Site = %q, want same-origin", request.Header.Get("Sec-Fetch-Site"))
			}
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/admin/safety-net":
			if request.Header.Get("Cookie") != "metering_session=session-value" {
				t.Errorf("Cookie = %q", request.Header.Get("Cookie"))
			}
			if request.Header.Get("Origin") != server.URL {
				t.Errorf("safety-net Origin = %q, want %q", request.Header.Get("Origin"), server.URL)
			}
			if request.Header.Get("Sec-Fetch-Site") != "same-origin" {
				t.Errorf("safety-net Sec-Fetch-Site = %q, want same-origin", request.Header.Get("Sec-Fetch-Site"))
			}
			if request.Method == http.MethodPut {
				var body map[string]any
				_ = json.NewDecoder(request.Body).Decode(&body)
				if body["default_monthly_usd"] != float64(100) {
					t.Errorf("request = %#v", body)
				}
			}
			_, _ = writer.Write([]byte(`{"default_monthly_usd":100,"default_monthly_tokens":10000000000,"enforced":true,"allowed_over_limit_models":[]}`))
		default:
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "maas-key", time.Second))
	if err := client.LoginWithAPIKey(context.Background(), "maas-key"); err != nil {
		t.Fatalf("LoginWithAPIKey() error = %v", err)
	}
	policy, err := client.GetQuotaPolicy(context.Background())
	if err != nil {
		t.Fatalf("GetQuotaPolicy() error = %v", err)
	}
	if policy.DefaultMonthlyUSD != 100 {
		t.Fatalf("policy = %#v", policy)
	}
	updated, err := client.SetQuotaPolicy(context.Background(), metering.QuotaPolicyUpdate{DefaultMonthlyUSD: float64Ptr(100)})
	if err != nil {
		t.Fatalf("SetQuotaPolicy() error = %v", err)
	}
	if updated.DefaultMonthlyUSD != 100 || !updated.Enforced {
		t.Fatalf("updated = %#v", updated)
	}
}

func TestSetQuotaPolicyConfirmsRequestedEnforcement(t *testing.T) {
	enforced := false
	for _, tc := range []struct {
		name, body string
		success    bool
	}{
		{"explicit false", `{"default_monthly_usd":100,"enforced":false,"allowed_over_limit_models":[]}`, true},
		{"unchanged enforcement", `{"default_monthly_usd":100,"enforced":true,"allowed_over_limit_models":[]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var update metering.QuotaPolicyUpdate
				if err := json.NewDecoder(r.Body).Decode(&update); err != nil || update.Enforced == nil || *update.Enforced {
					t.Error("expected explicit false enforcement update")
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			client := metering.New(httpapi.New(server.URL, "", time.Second))
			result, err := client.SetQuotaPolicy(context.Background(), metering.QuotaPolicyUpdate{Enforced: &enforced})
			if tc.success {
				if err != nil || result.Enforced {
					t.Fatalf("SetQuotaPolicy() = %#v, %v, want confirmed disabled enforcement", result, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "enmaas quota get") {
				t.Fatalf("SetQuotaPolicy() error = %v, want reconciliation guidance", err)
			}
		})
	}
}

func TestUserQuotaUsesSelfScopedEndpoint(t *testing.T) {
	var quotaPath, sessionCookie string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			if err := request.ParseForm(); err != nil || request.Form.Get("api_key") != "maas-key" {
				t.Errorf("login form = %v", request.Form)
			}
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			quotaPath = request.URL.Path
			sessionCookie = request.Header.Get("Cookie")
			_, _ = writer.Write([]byte(`{
				"overview":{"total_requests":2,"total_tokens":100,"total_cost_usd":1.5},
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

	client := metering.New(httpapi.New(server.URL, "maas-key", time.Second))
	if err := client.LoginWithAPIKey(context.Background(), "maas-key"); err != nil {
		t.Fatalf("LoginWithAPIKey() error = %v", err)
	}
	quota, err := client.UserQuota(context.Background())
	if err != nil {
		t.Fatalf("UserQuota() error = %v", err)
	}
	if quotaPath != "/api/v1/me/usage/summary" || sessionCookie != "metering_session=session-value" {
		t.Fatalf("request path = %q, cookie = %q", quotaPath, sessionCookie)
	}
	if quota.Username != "user@example.com" || quota.LimitUSD != 100 || quota.SpentUSD != 25 ||
		quota.DenialsThisMonth != 1 {
		t.Fatalf("quota = %#v", quota)
	}
	if quota.TokenLimit == nil || *quota.TokenLimit != 1000 {
		t.Fatalf("token limit = %#v, want 1000", quota.TokenLimit)
	}
	if quota.MonthEnds.Format(time.RFC3339) != "2026-12-01T00:00:00Z" {
		t.Fatalf("month ends = %s", quota.MonthEnds)
	}
}

func TestProvisionLoginSendsManagementContract(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPut || request.URL.Path != "/api/v1/management/users" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		_, _ = writer.Write([]byte(`{"user_id":"user-id","role":"super_admin","active":true,"tags":{}}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "management-token", time.Second))
	active := true
	user, err := client.ProvisionLogin(context.Background(), metering.LoginProvision{
		Subject: "octo-claw", Name: "Octo Claw", Role: "super_admin", Active: &active,
	})
	if err != nil {
		t.Fatalf("ProvisionLogin() error = %v", err)
	}
	if body["subject"] != "octo-claw" || body["name"] != "Octo Claw" || body["role"] != "super_admin" || body["active"] != true {
		t.Errorf("request = %#v", body)
	}
	if user.UserID != "user-id" || user.Role != "super_admin" || !user.Active {
		t.Errorf("user = %#v", user)
	}
}

func TestDeactivatePartnerUser(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodDelete || request.URL.Path != "/api/v1/users/user-id" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":false,"tags":{}}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "user-token", time.Second))
	user, err := client.DeactivatePartnerUser(context.Background(), "user-id")
	if err != nil {
		t.Fatalf("DeactivatePartnerUser() error = %v", err)
	}
	if user.UserID != "user-id" || user.Active {
		t.Errorf("user = %#v", user)
	}
}

func TestReactivatePartnerUser(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/users/user-id/reactivate" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":true,"tags":{}}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "user-token", time.Second))
	user, err := client.ReactivatePartnerUser(context.Background(), "user-id")
	if err != nil {
		t.Fatalf("ReactivatePartnerUser() error = %v", err)
	}
	if user.UserID != "user-id" || !user.Active {
		t.Errorf("user = %#v", user)
	}
}

func float64Ptr(value float64) *float64 {
	return &value
}

func TestPartnerLifecycleConfirmsIdentityAndState(t *testing.T) {
	const id = "cab00000-0000-4000-8000-000000000001"
	for _, op := range []struct {
		name, method, suffix string
		active               bool
		invoke               func(*metering.Client, context.Context, string) (metering.PartnerUser, error)
	}{
		{"deactivate", http.MethodDelete, "", false, (*metering.Client).DeactivatePartnerUser},
		{"reactivate", http.MethodPost, "/reactivate", true, (*metering.Client).ReactivatePartnerUser},
	} {
		active := strconv.FormatBool(op.active)
		valid := "{\"user_id\":\"" + id + "\",\"active\":" + active
		for _, tc := range []struct {
			name, body string
			status     int
		}{
			{"confirmation", valid + ",\"tags\":{\"email\":\"fixture@example.test\"},\"keys_revoked\":0}", 200},
			{"missing active", "{\"user_id\":\"" + id + "\"}", 200},
			{"null active", "{\"user_id\":\"" + id + "\",\"active\":null}", 200},
			{"invalid active", "{\"user_id\":\"" + id + "\",\"active\":\"false\"}", 200},
			{"wrong id", "{\"user_id\":\"other-account\",\"active\":" + active + "}", 200},
			{"missing id", "{\"active\":" + active + "}", 200},
			{"wrong state", "{\"user_id\":\"" + id + "\",\"active\":" + strconv.FormatBool(!op.active) + "}", 200},
			{"revocation pending", valid + ",\"key_revocation_pending\":true}", 200},
			{"empty", "", 200},
			{"no content", "", 204},
			{"accepted only", valid + "}", 202},
		} {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				var requests atomic.Int32
				input := strings.ToUpper(id)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.Method != op.method || r.URL.Path != "/api/v1/users/"+input+op.suffix {
						t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer server.Close()

				client := metering.New(httpapi.New(server.URL, "", time.Second))
				user, err := op.invoke(client, context.Background(), input)
				if requests.Load() != 1 {
					t.Errorf("got %d requests, want one", requests.Load())
				}
				if tc.name == "confirmation" {
					if err != nil || user.UserID != id || user.Active != op.active ||
						user.KeysRevoked == nil || *user.KeysRevoked != 0 || user.Tags["email"] != "fixture@example.test" {
						t.Fatalf("valid response did not preserve confirmed fields: %#v, %v", user, err)
					}
					return
				}
				if err == nil || user.UserID != "" || !strings.Contains(err.Error(), "may have applied") ||
					!strings.Contains(err.Error(), "tracked-key state before retrying") || strings.Contains(err.Error(), "other-account") {
					t.Fatalf("expected a safe unconfirmed result, got %#v, %v", user, err)
				}
			})
		}
	}
}

func TestCreatePartnerUserKeySendsContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.EscapedPath() != "/api/v1/users/user%2Fid/keys" {
			t.Errorf("request = %s %s", r.Method, r.URL.EscapedPath())
		}
		if r.Header.Get("Authorization") != "Bearer partner-token" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("missing authentication or content type")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body) != 1 || body["name"] != "bulk-key" {
			t.Errorf("body = %#v", body)
		}
		_, _ = w.Write([]byte(`{"id":"key-id","name":"bulk-key","key":"sk-one-time","username":"user@example.com","subscription":"sub","tenant":"tenant","status":"active","creationDate":"2026-12-02T00:00:00Z","expirationDate":"2026-12-03T00:00:00Z","lastUsedAt":""}`))
	}))
	defer server.Close()
	client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
	key, err := client.CreatePartnerUserKey(context.Background(), "user/id", metering.CreatePartnerUserKeyRequest{Name: "bulk-key"})
	if err != nil {
		t.Fatal(err)
	}
	if key.ID != "key-id" || key.Name != "bulk-key" || key.Username != "user@example.com" || key.Key != "sk-one-time" || key.ExpirationDate != "2026-12-03T00:00:00Z" {
		t.Error("key response contract mismatch")
	}
}

func TestCreatePartnerUserKeyRejectsBackendFailure(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unavailable", code) }))
		client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
		if _, err := client.CreatePartnerUserKey(context.Background(), "user-id", metering.CreatePartnerUserKeyRequest{Name: "key"}); err == nil {
			t.Errorf("accepted status %d", code)
		}
		server.Close()
	}
}

// TestCreatePartnerUserKeyRejectsUnconfirmedResponses holds per-user key
// creation to the verified PriceTag contract: a confirmed mint answers
// HTTP 200 with an active key record carrying a nonblank identifier, the
// one-time key value and the requested name. Redirects are never followed,
// untrusted response bodies never reach diagnostics, and every unconfirmed
// outcome reports reconciliation instead of success.
func TestCreatePartnerUserKeyRejectsUnconfirmedResponses(t *testing.T) {
	const marker = "synthetic-one-time-key-marker"
	keyRecord := func(w http.ResponseWriter, status int, mutate func(map[string]string)) {
		record := map[string]string{"id": "key-id", "key": marker, "name": "bulk-key", "username": "user@example.com", "status": "active"}
		if mutate != nil {
			mutate(record)
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(record)
	}
	for _, tc := range []struct {
		name    string
		respond func(http.ResponseWriter)
	}{
		{"same-origin redirect", func(w http.ResponseWriter) {
			w.Header().Set("Location", "/redirect-target")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}},
		{"gateway failure body", func(w http.ResponseWriter) { http.Error(w, marker, http.StatusBadGateway) }},
		{"accepted without confirmation", func(w http.ResponseWriter) { keyRecord(w, http.StatusAccepted, nil) }},
		{"revoked key", func(w http.ResponseWriter) { keyRecord(w, http.StatusOK, func(r map[string]string) { r["status"] = "revoked" }) }},
		{"missing key identifier", func(w http.ResponseWriter) { keyRecord(w, http.StatusOK, func(r map[string]string) { r["id"] = "" }) }},
		{"missing one-time key value", func(w http.ResponseWriter) { keyRecord(w, http.StatusOK, func(r map[string]string) { r["key"] = "" }) }},
		{"key name mismatch", func(w http.ResponseWriter) { keyRecord(w, http.StatusOK, func(r map[string]string) { r["name"] = "other-name" }) }},
		{"malformed record", func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<not-json>" + marker))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path == "/redirect-target" {
					t.Error("same-origin redirect was followed")
					return
				}
				tc.respond(w)
			}))
			defer server.Close()
			client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
			key, err := client.CreatePartnerUserKey(context.Background(), "user-id", metering.CreatePartnerUserKeyRequest{Name: "bulk-key"})
			if err == nil {
				t.Fatal("unconfirmed key creation reported success")
			}
			if requests.Load() != 1 {
				t.Fatalf("requests = %d, want exactly one with no followed redirect or retry", requests.Load())
			}
			message := err.Error()
			if strings.Contains(message, marker) || strings.Contains(message, "/redirect-target") {
				t.Error("diagnostic disclosed untrusted response content or the redirect destination")
			}
			if !strings.Contains(message, "could not be confirmed") {
				t.Errorf("diagnostic lacked reconciliation framing: %v", err)
			}
			if key != (metering.PartnerUserKey{}) {
				t.Error("unconfirmed response returned a key record")
			}
		})
	}
}

// TestCreatePartnerUserKeyGuardsCredentialOverlappingIdentifier verifies
// that a user identifier overlapping a configured credential is withheld
// from reconciliation guidance and from the classified request path in
// every rendered representation. The identifier's URL-escaped form differs
// from its raw value, so a credential matching only the escaped path form
// is also covered.
func TestCreatePartnerUserKeyGuardsCredentialOverlappingIdentifier(t *testing.T) {
	const userID = "fixture/name" // escaped form "fixture%2Fname" differs from the raw value
	for _, tc := range []struct {
		name, bearer string
	}{
		{"raw overlap", userID},
		{"escaped overlap", url.PathEscape(userID)},
		{"unrelated bearer", "fixture-unrelated-bearer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "fixture one-time value", http.StatusBadGateway)
			}))
			defer server.Close()
			client := metering.New(httpapi.New(server.URL, tc.bearer, time.Second))
			_, err := client.CreatePartnerUserKey(context.Background(), userID, metering.CreatePartnerUserKeyRequest{Name: "bulk-key"})
			if err == nil || !strings.Contains(err.Error(), "502") {
				t.Fatalf("expected a controlled HTTP 502 diagnostic: %v", err)
			}
			if strings.Contains(err.Error(), "fixture one-time value") || strings.Contains(err.Error(), tc.bearer) {
				t.Error("diagnostic exposed synthetic credential material")
			}
		})
	}
}

// TestCreatePartnerUserKeyGuardsCredentialOverlappingKeyName verifies that
// a requested key name overlapping any relevant credential — the transport
// bearer, a configured bearer, or only the quoted rendering of the name —
// is withheld from reconciliation guidance, while a safe name is preserved
// as the operator's reconciliation handle.
func TestCreatePartnerUserKeyGuardsCredentialOverlappingKeyName(t *testing.T) {
	for _, tc := range []struct {
		name, requestName, bearer, configured string
	}{
		{"transport bearer overlap", "synthetic-active-bearer-fixture-key", "synthetic-active-bearer-fixture", ""},
		{"configured bearer overlap", "synthetic-configured-bearer-fixture-key", "synthetic-active-bearer-fixture", "synthetic-configured-bearer-fixture"},
		{"quoted overlap", `synthetic\formatted-key`, `synthetic\\formatted-key`, ""},
		{"safe name preserved", "ordinary-key", "synthetic-active-bearer-fixture", "synthetic-configured-bearer-fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "fixture one-time value", http.StatusBadGateway)
			}))
			defer server.Close()
			client := metering.New(httpapi.New(server.URL, tc.bearer, time.Second))
			_, err := client.CreatePartnerUserKey(context.Background(), "user-id", metering.CreatePartnerUserKeyRequest{Name: tc.requestName}, tc.configured)
			if err == nil || !strings.Contains(err.Error(), "could not be confirmed") {
				t.Fatalf("expected an unconfirmed key creation diagnostic: %v", err)
			}
			for _, secret := range []string{tc.bearer, tc.configured, "fixture one-time value"} {
				if secret != "" && strings.Contains(err.Error(), secret) {
					t.Errorf("diagnostic exposed synthetic credential material %q: %v", secret, err)
				}
			}
			if tc.name == "safe name preserved" && !strings.Contains(err.Error(), `"ordinary-key"`) {
				t.Errorf("diagnostic omitted the safe reconciliation key name: %v", err)
			}
		})
	}
}
