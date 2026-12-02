package httpapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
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
	// MaxResponseBytes bounds the decoded HTTP body when positive.
	MaxResponseBytes int64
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

// Redact replaces occurrences of secret in body with "[redacted]". It keeps
// the CLI's own credentials out of error output when a server echoes
// request material in an error body; status codes and other error detail
// are preserved.
func Redact(body []byte, secret string) []byte {
	if secret == "" {
		return body
	}
	return []byte(strings.ReplaceAll(string(body), secret, "[redacted]"))
}

// RedactCredentials removes the client's configured credentials — the
// bearer token, the session cookie, and the cookie's value — from an error
// body. For a quoted cookie value, the unquoted underlying value is also
// redacted, since a server may echo either form. Status codes and other
// error detail are preserved.
func (client *Client) RedactCredentials(body []byte) []byte {
	client.mu.RLock()
	cookie := client.cookie
	client.mu.RUnlock()
	body = Redact(body, client.token)
	body = Redact(body, cookie)
	if _, value, found := strings.Cut(cookie, "="); found {
		body = Redact(body, value)
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			body = Redact(body, value[1:len(value)-1])
		}
	}
	return body
}

// CredentialsOverlapIdentifier checks whether diagnostic output of an identifier
// would disclose credential material even after trimming and case folding.
func (client *Client) CredentialsOverlapIdentifier(identifier string, configuredBearers ...string) bool {
	identifier = strings.ToLower(strings.TrimSpace(identifier))
	if identifier == "" {
		return false
	}

	client.mu.RLock()
	cookie := client.cookie
	client.mu.RUnlock()
	_, cookieValue, _ := strings.Cut(cookie, "=")
	credentials := append([]string{client.token, cookie, strings.Trim(cookieValue, `"`)}, configuredBearers...)
	for _, credential := range credentials {
		normalized := strings.ToLower(strings.TrimSpace(credential))
		if normalized != "" && (strings.Contains(identifier, normalized) || strings.Contains(normalized, identifier)) {
			return true
		}
	}
	return false
}

var (
	ErrResponseTooLarge = errors.New("response body exceeds the size limit")

	// errCrossOriginRedirect is returned when a redirect would leave the
	// initial request's origin. The untrusted destination URL is
	// deliberately excluded from the message: it is server-controlled and
	// can embed credentials.
	errCrossOriginRedirect = errors.New("refused cross-origin redirect")

	// errTooManyRedirects bounds redirect chains, preserving the limit of
	// Go's default redirect policy that a custom callback replaces.
	errTooManyRedirects = errors.New("stopped after 10 redirects")
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

// transportError wraps a failure from the underlying HTTP client with a
// safe user-facing diagnostic. See the wrapping site in Do for rationale.
type transportError struct {
	cause  error
	method string
	url    *url.URL
}

func (err *transportError) Error() string {
	return fmt.Sprintf("execute request: %s %s: %s", err.method, safeDisplayURL(err.url), transportDetail(err.cause))
}

func (err *transportError) Unwrap() error { return err.cause }

// safeDisplayURL returns a diagnostic representation of a request URL with
// user information, query strings, and fragments removed. The original URL
// is not mutated: the function operates on a copy, so request execution is
// unaffected. Retaining the scheme, host, and path does not constitute a
// universal credential-redaction guarantee; it is the smallest safe
// diagnostic surface.
func safeDisplayURL(value *url.URL) string {
	if value == nil {
		return ""
	}
	sanitized := *value
	sanitized.User = nil
	sanitized.RawQuery = ""
	sanitized.ForceQuery = false
	sanitized.Fragment = ""
	sanitized.RawFragment = ""
	return sanitized.String()
}

// transportDetail classifies an HTTP client failure into a controlled
// diagnostic that does not embed server-controlled redirect destinations,
// header values, certificate names, or raw nested error messages. Timeout,
// cancellation, TLS verification, and connection failures remain
// distinguishable; the complete underlying error stays reachable through
// Unwrap for programmatic checks.
func transportDetail(cause error) string {
	var urlError *url.Error
	if errors.As(cause, &urlError) {
		cause = urlError.Err
	}
	if errors.Is(cause, context.Canceled) {
		return "request canceled"
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		return "request timed out"
	}
	var netError net.Error
	if errors.As(cause, &netError) && netError.Timeout() {
		return "request timed out"
	}
	var verification *tls.CertificateVerificationError
	if errors.As(cause, &verification) {
		return "tls certificate verification failed"
	}
	if errors.Is(cause, syscall.ECONNREFUSED) {
		return "connection refused"
	}
	var opError *net.OpError
	if errors.As(cause, &opError) {
		return "connection failed"
	}
	return "request failed"
}

// sameOrigin reports whether two URLs share an origin: the same scheme,
// hostname, and effective port.
func sameOrigin(first, second *url.URL) bool {
	return first.Scheme == second.Scheme &&
		strings.EqualFold(first.Hostname(), second.Hostname()) &&
		effectivePort(first) == effectivePort(second)
}

// effectivePort returns the port a URL connects to, defaulting by scheme.
func effectivePort(value *url.URL) string {
	if port := value.Port(); port != "" {
		return port
	}
	switch value.Scheme {
	case "https":
		return "443"
	default:
		return "80"
	}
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
	return NewWithCACertPool(server, token, timeout, nil)
}

// LoadCACertPool returns a certificate pool holding the platform's system
// certificate authorities plus the PEM certificate authorities read from
// path. An empty path returns a nil pool and no error so that callers can
// preserve the default transport behaviour. The configured authorities
// supplement system trust; they never replace it. If the system pool cannot
// be loaded, or the file cannot be read or contains no valid certificate, a
// non-nil error is returned and no trust is configured.
func LoadCACertPool(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}
	system, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system certificate pool: %w", err)
	}
	return AppendCACertFile(system, path)
}

