package metering_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		_, _ = writer.Write([]byte(`{"user_id":"user-id","active":true,"tags":{"email":"user@example.com"}}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "user-token", time.Second))
	user, err := client.CreatePartnerUser(context.Background(), metering.CreatePartnerUserRequest{
		UserID: "user-id",
		Tags:   map[string]any{"email": "user@example.com"},
	})
	if err != nil {
		t.Fatalf("CreatePartnerUser() error = %v", err)
	}
	if body["user_id"] != "user-id" || body["tags"].(map[string]any)["email"] != "user@example.com" {
		t.Errorf("request = %#v", body)
	}
	if user.UserID != "user-id" || !user.Active {
		t.Errorf("user = %#v", user)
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
		quota.TokenLimit != 1000 || quota.DenialsThisMonth != 1 {
		t.Fatalf("quota = %#v", quota)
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
