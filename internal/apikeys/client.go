package apikeys

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

// errInvalidKeyID rejects identifiers that are not a single safe path
// segment. Both pinned key services accept opaque identifiers and look them
// up directly, so no stricter format is imposed; separators, whitespace,
// traversal segments, and encoded or control characters are refused before
// any request is constructed. The error never echoes the identifier.
var errInvalidKeyID = errors.New("invalid API key ID: expected a single non-empty identifier without separators, whitespace, or encoded characters")

func validateKeyID(id string) error {
	if id == "" || id != strings.TrimSpace(id) || id == "." || id == ".." {
		return errInvalidKeyID
	}
	for _, character := range id {
		switch {
		case character == '/' || character == '\\' || character == '?' || character == '#' || character == '%':
			return errInvalidKeyID
		case unicode.IsControl(character) || unicode.IsSpace(character):
			return errInvalidKeyID
		}
	}
	return nil
}

type Identity struct {
	Username string
	Groups   []string
	Tenant   string
}

type CreateRequest struct {
	Name         string            `json:"name,omitempty"`
	Description  string            `json:"description,omitempty"`
	Subscription string            `json:"subscription,omitempty"`
	ExpiresIn    any               `json:"expiresIn,omitempty"`
	Ephemeral    bool              `json:"ephemeral,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
}

type CreateResponse struct {
	Key          string            `json:"key"`
	KeyPrefix    string            `json:"keyPrefix"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Subscription string            `json:"subscription"`
	CreatedAt    string            `json:"createdAt"`
	ExpiresAt    string            `json:"expiresAt,omitempty"`
	Ephemeral    bool              `json:"ephemeral"`
	Labels       map[string]string `json:"labels,omitempty"`
}

type APIKey struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description,omitempty"`
	Username       string            `json:"username"`
	Subscription   string            `json:"subscription"`
	Tenant         string            `json:"tenant"`
	Groups         []string          `json:"groups,omitempty"`
	CreationDate   string            `json:"creationDate"`
	ExpirationDate string            `json:"expirationDate,omitempty"`
	Status         string            `json:"status"`
	LastUsedAt     string            `json:"lastUsedAt,omitempty"`
	Ephemeral      bool              `json:"ephemeral"`
	Labels         map[string]string `json:"labels,omitempty"`
}

type SearchFilters struct {
	Username         string            `json:"username,omitempty"`
	Status           []string          `json:"status,omitempty"`
	Subscription     string            `json:"subscription,omitempty"`
	IncludeEphemeral bool              `json:"includeEphemeral,omitempty"`
	LabelsContain    map[string]string `json:"labelsContain,omitempty"`
}

type SortParams struct {
	By    string `json:"by,omitempty"`
	Order string `json:"order,omitempty"`
}

type PaginationParams struct {
	Limit  int `json:"limit,omitempty"`
	Offset int `json:"offset,omitempty"`
}

type SearchRequest struct {
	Filters    *SearchFilters    `json:"filters,omitempty"`
	Sort       *SortParams       `json:"sort,omitempty"`
	Pagination *PaginationParams `json:"pagination,omitempty"`
}

type SearchResponse struct {
	Object  string   `json:"object"`
	Data    []APIKey `json:"data"`
	HasMore bool     `json:"has_more"`
}

type ValidationRequest struct {
	Key string `json:"key"`
}

type ValidationResult struct {
	Valid        bool     `json:"valid"`
	UserID       string   `json:"userId,omitempty"`
	Username     string   `json:"username,omitempty"`
	KeyID        string   `json:"keyId,omitempty"`
	KeyName      string   `json:"keyName,omitempty"`
	Groups       []string `json:"groups,omitempty"`
	Subscription string   `json:"subscription,omitempty"`
	Tenant       string   `json:"tenant,omitempty"`
	Reason       string   `json:"reason,omitempty"`
}

type Config struct {
	MaxExpirationDays      int    `json:"max_expiration_days"`
	EphemeralMaxExpiration string `json:"ephemeral_max_expiration"`
}

type Client struct {
	transport *httpapi.Client
	identity  Identity
}

