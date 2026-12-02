package httpapi_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

func TestClientSendsJSONAndBearerToken(t *testing.T) {
	var method, path, authorization, contentType string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		authorization = request.Header.Get("Authorization")
		contentType = request.Header.Get("Content-Type")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "secret", 5*time.Second)
	response, err := client.Do(context.Background(), httpapi.Request{
		Method: http.MethodPost,
		Path:   "/v1/example",
		Body:   map[string]string{"name": "test"},
	})
	if err != nil {
		t.Fatalf("Do() error = %v", err)
	}

	if method != http.MethodPost {
		t.Errorf("method = %q, want POST", method)
	}
	if path != "/v1/example" {
		t.Errorf("path = %q, want /v1/example", path)
	}
	if authorization != "Bearer secret" {
		t.Errorf("Authorization = %q, want bearer token", authorization)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
	if string(response.Body) != `{"ok":true}` {
		t.Errorf("Body = %q, want API response", response.Body)
	}
}

func TestClientSendsFormAndCookie(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.URL.Path != "/login" {
			t.Errorf("path = %q, want /login", request.URL.Path)
		}
		if err := request.ParseForm(); err != nil {
			t.Errorf("ParseForm() error = %v", err)
		}
		if requests == 1 && request.Form.Get("api_key") != "secret" {
			t.Errorf("api_key = %q, want secret", request.Form.Get("api_key"))
		}
		if requests == 1 {
			http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "session-value"})
			writer.WriteHeader(http.StatusFound)
			return
		}
		if request.Header.Get("Cookie") != "metering_session=session-value" {
			t.Errorf("Cookie = %q, want session cookie", request.Header.Get("Cookie"))
		}
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "", 5*time.Second)
	response, err := client.Do(context.Background(), httpapi.Request{
		Method:           http.MethodPost,
		Path:             "/login",
		Form:             url.Values{"api_key": {"secret"}},
		DisableRedirects: true,
		SuccessStatuses:  []int{http.StatusFound},
	})
	if err != nil {
		t.Fatalf("login Do() error = %v", err)
	}
	if response.StatusCode != http.StatusFound {
		t.Fatalf("login status = %d, want 302", response.StatusCode)
	}
	if response.Headers.Get("Set-Cookie") == "" {
		t.Fatal("Set-Cookie header was not captured")
	}
	client.SetCookie("metering_session=session-value")
	if _, err := client.Do(context.Background(), httpapi.Request{Path: "/login"}); err != nil {
		t.Fatalf("authenticated Do() error = %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
}

func TestClientReturnsTypedAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"detail":"not found"}`))
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "secret", 5*time.Second)
	_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/missing"})

	var apiError httpapi.APIError
	if !errors.As(err, &apiError) {
		t.Fatalf("Do() error = %#v, want APIError", err)
	}
	if apiError.StatusCode != http.StatusNotFound {
		t.Errorf("StatusCode = %d, want 404", apiError.StatusCode)
	}
	if apiError.Path != "/missing" {
		t.Errorf("Path = %q, want /missing", apiError.Path)
	}
}

func TestClientHonorsTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		time.Sleep(100 * time.Millisecond)
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "secret", 1*time.Millisecond)
	_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/slow"})
	if err == nil {
		t.Fatal("Do() error = nil, want timeout")
	}
}

func TestAPIErrorRedactsTransportToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "invalid token sk-transport-secret", http.StatusUnauthorized)
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "sk-transport-secret", 5*time.Second)
	_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/v1/example"})
	if err == nil {
		t.Fatal("Do() error = nil, want an API error")
	}
	if strings.Contains(err.Error(), "sk-transport-secret") {
		t.Errorf("Do() error leaked the transport token: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") || !strings.Contains(err.Error(), "401") {
		t.Errorf("Do() error = %v, want the token redacted and the status preserved", err)
	}
}

func TestAPIErrorRedactsSessionCookie(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "session cookie sk-session-secret rejected", http.StatusForbidden)
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "", 5*time.Second)
	client.SetCookie("metering_session=sk-session-secret")
	_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/api/v1/me/usage/summary"})
	if err == nil {
		t.Fatal("Do() error = nil, want an API error")
	}
	if strings.Contains(err.Error(), "sk-session-secret") {
		t.Errorf("Do() error leaked the session cookie value: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") || !strings.Contains(err.Error(), "403") {
		t.Errorf("Do() error = %v, want the cookie redacted and the status preserved", err)
	}
}

func TestTransportErrorsOmitUntrustedRedirectMaterial(t *testing.T) {
	malformedLocation := func(marker string) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			// A control character in the header value makes Go's transport
			// fail while reading the response headers, embedding the raw
			// server-provided Location in the returned error.
			writer.Header().Set("Location", "http://127.0.0.1:1/\x01?leaked="+marker)
			writer.WriteHeader(http.StatusFound)
		}
	}

	t.Run("malformed redirect destination", func(t *testing.T) {
		server := httptest.NewServer(malformedLocation("sk-location-secret"))
		defer server.Close()
		client := httpapi.New(server.URL, "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/health"})
		if err == nil {
			t.Fatal("Do() error = nil, want a transport failure")
		}
		if strings.Contains(err.Error(), "sk-location-secret") {
			t.Errorf("Do() error leaked the redirect destination: %v", err)
		}
		if !strings.Contains(err.Error(), "/health") {
			t.Errorf("Do() error = %v, want the original request URL for diagnosis", err)
		}
	})

	t.Run("malformed destination with redirects disabled", func(t *testing.T) {
		server := httptest.NewServer(malformedLocation("sk-location-secret"))
		defer server.Close()
		client := httpapi.New(server.URL, "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{
			Method: http.MethodPost, Path: "/login", DisableRedirects: true,
		})
		if err == nil {
			t.Fatal("Do() error = nil, want a transport failure")
		}
		if strings.Contains(err.Error(), "sk-location-secret") {
			t.Errorf("Do() error leaked the redirect destination: %v", err)
		}
	})

	t.Run("valid Location header containing an invalid URL", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			// A syntactically valid header value whose URL fails to parse:
			// Go reports the raw Location in its error before the redirect
			// policy runs.
			writer.Header().Set("Location", "http://[::1/?leaked=sk-parse-secret")
			writer.WriteHeader(http.StatusFound)
		}))
		defer server.Close()
		client := httpapi.New(server.URL, "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/health"})
		if err == nil {
			t.Fatal("Do() error = nil, want a transport failure")
		}
		if strings.Contains(err.Error(), "sk-parse-secret") {
			t.Errorf("Do() error leaked the redirect destination: %v", err)
		}
		if strings.Contains(err.Error(), "[::1") {
			t.Errorf("Do() error leaked the raw Location value: %v", err)
		}
	})

	t.Run("failure after an accepted same-origin redirect", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/first" {
				http.Redirect(writer, request, "/second", http.StatusFound)
				return
			}
			writer.Header().Set("Location", "/target\x01?leaked=sk-second-secret")
			writer.WriteHeader(http.StatusFound)
		}))
		defer server.Close()
		client := httpapi.New(server.URL, "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/first"})
		if err == nil {
			t.Fatal("Do() error = nil, want a transport failure")
		}
		if strings.Contains(err.Error(), "sk-second-secret") {
			t.Errorf("Do() error leaked server material from after the redirect: %v", err)
		}
		if strings.Contains(err.Error(), "/second") {
			t.Errorf("Do() error disclosed the redirect target path: %v", err)
		}
		if !strings.Contains(err.Error(), "/first") {
			t.Errorf("Do() error = %v, want the original request URL for diagnosis", err)
		}
	})
}

func TestTransportErrorClassifications(t *testing.T) {
	t.Run("timeout remains distinguishable", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			time.Sleep(300 * time.Millisecond)
			_, _ = writer.Write([]byte(`{}`))
		}))
		defer server.Close()
		client := httpapi.New(server.URL, "", 50*time.Millisecond)
		_, err := client.Do(context.Background(), httpapi.Request{Path: "/health"})
		if err == nil {
			t.Fatal("Do() error = nil, want a timeout failure")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("errors.Is(err, context.DeadlineExceeded) = false for %v", err)
		}
		if !strings.Contains(err.Error(), "timed out") {
			t.Errorf("Do() error = %v, want a timeout diagnostic", err)
		}
	})

	t.Run("cancellation remains distinguishable", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{}`))
		}))
		defer server.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		client := httpapi.New(server.URL, "", 5*time.Second)
		_, err := client.Do(ctx, httpapi.Request{Path: "/health"})
		if err == nil {
			t.Fatal("Do() error = nil, want a cancellation failure")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("errors.Is(err, context.Canceled) = false for %v", err)
		}
		if !strings.Contains(err.Error(), "canceled") {
			t.Errorf("Do() error = %v, want a cancellation diagnostic", err)
		}
	})

	t.Run("tls verification remains distinguishable", func(t *testing.T) {
		authority := newTestCertificateAuthority(t, "Test Root CA")
		server := startTLSServer(t, authority.issueWrongHostnameLoopback(t), http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{}`))
		}))
		pool, err := httpapi.LoadCACertPool(authority.writePEM(t, "ca.pem"))
		if err != nil {
			t.Fatalf("LoadCACertPool() error = %v", err)
		}
		client := httpapi.NewWithCACertPool(server.URL, "", 5*time.Second, pool)
		_, doErr := client.Do(context.Background(), httpapi.Request{Path: "/health"})
		if doErr == nil {
			t.Fatal("Do() error = nil, want a verification failure")
		}
		var verification *tls.CertificateVerificationError
		if !errors.As(doErr, &verification) {
			t.Errorf("errors.As(tls.CertificateVerificationError) = false for %v", doErr)
		}
		if !strings.Contains(doErr.Error(), "tls certificate verification failed") {
			t.Errorf("Do() error = %v, want the controlled TLS verification diagnostic", doErr)
		}
		if strings.Contains(doErr.Error(), "other.example.com") {
			t.Errorf("Do() error disclosed server-provided certificate names: %v", doErr)
		}
	})

	t.Run("connection failures remain distinguishable", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {}))
		url := server.URL
		server.Close()
		client := httpapi.New(url, "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Path: "/health"})
		if err == nil {
			t.Fatal("Do() error = nil, want a connection failure")
		}
		var opError *net.OpError
		if !errors.As(err, &opError) {
			t.Errorf("errors.As(net.OpError) = false for %v", err)
		}
		if !strings.Contains(err.Error(), "connection refused") {
			t.Errorf("Do() error = %v, want the controlled connection diagnostic", err)
		}
		if strings.Contains(err.Error(), "dial tcp") {
			t.Errorf("Do() error exposed the raw nested connection message: %v", err)
		}
	})
}

func TestTransportErrorsOmitOriginalURLMaterial(t *testing.T) {
	t.Run("user information is excluded from the diagnostic", func(t *testing.T) {
		client := httpapi.New("http://alice-marker:secret-pass@127.0.0.1:1", "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/health"})
		if err == nil {
			t.Fatal("Do() error = nil, want a connection failure")
		}
		if strings.Contains(err.Error(), "secret-pass") || strings.Contains(err.Error(), "alice-marker") {
			t.Errorf("Do() error disclosed URL user information: %v", err)
		}
		if !strings.Contains(err.Error(), "http://127.0.0.1:1/health") {
			t.Errorf("Do() error = %v, want scheme, host, and path preserved", err)
		}
	})

	t.Run("query strings are excluded from the diagnostic", func(t *testing.T) {
		client := httpapi.New("http://127.0.0.1:1", "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/health?token=sk-query-secret"})
		if err == nil {
			t.Fatal("Do() error = nil, want a connection failure")
		}
		if strings.Contains(err.Error(), "sk-query-secret") || strings.Contains(err.Error(), "?") {
			t.Errorf("Do() error disclosed the query string: %v", err)
		}
		if !strings.Contains(err.Error(), "/health") {
			t.Errorf("Do() error = %v, want the path preserved", err)
		}
	})

	t.Run("fragments are excluded from the diagnostic", func(t *testing.T) {
		client := httpapi.New("http://127.0.0.1:1", "", 5*time.Second)
		_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/health#section-marker"})
		if err == nil {
			t.Fatal("Do() error = nil, want a connection failure")
		}
		if strings.Contains(err.Error(), "section-marker") || strings.Contains(err.Error(), "#") {
			t.Errorf("Do() error disclosed the fragment: %v", err)
		}
	})

	t.Run("sanitizing the diagnostic does not mutate the executed request", func(t *testing.T) {
		var query string
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			query = request.URL.RawQuery
			_, _ = writer.Write([]byte(`{}`))
		}))
		defer server.Close()
		client := httpapi.New(server.URL, "", 5*time.Second)
		if _, err := client.Do(context.Background(), httpapi.Request{Path: "/echo?alpha=1&beta=2"}); err != nil {
			t.Fatalf("Do() error = %v", err)
		}
		if query != "alpha=1&beta=2" {
			t.Errorf("request query = %q, want the original query transmitted unchanged", query)
		}
	})
}

func TestAPIErrorRedactsQuotedSessionCookieValue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, `denied for metering_session="sk-session-secret" and bare sk-session-secret`, http.StatusForbidden)
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "", 5*time.Second)
	client.SetCookie(`metering_session="sk-session-secret"`)
	_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/api/v1/me/usage/summary"})
	if err == nil {
		t.Fatal("Do() error = nil, want an API error")
	}
	if strings.Contains(err.Error(), "sk-session-secret") {
		t.Errorf("Do() error leaked the quoted session cookie's underlying value: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") || !strings.Contains(err.Error(), "403") {
		t.Errorf("Do() error = %v, want the value redacted and the status preserved", err)
	}
}

func TestClientRefusesCrossOriginRedirects(t *testing.T) {
	for _, tc := range []struct {
		name      string
		crossHost bool
	}{
		{name: "same host different port"},
		{name: "different hostname", crossHost: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests++
				_, _ = writer.Write([]byte(`{}`))
			}))
			defer destination.Close()
			target := destination.URL
			if tc.crossHost {
				target = strings.Replace(target, "127.0.0.1", "localhost", 1)
			}
			source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				http.Redirect(writer, request, target+"/landing", http.StatusFound)
			}))
			defer source.Close()

			client := httpapi.New(source.URL, "sk-partner-bearer", 5*time.Second)
			_, err := client.Do(context.Background(), httpapi.Request{Method: http.MethodGet, Path: "/v1/example"})
			if err == nil {
				t.Fatal("Do() error = nil, want the cross-origin redirect to be refused")
			}
			if !strings.Contains(err.Error(), "cross-origin redirect") {
				t.Errorf("Do() error = %v, want a cross-origin redirect refusal", err)
			}
			if requests != 0 {
				t.Errorf("prohibited redirect destination received %d request(s)", requests)
			}
		})
	}
}

func TestClientFollowsSameOriginRedirects(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/first" {
			http.Redirect(writer, request, "/second", http.StatusFound)
			return
		}
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "sk-partner-bearer", 5*time.Second)
	if _, err := client.Do(context.Background(), httpapi.Request{Path: "/first"}); err != nil {
		t.Fatalf("Do() error = %v", err)
	}
	if requests != 1 {
		t.Errorf("same-origin redirect was not followed; landing requests = %d", requests)
	}
}

func TestClientBoundsRedirectChains(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		http.Redirect(writer, request, "/health?token=sk-loop-secret", http.StatusFound)
	}))
	defer server.Close()

	client := httpapi.New(server.URL, "", 2*time.Second)
	_, err := client.Do(context.Background(), httpapi.Request{Path: "/health"})
	if err == nil {
		t.Fatal("Do() error = nil, want the redirect chain to be bounded")
	}
	if !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Errorf("Do() error = %v, want the standard redirect limit", err)
	}
	if requests != 10 {
		t.Errorf("redirect chain generated %d requests, want the standard limit of 10", requests)
	}
	if strings.Contains(err.Error(), "sk-loop-secret") {
		t.Errorf("Do() error leaked the untrusted redirect URL: %v", err)
	}
}

func TestRedirectPolicyErrorsOmitUntrustedDestinations(t *testing.T) {
	requests := 0
	destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Redirect(writer, request, destination.URL+"/x?token=sk-redirect-secret", http.StatusFound)
	}))
	defer source.Close()

	client := httpapi.New(source.URL, "sk-bearer-secret-value", 5*time.Second)
	_, err := client.Do(context.Background(), httpapi.Request{Path: "/health"})
	if err == nil {
		t.Fatal("Do() error = nil, want the cross-origin redirect to be refused")
	}
	if !strings.Contains(err.Error(), "cross-origin redirect") {
		t.Errorf("Do() error = %v, want a meaningful redirect-policy failure", err)
	}
	if strings.Contains(err.Error(), "sk-redirect-secret") {
		t.Errorf("Do() error leaked the credential embedded in the redirect URL: %v", err)
	}
	if strings.Contains(err.Error(), destination.URL) {
		t.Errorf("Do() error disclosed the untrusted destination URL: %v", err)
	}
	if requests != 0 {
		t.Errorf("prohibited redirect destination received %d request(s)", requests)
	}
}

func TestClientResponseLimitIsRequestScoped(t *testing.T) {
	const payload = "response content"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()
	client := httpapi.New(server.URL, "", 5*time.Second)
	request := httpapi.Request{Method: http.MethodGet, Path: "/test", MaxResponseBytes: 4}
	response, err := client.Do(context.Background(), request)
	if !errors.Is(err, httpapi.ErrResponseTooLarge) || response.StatusCode != http.StatusOK || len(response.Body) != 0 {
		t.Fatal("bounded read did not stop with the known HTTP status and no partial body")
	}

	request.MaxResponseBytes = 0
	response, err = client.Do(context.Background(), request)
	if err != nil || string(response.Body) != payload {
		t.Fatal("response limit affected the subsequent unbounded request")
	}
}