// AppendCACertFile reads the PEM file at path and returns base with every
// certificate it contains appended. base is cloned, never mutated, so the
// caller's pool is retained alongside the additional authorities: the
// file's certificates supplement base rather than replacing it. Unrelated
// PEM blocks such as private keys are ignored, matching the standard
// library's bundle handling, but the file must contain at least one valid
// certificate.
func AppendCACertFile(base *x509.CertPool, path string) (*x509.CertPool, error) {
	if base == nil {
		base = x509.NewCertPool()
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("read CA certificate file: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("CA certificate file %s is a directory", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read CA certificate file: %w", err)
	}
	if len(bytes.TrimSpace(content)) == 0 {
		return nil, fmt.Errorf("CA certificate file %s is empty", path)
	}
	pool := base.Clone()
	if !pool.AppendCertsFromPEM(content) {
		return nil, fmt.Errorf("CA certificate file %s contains no valid PEM certificates", path)
	}
	return pool, nil
}

// NewWithCACertPool returns a client whose transport trusts the system
// certificate authorities plus the authorities in pool. A nil pool preserves
// the default transport behaviour exactly. The default transport is cloned
// so proxy handling and connection-management defaults are retained. Each
// client owns its cloned transport and TLS configuration, while pool is
// shared rather than copied: callers load one pool per CLI invocation and
// pass it to every client they construct, and an x509.CertPool is treated
// as read-only once loaded.
func NewWithCACertPool(server, token string, timeout time.Duration, pool *x509.CertPool) *Client {
	client := &Client{
		server: strings.TrimRight(server, "/"),
		token:  token,
		client: &http.Client{Timeout: timeout},
	}
	if pool != nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: pool}
		client.client.Transport = transport
	}
	return client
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

func (client *Client) SetSameOrigin(enabled bool) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.sameOrigin = enabled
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
		if request.MaxResponseBytes > 0 {
			// net/http parses Location before consulting CheckRedirect.
			// Ignore it for bounded, redirect-disabled calls so even a
			// malformed Location leaves the original status available.
			transport := httpClient.Transport
			if transport == nil {
				transport = http.DefaultTransport
			}
			httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp, err := transport.RoundTrip(req)
				if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
					resp.Header.Del("Location")
				}
				return resp, err
			})
		}
	} else {
		// Redirects are followed only within the request's origin, and
		// chains are bounded by Go's standard ten-redirect limit, which a
		// custom callback otherwise replaces. The CLI sends credentials —
		// bearer tokens, session cookies, trusted identity headers, and
		// complete API keys in request bodies — and Go's client forwards
		// headers and 307/308 bodies to redirect targets with at most
		// domain-level checks, which do not account for scheme or port
		// changes and vary across supported Go versions. Cross-origin
		// redirects are refused instead.
		httpClient.CheckRedirect = func(redirect *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errTooManyRedirects
			}
			if len(via) == 0 || sameOrigin(via[0].URL, redirect.URL) {
				return nil
			}
			return errCrossOriginRedirect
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
		// Redirect-policy failures are reported without the redirect
		// destination: the URL is server-controlled and can embed
		// credentials, and Go's url.Error wrapper would otherwise echo it.
		if errors.Is(err, errCrossOriginRedirect) {
			return Response{}, errCrossOriginRedirect
		}
		if errors.Is(err, errTooManyRedirects) {
			return Response{}, errTooManyRedirects
		}
		// All other transport failures are wrapped with a safe diagnostic:
		// Go's error messages for redirect and response-header failures can
		// embed server-controlled values, most notably redirect Location
		// headers. The message is rebuilt from the original client-
		// constructed request URL plus a coarse classification of the
		// cause, and the underlying error remains reachable through Unwrap
		// for programmatic checks.
		return Response{}, &transportError{cause: err, method: request.Method, url: httpRequest.URL}
	}
	defer httpResponse.Body.Close()

	response := Response{StatusCode: httpResponse.StatusCode, Headers: httpResponse.Header}
	if request.MaxResponseBytes > 0 {
		limited := &io.LimitedReader{R: httpResponse.Body, N: request.MaxResponseBytes}
		responseBody, readErr := io.ReadAll(limited)
		if readErr == nil && limited.N == 0 {
			var extra [1]byte
			if _, readErr = io.ReadFull(httpResponse.Body, extra[:]); readErr == nil {
				return response, ErrResponseTooLarge
			}
			if readErr == io.EOF {
				readErr = nil
			}
		}
		if readErr != nil {
			return response, fmt.Errorf("read response: %s", transportDetail(readErr))
		}
		response.Body = responseBody
	} else {
		responseBody, err := io.ReadAll(httpResponse.Body)
		if err != nil {
			return Response{}, fmt.Errorf("read response: %w", err)
		}
		response.Body = responseBody
	}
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
			Body:       client.RedactCredentials(response.Body),
		}
	}
	return response, nil
}
