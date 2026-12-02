package metering_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/httpapi"
	"github.com/rcook/enmaas-cli/internal/metering"
)

func TestLoginWithAPIKeySelectsSessionCookie(t *testing.T) {
	cases := []struct {
		name         string
		rawCookies   []string
		wantLoginErr bool
		wantCookie   string
	}{
		{
			name:       "session cookie only",
			rawCookies: []string{`metering_session=session-value`},
			wantCookie: "metering_session=session-value",
		},
		{
			name:       "session cookie before routing cookie",
			rawCookies: []string{`metering_session=session-value`, `lb-route=first`},
			wantCookie: "metering_session=session-value",
		},
		{
			name:       "session cookie after routing cookie",
			rawCookies: []string{`lb-route=first`, `metering_session=session-value`},
			wantCookie: "metering_session=session-value",
		},
		{
			name:         "unrelated cookies only",
			rawCookies:   []string{`lb-route=first`},
			wantLoginErr: true,
		},
		{
			name:         "empty session value",
			rawCookies:   []string{`metering_session=`},
			wantLoginErr: true,
		},
		{
			name:         "quoted-empty session value",
			rawCookies:   []string{`metering_session=""`},
			wantLoginErr: true,
		},
		{
			name:       "valid quoted session value",
			rawCookies: []string{`metering_session="quoted-value"`},
			wantCookie: `metering_session="quoted-value"`,
		},
		{
			name:       "quoted session value containing a space",
			rawCookies: []string{`metering_session="value with space"`},
			wantCookie: `metering_session="value with space"`,
		},
		{
			name:       "quoted session value containing commas",
			rawCookies: []string{`metering_session="a,b"`},
			wantCookie: `metering_session="a,b"`,
		},
		{
			name:       "session cookie attributes are not forwarded",
			rawCookies: []string{`metering_session=session-value; Path=/; Max-Age=3600; Expires=Fri, 01 Jan 2100 00:00:00 GMT; HttpOnly; Secure`},
			wantCookie: "metering_session=session-value",
		},
		{
			name:         "malformed session cookie does not fall through",
			rawCookies:   []string{`metering_session=bad"value`, `metering_session=fallback-value`},
			wantLoginErr: true,
		},
		{
			name:         "deletion Max-Age=0",
			rawCookies:   []string{`metering_session=session-value; Max-Age=0`},
			wantLoginErr: true,
		},
		{
			name:         "negative Max-Age",
			rawCookies:   []string{`metering_session=session-value; Max-Age=-1`},
			wantLoginErr: true,
		},
		{
			name:         "expired Expires without Max-Age",
			rawCookies:   []string{`metering_session=session-value; Expires=Thu, 01 Jan 1970 00:00:00 GMT`},
			wantLoginErr: true,
		},
		{
			name:       "positive Max-Age with historical Expires",
			rawCookies: []string{`metering_session=session-value; Max-Age=3600; Expires=Thu, 01 Jan 1970 00:00:00 GMT`},
			wantCookie: "metering_session=session-value",
		},
		{
			name:       "positive Max-Age with future Expires",
			rawCookies: []string{`metering_session=session-value; Max-Age=3600; Expires=Fri, 01 Jan 2100 00:00:00 GMT`},
			wantCookie: "metering_session=session-value",
		},
		{
			name:       "duplicate session cookies use the first",
			rawCookies: []string{`metering_session=first-value`, `metering_session=second-value`},
			wantCookie: "metering_session=first-value",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			summaryRequests := 0
			var summaryCookie string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/login":
					for _, raw := range tc.rawCookies {
						writer.Header().Add("Set-Cookie", raw)
					}
					writer.WriteHeader(http.StatusFound)
				case "/api/v1/me/usage/summary":
					summaryRequests++
					summaryCookie = request.Header.Get("Cookie")
					_, _ = writer.Write([]byte(`{"quota":{"username":"user@example.com","limit_usd":100,"spent_usd":25,"base_usd":100,"enforced":true,"exempt":false,"month":"2026-11","month_ends":"2026-12-01T00:00:00Z","denials_this_month":0}}`))
				default:
					t.Errorf("path = %q", request.URL.Path)
				}
			}))
			defer server.Close()

			client := metering.New(httpapi.New(server.URL, "", 5*time.Second))
			err := client.LoginWithAPIKey(context.Background(), "synthetic-login-key")
			if tc.wantLoginErr {
				if err == nil {
					t.Fatal("LoginWithAPIKey() error = nil, want a login failure")
				}
				if !strings.Contains(err.Error(), "metering_session") {
					t.Errorf("LoginWithAPIKey() error = %v, want the session cookie named", err)
				}
				if strings.Contains(err.Error(), "synthetic-login-key") {
					t.Errorf("LoginWithAPIKey() error leaked the submitted key: %v", err)
				}
				if summaryRequests != 0 {
					t.Errorf("failed login initiated %d quota request(s)", summaryRequests)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoginWithAPIKey() error = %v", err)
			}
			if _, err := client.UserQuota(context.Background()); err != nil {
				t.Fatalf("UserQuota() error = %v", err)
			}
			if summaryCookie != tc.wantCookie {
				t.Errorf("summary Cookie = %q, want only %q", summaryCookie, tc.wantCookie)
			}
		})
	}

	t.Run("login through a 200 response", func(t *testing.T) {
		var summaryCookie string
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			switch request.URL.Path {
			case "/login":
				writer.Header().Add("Set-Cookie", `lb-route=routing`)
				writer.Header().Add("Set-Cookie", `metering_session=session-value`)
				_, _ = writer.Write([]byte(`{}`))
			case "/api/v1/me/usage/summary":
				summaryCookie = request.Header.Get("Cookie")
				_, _ = writer.Write([]byte(`{"quota":{"username":"user@example.com","limit_usd":100,"spent_usd":25,"base_usd":100,"enforced":true,"exempt":false,"month":"2026-11","month_ends":"2026-12-01T00:00:00Z","denials_this_month":0}}`))
			default:
				t.Errorf("path = %q", request.URL.Path)
			}
		}))
		defer server.Close()

		client := metering.New(httpapi.New(server.URL, "", 5*time.Second))
		if err := client.LoginWithAPIKey(context.Background(), "synthetic-login-key"); err != nil {
			t.Fatalf("LoginWithAPIKey() error = %v", err)
		}
		if _, err := client.UserQuota(context.Background()); err != nil {
			t.Fatalf("UserQuota() error = %v", err)
		}
		if summaryCookie != "metering_session=session-value" {
			t.Errorf("summary Cookie = %q", summaryCookie)
		}
	})
}