func New(transport *httpapi.Client, identity Identity) *Client {
	return &Client{transport: transport, identity: identity}
}

func (client *Client) identityHeaders() map[string]string {
	headers := map[string]string{}
	if client.identity.Username != "" {
		headers["X-MaaS-Username"] = client.identity.Username
	}
	if len(client.identity.Groups) > 0 {
		if encoded, err := json.Marshal(client.identity.Groups); err == nil {
			headers["X-MaaS-Group"] = string(encoded)
		}
	}
	if client.identity.Tenant != "" {
		headers["X-MaaS-Tenant"] = client.identity.Tenant
	}
	return headers
}

func decode[T any](response httpapi.Response) (T, error) {
	var value T
	if len(response.Body) == 0 {
		return value, nil
	}
	if err := json.Unmarshal(response.Body, &value); err != nil {
		return value, fmt.Errorf("decode response: %w", err)
	}
	return value, nil
}

// CredentialsOverlapIdentifier reports whether rendering identifier could
// disclose a configured credential. The direct-create transport deliberately
// carries no bearer, so callers pass the effective and ambient configured
// credentials explicitly; this is a diagnostic check only.
func (client *Client) CredentialsOverlapIdentifier(identifier string, configuredBearers ...string) bool {
	return client.transport.CredentialsOverlapIdentifier(identifier, configuredBearers...)
}

func (client *Client) Create(ctx context.Context, request CreateRequest, configuredBearers ...string) (CreateResponse, error) {
	// Recovery guidance renders the caller and the requested key name. A
	// caller may reuse a configured credential as either identifier, so any
	// value whose raw or quoted form overlaps a credential is omitted. The
	// key transport intentionally sends no bearer; configured credentials
	// arrive through configuredBearers so the guard still sees them.
	overlaps := func(value string) bool {
		return client.transport.CredentialsOverlapIdentifier(value, configuredBearers...)
	}
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/v1/api-keys", Body: request, Headers: client.identityHeaders(),
		// Mutating key-service requests never follow redirects, including
		// same-origin ones: a followed redirect could act on another
		// resource while the CLI reports success.
		DisableRedirects: true,
	})
	if err != nil {
		return CreateResponse{}, ambiguousKeyCreation(err, client.identity.Username, request, overlaps)
	}
	created, err := decode[CreateResponse](response)
	if err != nil {
		return CreateResponse{}, fmt.Errorf("key creation outcome could not be confirmed: the response could not be decoded; the mutation may or may not have been applied; %s", keyCreateRecovery(client.identity.Username, request, overlaps))
	}
	// The verified MaaS contract answers creation with the complete key
	// record, including the one-time plaintext exactly once. An empty, null
	// or incomplete 2xx body leaves the mutation unconfirmed — which may
	// or may not have been applied — so it is reported for reconciliation
	// rather than as success. The one-time key value is never echoed.
	if validateKeyID(created.ID) != nil {
		return CreateResponse{}, fmt.Errorf("key creation could not be confirmed: the response did not include a valid key identifier; the mutation may or may not have been applied; %s", keyCreateRecovery(client.identity.Username, request, overlaps))
	}
	if strings.TrimSpace(created.Key) == "" {
		return CreateResponse{}, fmt.Errorf("key creation could not be confirmed: the response did not include the one-time key value; the mutation may or may not have been applied; %s", keyCreateRecovery(client.identity.Username, request, overlaps))
	}
	return created, nil
}

// keyCreateRecovery returns operator reconciliation guidance for an
// uncertain key-creation outcome. A named key is identified by its exact
// requested name when the name is safe to display; a nameless ephemeral key
// was named by the service, so the operator is directed to the caller's
// recent keys, including ephemeral entries. The caller identity and key name
// are omitted when their raw or quoted representation overlaps a configured
// credential, because callers may reuse a credential as either identifier.
// The key names sent to the service are unchanged.
func keyCreateRecovery(caller string, request CreateRequest, overlaps func(string) bool) string {
	callerDisplay, callerSafe := safeIdentifier(caller, overlaps)
	keys := "the caller's keys"
	if callerSafe {
		keys = "the caller's keys for " + callerDisplay
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		recent := "the caller's recent keys"
		if callerSafe {
			recent += " for " + callerDisplay
		}
		return fmt.Sprintf("the service generated the key name: inspect %s, including ephemeral entries, and revoke any unintended key before retrying", recent)
	}
	if !overlaps(name) && !overlaps(strconv.Quote(name)) {
		return fmt.Sprintf("list %s and reconcile the exact requested key name %q before retrying", keys, name)
	}
	return fmt.Sprintf("list %s and reconcile the exact requested key name before retrying", keys)
}

