package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Request struct {
	Method           string
	Path             string
	Body             any
	Form             url.Values
	Headers          map[string]string
	DisableRedirects bool
	SuccessStatuses  []int
}

type Response struct {
	StatusCode int
	Body       []byte
	Headers    http.Header
}

type APIError struct {
	Method     string
	StatusCode int
	Path       string
	Body       []byte
}

func (err APIError) Error() string {
	detail := strings.TrimSpace(string(err.Body))
	if detail == "" {
		detail = http.StatusText(err.StatusCode)
	}
	return fmt.Sprintf("%s %s: %d: %s", err.Method, err.Path, err.StatusCode, detail)
}

type Client struct {
	server     string
	token      string
	client     *http.Client
	mu         sync.RWMutex
	cookie     string
	sameOrigin bool
}

func New(server, token string, timeout time.Duration) *Client {
	return &Client{
		server: strings.TrimRight(server, "/"),
		token:  token,
		client: &http.Client{Timeout: timeout},
	}
}

func (client *Client) ServerOrigin() string {
	parsed, err := url.Parse(client.server)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return client.server
	}
	return parsed.Scheme + "://" + parsed.Host
}

func (client *Client) SetCookie(cookie string) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.cookie = cookie
}

func (client *Client) EnableSameOrigin() {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.sameOrigin = true
}

func (client *Client) Do(ctx context.Context, request Request) (Response, error) {
	if request.Method == "" {
		request.Method = http.MethodGet
	}

	var body io.Reader
	contentType := ""
	if request.Form != nil {
		body = strings.NewReader(request.Form.Encode())
		contentType = "application/x-www-form-urlencoded"
	} else if request.Body != nil {
		encoded, err := json.Marshal(request.Body)
		if err != nil {
			return Response{}, fmt.Errorf("encode request body: %w", err)
		}
		body = bytes.NewReader(encoded)
		contentType = "application/json"
	}

	httpClient := *client.client
	if request.DisableRedirects {
		httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	httpRequest, err := http.NewRequestWithContext(ctx, request.Method, client.server+request.Path, body)
	if err != nil {
		return Response{}, fmt.Errorf("create request: %w", err)
	}
	if contentType != "" {
		httpRequest.Header.Set("Content-Type", contentType)
	}
	httpRequest.Header.Set("Accept", "application/json")
	if client.token != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+client.token)
	}
	client.mu.RLock()
	cookie := client.cookie
	sameOrigin := client.sameOrigin
	client.mu.RUnlock()
	if cookie != "" {
		httpRequest.Header.Set("Cookie", cookie)
	}
	for key, value := range request.Headers {
		httpRequest.Header.Set(key, value)
	}
	if sameOrigin {
		httpRequest.Header.Set("Origin", client.ServerOrigin())
		httpRequest.Header.Set("Sec-Fetch-Site", "same-origin")
	}

	httpResponse, err := httpClient.Do(httpRequest)
	if err != nil {
		return Response{}, fmt.Errorf("execute request: %w", err)
	}
	defer httpResponse.Body.Close()

	responseBody, err := io.ReadAll(httpResponse.Body)
	if err != nil {
		return Response{}, fmt.Errorf("read response: %w", err)
	}
	response := Response{StatusCode: httpResponse.StatusCode, Body: responseBody, Headers: httpResponse.Header}
	success := httpResponse.StatusCode >= 200 && httpResponse.StatusCode < 300
	for _, status := range request.SuccessStatuses {
		if httpResponse.StatusCode == status {
			success = true
			break
		}
	}
	if !success {
		return response, APIError{
			Method:     request.Method,
			StatusCode: httpResponse.StatusCode,
			Path:       request.Path,
			Body:       responseBody,
		}
	}
	return response, nil
}