func TestQuotaErrorsRedactQuotedSessionCookie(t *testing.T) {
	summaryRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			writer.Header().Add("Set-Cookie", `lb-route=routing`)
			writer.Header().Add("Set-Cookie", `metering_session="session value"`)
			writer.WriteHeader(http.StatusFound)
		case "/api/v1/me/usage/summary":
			summaryRequests++
			http.Error(writer, `denied for metering_session="session value" and bare value session value`, http.StatusForbidden)
		default:
			t.Errorf("path = %q", request.URL.Path)
		}
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "", 5*time.Second))
	if err := client.LoginWithAPIKey(context.Background(), "synthetic-login-key"); err != nil {
		t.Fatalf("LoginWithAPIKey() error = %v", err)
	}
	_, err := client.UserQuota(context.Background())
	if err == nil {
		t.Fatal("UserQuota() error = nil, want an authorization failure")
	}
	if strings.Contains(err.Error(), "session value") {
		t.Errorf("UserQuota() error leaked the quoted session cookie value: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Errorf("UserQuota() error = %v, want the session value redacted", err)
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("UserQuota() error = %v, want the status preserved", err)
	}
	if summaryRequests != 1 {
		t.Errorf("summary requests = %d, want 1", summaryRequests)
	}
}

func TestLoginWithAPIKeyErrorOmitsUntrustedMaterial(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Location", "http://127.0.0.1:1/\x01?leaked=sk-session-marker")
		writer.WriteHeader(http.StatusFound)
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "", 5*time.Second))
	err := client.LoginWithAPIKey(context.Background(), "synthetic-login-key")
	if err == nil {
		t.Fatal("LoginWithAPIKey() error = nil, want a transport failure")
	}
	if strings.Contains(err.Error(), "sk-session-marker") {
		t.Errorf("LoginWithAPIKey() error leaked server-provided material: %v", err)
	}
	if strings.Contains(err.Error(), "synthetic-login-key") {
		t.Errorf("LoginWithAPIKey() error leaked the submitted key: %v", err)
	}
}