// safeIdentifier renders a caller for recovery guidance. Ordinary printable
// UTF-8 usernames are unchanged; invalid UTF-8 and runes that strconv.IsPrint
// rejects (including non-breaking spaces) are quoted so they cannot alter the
// diagnostic layout or make stderr invalid UTF-8. It reports false when the
// raw, rendered or quoted form overlaps a configured credential, including
// when escaping could create the overlap.
func safeIdentifier(value string, overlaps func(string) bool) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	rendered := value
	if !plainIdentifier(value) {
		rendered = strconv.Quote(value)
	}
	if overlaps(value) || overlaps(rendered) || overlaps(strconv.Quote(value)) {
		return "", false
	}
	return rendered, true
}

func plainIdentifier(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if !strconv.IsPrint(character) {
			return false
		}
	}
	return true
}

// ambiguousKeyCreation reports a failed key-creation request without
// knowing whether the backend applied the mutation. The failure is reduced
// to a controlled classification: the HTTP method, path and status of an
// API error are preserved when available, and transport failures keep their
// safely established categories. The underlying error text is never
// interpolated — a response-body read failure can carry server-controlled
// content — and API error bodies and redirect destinations are omitted
// because they can echo a newly issued credential.
func ambiguousKeyCreation(err error, caller string, request CreateRequest, overlaps func(string) bool) error {
	return fmt.Errorf("key creation outcome could not be confirmed: %s: the mutation may or may not have been applied; %s",
		mutationFailureDetail(err), keyCreateRecovery(caller, request, overlaps))
}

// mutationFailureDetail classifies a failed mutation request into a closed
// set of safe categories. It mirrors the shared transport's classification
// for connection-level failures (reachable through the transport error's
// Unwrap chain) and deliberately does not interpolate arbitrary error text:
// the transport wraps response-body read failures verbatim, and those can
// carry server-controlled content. No status is invented when the transport
// does not provide one.
func mutationFailureDetail(err error) string {
	var apiError httpapi.APIError
	if errors.As(err, &apiError) {
		return fmt.Sprintf("%s %s: %d", apiError.Method, apiError.Path, apiError.StatusCode)
	}
	if errors.Is(err, context.Canceled) {
		return "request canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request timed out"
	}
	var netError net.Error
	if errors.As(err, &netError) && netError.Timeout() {
		return "request timed out"
	}
	var verification *tls.CertificateVerificationError
	if errors.As(err, &verification) {
		return "tls certificate verification failed"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection refused"
	}
	var opError *net.OpError
	if errors.As(err, &opError) {
		return "connection failed"
	}
	return "request failed"
}

func (client *Client) Search(ctx context.Context, request SearchRequest) (SearchResponse, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/v1/api-keys/search", Body: request, Headers: client.identityHeaders(),
	})
	if err != nil {
		return SearchResponse{}, err
	}
	// The pinned MaaS contract always serializes has_more (a plain bool
	// without omitempty), so pagination metadata is a guaranteed field.
	// Decoding it through a presence-aware wire type rejects a missing,
	// null or incorrectly typed value instead of decoding it to a false
	// "complete" listing — an unpaginated consumer must never treat absent
	// metadata as proof of completeness. The public response type and its
	// successful JSON contract are unchanged, and the diagnostic never
	// echoes the response body.
	var wire struct {
		Object  string   `json:"object"`
		Data    []APIKey `json:"data"`
		HasMore *bool    `json:"has_more"`
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil {
		return SearchResponse{}, errors.New("search response pagination metadata is missing or invalid")
	}
	if wire.HasMore == nil {
		return SearchResponse{}, errors.New("search response pagination metadata is missing or invalid")
	}
	return SearchResponse{Object: wire.Object, Data: wire.Data, HasMore: *wire.HasMore}, nil
}

