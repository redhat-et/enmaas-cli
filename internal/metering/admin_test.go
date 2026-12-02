package metering_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
