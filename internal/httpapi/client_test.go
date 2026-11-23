package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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