func (client *Client) Config(ctx context.Context) (Config, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet, Path: "/v1/api-keys/config", Headers: client.identityHeaders(),
	})
	if err != nil {
		return Config{}, err
	}
	return decode[Config](response)
}

func (client *Client) Get(ctx context.Context, id string) (APIKey, error) {
	if err := validateKeyID(id); err != nil {
		return APIKey{}, err
	}
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet, Path: "/v1/api-keys/" + id, Headers: client.identityHeaders(),
		DisableRedirects: true,
	})
	if err != nil {
		return APIKey{}, safeExactKeyRequestError(err)
	}
	return decodeExactKey(response, id)
}

func (client *Client) Revoke(ctx context.Context, id string) (APIKey, error) {
	if err := validateKeyID(id); err != nil {
		return APIKey{}, err
	}
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodDelete, Path: "/v1/api-keys/" + id, Headers: client.identityHeaders(),
		DisableRedirects: true,
	})
	unconfirmed := func(cause error) (APIKey, error) {
		return APIKey{}, fmt.Errorf("revocation of the requested API key could not be confirmed: %w. The change may have applied. Use keys get for the same key on the same MaaS endpoint with the same authorized identity and tenant before retrying.", cause)
	}
	if err != nil {
		return unconfirmed(safeExactKeyRequestError(err))
	}
	key, err := decodeExactKey(response, id)
	if err != nil {
		return unconfirmed(err)
	}
	if key.Status != "revoked" {
		return unconfirmed(fmt.Errorf("HTTP %d: revoke response status did not confirm revocation", response.StatusCode))
	}
	return key, nil
}

func decodeExactKey(response httpapi.Response, id string) (APIKey, error) {
	if response.StatusCode != http.StatusOK {
		return APIKey{}, fmt.Errorf("HTTP %d: expected HTTP 200 with key metadata", response.StatusCode)
	}
	var key APIKey
	if err := json.Unmarshal(response.Body, &key); err != nil {
		return APIKey{}, fmt.Errorf("HTTP %d: invalid key metadata response", response.StatusCode)
	}
	if key.ID == "" || key.ID != id {
		return APIKey{}, fmt.Errorf("HTTP %d: response did not identify the requested key", response.StatusCode)
	}
	return key, nil
}

func safeExactKeyRequestError(err error) error {
	var apiError httpapi.APIError
	if errors.As(err, &apiError) {
		// Retain the typed status while omitting server content and the
		// unchecked opaque identifier from the diagnostic.
		var wire struct {
			ExceptionCode string `json:"exceptionCode"`
		}
		body := apiError.Body
		apiError.Body = nil
		// The strict-identity MaaS contract signals missing identity with
		// this fixed code. Preserve the code without printing the backend's
		// free-form message or other fields.
		if apiError.StatusCode == http.StatusInternalServerError &&
			json.Unmarshal(body, &wire) == nil && wire.ExceptionCode == "AUTH_FAILURE" {
			apiError.Body = []byte("AUTH_FAILURE")
		}
		apiError.Path = "/v1/api-keys/{id}"
		return apiError
	}
	return errors.New(mutationFailureDetail(err))
}

func (client *Client) Validate(ctx context.Context, key string) (ValidationResult, error) {
	// The complete API key travels in the request body, so validation
	// requests never follow redirects: a 307 would forward the body to
	// another destination.
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/internal/v1/api-keys/validate", Body: ValidationRequest{Key: key},
		DisableRedirects: true,
	})
	if err != nil {
		var apiError httpapi.APIError
		if errors.As(err, &apiError) {
			apiError.Body = httpapi.Redact(apiError.Body, key)
			return ValidationResult{}, apiError
		}
		return ValidationResult{}, err
	}
	var wire struct {
		ValidationResult
		Valid *bool `json:"valid"`
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil || wire.Valid == nil {
		return ValidationResult{}, errors.New("invalid key validation response: expected JSON with an explicit boolean valid field")
	}
	wire.ValidationResult.Valid = *wire.Valid
	return wire.ValidationResult, nil
}
