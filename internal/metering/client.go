package metering

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

type Health struct {
	Status string `json:"status"`
}

type UsageTotals struct {
	Requests            int64   `json:"requests"`
	PromptTokens        int64   `json:"promptTokens"`
	CompletionTokens    int64   `json:"completionTokens"`
	TotalTokens         int64   `json:"totalTokens"`
	CachedInputTokens   int64   `json:"cachedInputTokens"`
	CacheCreationTokens int64   `json:"cacheCreationTokens"`
	ReasoningTokens     int64   `json:"reasoningTokens"`
	EstimatedCostUSD    float64 `json:"estimatedCostUsd"`
}

type ModelUsageReport struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	UsageTotals
}

type UserUsageReport struct {
	Username string             `json:"username"`
	Month    string             `json:"month"`
	AsOf     time.Time          `json:"asOf"`
	Totals   UsageTotals        `json:"totals"`
	Models   []ModelUsageReport `json:"models"`
}

type UsageReportRequest struct {
	UserIDs []string `json:"user_ids"`
	From    string   `json:"from"`
	To      string   `json:"to"`
}

type PartnerUserUsage struct {
	UserID string             `json:"user_id"`
	Tags   map[string]any     `json:"tags"`
	Active bool               `json:"active"`
	Totals UsageTotals        `json:"totals"`
	Models []ModelUsageReport `json:"models"`
}

type PartnerUsersUsageReport struct {
	From           time.Time          `json:"from"`
	To             time.Time          `json:"to"`
	AsOf           time.Time          `json:"as_of"`
	Users          []PartnerUserUsage `json:"users"`
	MissingUserIDs []string           `json:"missing_user_ids"`
}

type ProviderRef struct {
	ProviderName string `json:"providerName"`
	TargetModel  string `json:"targetModel"`
	APIFormat    string `json:"apiFormat"`
	Weight       int64  `json:"weight"`
}

type ModelCatalogEntry struct {
	ID           string        `json:"id"`
	OwnedBy      string        `json:"owned_by,omitempty"`
	ProviderRefs []ProviderRef `json:"provider_refs,omitempty"`
}

type ModelCatalogResponse struct {
	Object string              `json:"object"`
	Data   []ModelCatalogEntry `json:"data"`
}

// PublicModel is one entry of a standalone gateway's public model catalog.
// The gateway renders the deployment's configured models in the OpenAI
// list style, with the deployment's routing metadata under praxis.
type PublicModel struct {
	ID     string `json:"id"`
	Object string `json:"object,omitempty"`
	// Created has no omitempty: the pinned gateway emits created: 0, and
	// that valid zero value must be preserved in CLI JSON output.
	Created int64              `json:"created"`
	OwnedBy string             `json:"owned_by,omitempty"`
	Praxis  *PublicModelPraxis `json:"praxis,omitempty"`
}

// PublicModelPraxis carries a public catalog entry's routing metadata.
type PublicModelPraxis struct {
	Provider      string   `json:"provider,omitempty"`
	UpstreamModel string   `json:"upstream_model,omitempty"`
	Context       int64    `json:"context,omitempty"`
	Output        int64    `json:"output,omitempty"`
	Apis          []string `json:"apis,omitempty"`
}

// PublicModelCatalog is the standalone gateway's public model catalog
// (GET /v1/models).
type PublicModelCatalog struct {
	Object string        `json:"object"`
	Data   []PublicModel `json:"data"`
}

type PolicySubject struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type PolicyResource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type PolicyAction struct {
	Name string `json:"name"`
}

type PolicyContext struct {
	Tenant string `json:"tenant"`
}

type PolicyDecisionRequest struct {
	Subject  PolicySubject  `json:"subject"`
	Resource PolicyResource `json:"resource"`
	Action   PolicyAction   `json:"action"`
	Context  PolicyContext  `json:"context"`
}

type PolicyDecision struct {
	DecisionID    string    `json:"decisionId"`
	TenantID      string    `json:"tenant"`
	SubjectID     string    `json:"subjectId,omitempty"`
	PrincipalType string    `json:"principalType,omitempty"`
	ModelID       string    `json:"modelId,omitempty"`
	Action        string    `json:"action"`
	Decision      string    `json:"decision"`
	Reason        string    `json:"reason"`
	PolicyVersion int64     `json:"policyVersion"`
	AllowedModels []string  `json:"allowedModels"`
	LatencyMS     int64     `json:"latencyMs"`
	EvaluatedAt   time.Time `json:"evaluatedAt"`
}

type CreatePartnerUserRequest struct {
	UserID string         `json:"user_id"`
	Tags   map[string]any `json:"tags"`
}

// CreatePartnerUserKeyRequest uses the partner API's server-selected identity and expiry.
type CreatePartnerUserKeyRequest struct {
	Name string `json:"name"`
}

type PartnerUserKey struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Key            string `json:"key,omitempty"`
	Username       string `json:"username"`
	Subscription   string `json:"subscription"`
	Tenant         string `json:"tenant"`
	Status         string `json:"status"`
	CreationDate   string `json:"creationDate,omitempty"`
	ExpirationDate string `json:"expirationDate,omitempty"`
	LastUsedAt     string `json:"lastUsedAt,omitempty"`
}

type PartnerUser struct {
	UserID      string         `json:"user_id"`
	Active      bool           `json:"active"`
	Tags        map[string]any `json:"tags"`
	KeysRevoked *int64         `json:"keys_revoked,omitempty"`
}

type LoginProvision struct {
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Role    string `json:"role,omitempty"`
	Active  *bool  `json:"active,omitempty"`
}

type ManagedPartnerUser struct {
	UserID string         `json:"user_id"`
	Role   string         `json:"role"`
	Active bool           `json:"active"`
	Tags   map[string]any `json:"tags"`
}

type PartnerUserPage struct {
	Users    []PartnerUser `json:"users"`
	NextPage *string       `json:"next_page"`
}

// QuotaPolicy is the global quota policy. DefaultMonthlyTokens is a pointer
// because older service versions do not return a token quota: an absent
// field must not be misrepresented as an explicit zero.
type QuotaPolicy struct {
	DefaultMonthlyUSD      float64  `json:"default_monthly_usd"`
	DefaultMonthlyTokens   *int64   `json:"default_monthly_tokens,omitempty"`
	Enforced               bool     `json:"enforced"`
	AllowedOverLimitModels []string `json:"allowed_over_limit_models"`
}

type QuotaPolicyUpdate struct {
	DefaultMonthlyUSD    *float64 `json:"default_monthly_usd,omitempty"`
	DefaultMonthlyTokens *int64   `json:"default_monthly_tokens,omitempty"`
	Enforced             *bool    `json:"enforced,omitempty"`
}

// UserQuota is the caller's effective quota. Token-quota fields are
// pointers because the service omits them (its own contract uses omitempty)
// when no token budget applies; an absent value must not be misrepresented
// as an explicit zero.
type UserQuota struct {
	Username         string    `json:"username"`
	Enforced         bool      `json:"enforced"`
	Exempt           bool      `json:"exempt"`
	BaseUSD          float64   `json:"base_usd"`
	RoleBudgetUSD    float64   `json:"role_budget_usd,omitempty"`
	CreditUSD        float64   `json:"credit_usd,omitempty"`
	BudgetSource     string    `json:"budget_source,omitempty"`
	LimitUSD         float64   `json:"limit_usd"`
	SpentUSD         float64   `json:"spent_usd"`
	BaseTokens       *int64    `json:"base_tokens,omitempty"`
	RoleTokenBudget  *int64    `json:"role_token_budget,omitempty"`
	TokenCredit      *int64    `json:"token_credit,omitempty"`
	TokenSource      *string   `json:"token_source,omitempty"`
	TokenLimit       *int64    `json:"token_limit,omitempty"`
	OverLimitModels  []string  `json:"over_limit_models,omitempty"`
	Month            string    `json:"month"`
	MonthEnds        time.Time `json:"month_ends"`
	DenialsThisMonth int       `json:"denials_this_month"`
}

type userUsageSummary struct {
	Quota json.RawMessage `json:"quota"`
}

type Client struct {
	transport        *httpapi.Client
	origin           string
	originConfigured bool
}

func New(transport *httpapi.Client) *Client {
	return &Client{transport: transport}
}

// SetOrigin configures the public management origin sent as the Origin
// header on the login request and on session-authenticated quota mutations.
// A configured value replaces the automatic same-origin headers. An empty
// value disables them without sending an Origin header.
func (client *Client) SetOrigin(origin string) {
	client.origin = origin
	client.originConfigured = true
	client.transport.SetSameOrigin(false)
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

func (client *Client) Health(ctx context.Context) (Health, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{Method: http.MethodGet, Path: "/health"})
	if err != nil {
		return Health{}, err
	}
	return decode[Health](response)
}

func (client *Client) Ready(ctx context.Context) (Health, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{Method: http.MethodGet, Path: "/ready"})
	if err != nil {
		return Health{}, err
	}
	return decode[Health](response)
}

func (client *Client) UserUsage(ctx context.Context, username string) (UserUsageReport, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet,
		Path:   "/api/v1/usage/users/" + url.PathEscape(username),
	})
	if err != nil {
		return UserUsageReport{}, err
	}
	return decode[UserUsageReport](response)
}

func (client *Client) UsageReport(ctx context.Context, request UsageReportRequest) (PartnerUsersUsageReport, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost,
		Path:   "/api/v1/usage/reports",
		Body:   request,
	})
	if err != nil {
		return PartnerUsersUsageReport{}, err
	}
	return decode[PartnerUsersUsageReport](response)
}

// PublicModels reads the standalone gateway's public model catalog
// (GET /v1/models, an unauthenticated endpoint). The response is held to
// the gateway's specific contract — a list discriminator, a present
// non-null data array, and identified entries — because the generic
// decoder tolerates empty, null, and structureless bodies that a
// misrouted endpoint could return.
func (client *Client) PublicModels(ctx context.Context) (PublicModelCatalog, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{Method: http.MethodGet, Path: "/v1/models"})
	if err != nil {
		return PublicModelCatalog{}, err
	}
	catalog, err := decode[PublicModelCatalog](response)
	if err != nil {
		return PublicModelCatalog{}, err
	}
	if catalog.Object != "list" {
		return PublicModelCatalog{}, fmt.Errorf("public model catalog: unexpected object discriminator %q", catalog.Object)
	}
	if catalog.Data == nil {
		return PublicModelCatalog{}, errors.New("public model catalog: missing or null data array")
	}
	for _, model := range catalog.Data {
		if strings.TrimSpace(model.ID) == "" {
			return PublicModelCatalog{}, errors.New("public model catalog: model entry without an identifier")
		}
	}
	return catalog, nil
}

func (client *Client) Models(ctx context.Context) (ModelCatalogResponse, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet,
		Path:   "/api/v1/models",
	})
	if err != nil {
		return ModelCatalogResponse{}, err
	}
	return decode[ModelCatalogResponse](response)
}

func (client *Client) PolicyDecide(ctx context.Context, request PolicyDecisionRequest) (PolicyDecision, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost,
		Path:   "/api/v2/policy/decide",
		Body:   request,
	})
	if err != nil {
		return PolicyDecision{}, err
	}
	return decode[PolicyDecision](response)
}

func (client *Client) CreatePartnerUser(ctx context.Context, request CreatePartnerUserRequest, configuredBearers ...string) (PartnerUser, error) {
	requestedID := strings.ToLower(strings.TrimSpace(request.UserID))
	parsedID, idErr := uuid.Parse(requestedID)
	validID := idErr == nil && parsedID.String() == requestedID
	unconfirmed := func(cause error) (PartnerUser, error) {
		account := "the requested account UUID"
		if validID && !client.transport.CredentialsOverlapIdentifier(request.UserID, configuredBearers...) {
			account += " " + requestedID
		}
		return PartnerUser{}, fmt.Errorf("partner account creation could not be confirmed: %w. The account may have been created. Reconcile %s before retrying.", cause, account)
	}

	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/api/v1/users", Body: request,
		// Mutating partner-user requests never follow redirects, including
		// same-origin ones: a followed redirect could silently mutate
		// another resource while the CLI reports success.
		DisableRedirects: true,
	})
	if err != nil {
		var apiError httpapi.APIError
		if errors.As(err, &apiError) {
			if apiError.StatusCode < http.StatusInternalServerError {
				return PartnerUser{}, err
			}
			return unconfirmed(err)
		}
		return unconfirmed(errors.New(mutationFailureDetail(err)))
	}

	// PriceTag returns a 201 record with a canonical UUID. New accounts
	// default to active. Keep missing or null state distinct from false.
	if response.StatusCode != http.StatusCreated {
		return unconfirmed(fmt.Errorf("HTTP %d: expected HTTP 201 with the created account", response.StatusCode))
	}
	var wire struct {
		PartnerUser
		Active *bool `json:"active"`
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil {
		return unconfirmed(errors.New("invalid account response"))
	}
	if !validID || wire.UserID != requestedID {
		return unconfirmed(errors.New("response did not identify the requested account"))
	}
	if wire.Active == nil || !*wire.Active {
		return unconfirmed(errors.New("response did not confirm an active account"))
	}
	wire.PartnerUser.Active = *wire.Active
	return wire.PartnerUser, nil
}

// CreatePartnerUserKey mints one MaaS API key for an existing partner user
// through PriceTag's per-user key endpoint, which selects the user's
// identity, tracks the created key and revokes tracked keys when the user
// is deactivated. The verified PriceTag contract (revision 2157fba)
// confirms a mint with HTTP 200 and the created key record: a nonblank key
// identifier, the one-time key value, the requested name and an active
// status. Anything else leaves the mint unconfirmed — the key may exist
// without being counted — and is reported for reconciliation.
func (client *Client) CreatePartnerUserKey(ctx context.Context, userID string, request CreatePartnerUserKeyRequest, configuredBearers ...string) (PartnerUserKey, error) {
	owner := strings.TrimSpace(userID)
	// A diagnostic must not disclose credential material through any
	// rendered representation of a request value. The raw user identifier,
	// its URL-escaped request-path form, the requested key name and its
	// quoted form are each checked, because escaping and quoting can create
	// an overlap the raw value alone does not have, and a rendered raw
	// value lets an observer derive its escaped or quoted form. A value is
	// omitted when any of its representations overlaps a credential; the
	// key names sent to PriceTag are unchanged.
	identifierSafe := !client.transport.CredentialsOverlapIdentifier(userID, configuredBearers...) &&
		!client.transport.CredentialsOverlapIdentifier(url.PathEscape(userID), configuredBearers...)
	nameSafe := !client.transport.CredentialsOverlapIdentifier(request.Name, configuredBearers...) &&
		!client.transport.CredentialsOverlapIdentifier(strconv.Quote(request.Name), configuredBearers...)
	unconfirmed := func(cause error) (PartnerUserKey, error) {
		subject := "partner key creation"
		if strings.TrimSpace(request.Name) != "" && nameSafe {
			subject = fmt.Sprintf("partner key creation of key %q", request.Name)
		}
		account := "the created user"
		if owner != "" && identifierSafe {
			account += " " + owner
		}
		return PartnerUserKey{}, fmt.Errorf("%s could not be confirmed: %w. The key may have been created. Reconcile %s and its keys before retrying.", subject, cause, account)
	}

	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/api/v1/users/" + url.PathEscape(userID) + "/keys", Body: request,
		// Mutating partner-user requests never follow redirects, including
		// same-origin ones: a followed redirect could silently mint a key
		// while the CLI reports a different outcome.
		DisableRedirects: true,
	})
	if err != nil {
		// The failure is reduced to a controlled classification: the HTTP
		// method, path and status of an API error, or a safely categorized
		// transport failure. Response bodies are omitted because they can
		// carry one-time key material. The classified path is withheld —
		// leaving the status — whenever the rendered path, or any
		// representation of the user identifier it embeds, overlaps a
		// configured credential.
		var apiError httpapi.APIError
		if errors.As(err, &apiError) && (!identifierSafe ||
			client.transport.CredentialsOverlapIdentifier(apiError.Path, configuredBearers...)) {
			return unconfirmed(fmt.Errorf("HTTP %d", apiError.StatusCode))
		}
		return unconfirmed(errors.New(mutationFailureDetail(err)))
	}
	if response.StatusCode != http.StatusOK {
		return unconfirmed(fmt.Errorf("HTTP %d: expected HTTP 200 with the created key", response.StatusCode))
	}
	var key PartnerUserKey
	if err := json.Unmarshal(response.Body, &key); err != nil {
		return unconfirmed(errors.New("invalid key response"))
	}
	if strings.TrimSpace(key.ID) == "" {
		return unconfirmed(errors.New("response did not include the key identifier"))
	}
	if strings.TrimSpace(key.Key) == "" {
		return unconfirmed(errors.New("response did not include the one-time key value"))
	}
	if key.Name != strings.TrimSpace(request.Name) {
		return unconfirmed(errors.New("response did not confirm the requested key name"))
	}
	if key.Status != "active" {
		return unconfirmed(errors.New("response did not confirm an active key"))
	}
	return key, nil
}

func (client *Client) LoginWithAPIKey(ctx context.Context, apiKey string) error {
	client.transport.SetSameOrigin(!client.originConfigured)
	request := httpapi.Request{
		Method:           http.MethodPost,
		Path:             "/login",
		Form:             url.Values{"api_key": {apiKey}},
		DisableRedirects: true,
		SuccessStatuses:  []int{http.StatusOK, http.StatusFound},
	}
	if client.origin != "" {
		request.Headers = map[string]string{"Origin": client.origin}
	}
	response, err := client.transport.Do(ctx, request)
	if err != nil {
		var apiError httpapi.APIError
		if errors.As(err, &apiError) {
			apiError.Body = httpapi.Redact(apiError.Body, apiKey)
			return apiError
		}
		return err
	}
	cookie, found := sessionCookie(response.Headers)
	if !found {
		return fmt.Errorf("login response did not set a %s session cookie", sessionCookieName)
	}
	// Serialize through the standard library so the outgoing Cookie header
	// matches http.Request.AddCookie: values containing spaces or commas
	// are quoted, and only the name and value are transmitted — Set-Cookie
	// attributes such as Path, Expires, Max-Age, HttpOnly, and Secure are
	// never forwarded.
	scratch := &http.Request{Header: make(http.Header)}
	scratch.AddCookie(cookie)
	client.transport.SetCookie(scratch.Header.Get("Cookie"))
	return nil
}

// sessionCookieName is the session cookie set by both pinned metering
// services on a successful API-key login.
const sessionCookieName = "metering_session"

// sessionCookie selects the metering session cookie from every Set-Cookie
// header using the standard-library parser, independent of the ordering an
// ingress or reverse proxy may impose. The first occurrence of the session
// cookie wins; a selected session cookie that is empty, malformed, or
// marked for deletion fails the login rather than falling through to a
// later one. The parsed cookie is returned so the outgoing Cookie header
// can be serialized with the standard library.
func sessionCookie(headers http.Header) (*http.Cookie, bool) {
	for _, raw := range headers.Values("Set-Cookie") {
		cookie, err := http.ParseSetCookie(raw)
		if err != nil || cookie == nil {
			// A header the standard parser rejects cannot be trusted. If
			// its name field is the session cookie, fail the login rather
			// than falling through to a later Set-Cookie header.
			if setCookieName(raw) == sessionCookieName {
				return nil, false
			}
			continue
		}
		if cookie.Name != sessionCookieName {
			continue
		}
		if !sessionCookieUsable(cookie) {
			return nil, false
		}
		return cookie, true
	}
	return nil, false
}

// setCookieName returns the name field of a raw Set-Cookie header using
// the same first-attribute split as the standard parser. It is only used
// to decide whether a rejected header targeted the session cookie.
func setCookieName(raw string) string {
	attribute, _, _ := strings.Cut(raw, ";")
	name, _, _ := strings.Cut(strings.TrimSpace(attribute), "=")
	return strings.TrimSpace(name)
}

// sessionCookieUsable reports whether the selected session cookie holds a
// usable value: non-empty and not marked for expiry. A parsed negative
// MaxAge is a deletion instruction; a positive MaxAge takes precedence over
// Expires per RFC 6265; when MaxAge is unspecified, a valid Expires in the
// past expires the cookie.
func sessionCookieUsable(cookie *http.Cookie) bool {
	if cookie.Value == "" {
		return false
	}
	if cookie.MaxAge < 0 {
		return false
	}
	if cookie.MaxAge == 0 && !cookie.Expires.IsZero() && cookie.Expires.Before(time.Now()) {
		return false
	}
	return true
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

// ProvisionLogin provisions or updates a standalone management login. The
// verified PriceTag contract answers with the updated record — read back
// inside the same transaction on the source build e4ba826d, and after the
// commit on the published revisions b1c5ce0e and ce9c6c51 — always
// carrying the user identifier, a non-blank role and an explicit active
// flag, so the response confirms explicitly requested role and active
// values. An empty, null, blank or incomplete 2xx body — or one that does
// not confirm the requested values — leaves the mutation unconfirmed and
// is reported for reconciliation rather than as success.
func (client *Client) ProvisionLogin(ctx context.Context, request LoginProvision) (ManagedPartnerUser, error) {
	recovery := fmt.Sprintf("reconcile the exact requested subject %q before retrying", request.Subject)
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPut, Path: "/api/v1/management/users", Body: request,
		// Mutating management requests never follow redirects, including
		// same-origin ones: a followed redirect could act on another
		// resource while the CLI reports success.
		DisableRedirects: true,
	})
	if err != nil {
		// The request failed after being sent, so the outcome is unknown.
		// The failure is reduced to a controlled classification: the HTTP
		// method, path and status of an API error are preserved when
		// available, and transport failures keep their safely established
		// categories. Underlying error text is never interpolated — the
		// transport wraps response-body read failures verbatim, and those
		// can carry server-controlled content — and API error bodies and
		// redirect destinations are omitted.
		return ManagedPartnerUser{}, fmt.Errorf("provisioning outcome could not be confirmed: %s: the mutation may or may not have been applied; %s",
			mutationFailureDetail(err), recovery)
	}
	// Decode through a wire type that distinguishes an absent or null
	// active field from an explicit false value; the shared decoder would
	// silently accept an empty body as a zero value.
	var wire struct {
		UserID *string        `json:"user_id"`
		Role   *string        `json:"role"`
		Active *bool          `json:"active"`
		Tags   map[string]any `json:"tags"`
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil {
		return ManagedPartnerUser{}, fmt.Errorf("provisioning outcome could not be confirmed: the response could not be decoded; the mutation may or may not have been applied; %s", recovery)
	}
	if wire.UserID == nil || strings.TrimSpace(*wire.UserID) == "" {
		return ManagedPartnerUser{}, fmt.Errorf("provisioning could not be confirmed: the response did not include the user identifier; the mutation may or may not have been applied; %s", recovery)
	}
	if wire.Role == nil || strings.TrimSpace(*wire.Role) == "" {
		return ManagedPartnerUser{}, fmt.Errorf("provisioning could not be confirmed: the response did not include a usable role; the mutation may or may not have been applied; %s", recovery)
	}
	if wire.Active == nil {
		return ManagedPartnerUser{}, fmt.Errorf("provisioning could not be confirmed: the response did not include an explicit active state; the mutation may or may not have been applied; %s", recovery)
	}
	user := ManagedPartnerUser{UserID: *wire.UserID, Role: *wire.Role, Active: *wire.Active, Tags: wire.Tags}
	if request.Role != "" && user.Role != request.Role {
		// The returned role value is server-controlled and is not echoed.
		return ManagedPartnerUser{}, fmt.Errorf("provisioning could not be confirmed: the response did not confirm the requested role %q; the mutation may or may not have been applied; %s", request.Role, recovery)
	}
	if request.Active != nil && user.Active != *request.Active {
		return ManagedPartnerUser{}, fmt.Errorf("provisioning could not be confirmed: the response reports active=%v instead of the requested %v; %s", user.Active, *request.Active, recovery)
	}
	return user, nil
}

func (client *Client) DeactivatePartnerUser(ctx context.Context, userID string) (PartnerUser, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodDelete, Path: "/api/v1/users/" + url.PathEscape(userID),
		// Mutating partner-user requests never follow redirects, including
		// same-origin ones: a followed redirect could silently mutate
		// another resource while the CLI reports success.
		DisableRedirects: true,
	})
	if err != nil {
		return PartnerUser{}, err
	}
	return confirmPartnerLifecycle(response, userID, false)
}

func (client *Client) ReactivatePartnerUser(ctx context.Context, userID string) (PartnerUser, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/api/v1/users/" + url.PathEscape(userID) + "/reactivate",
		// Mutating partner-user requests never follow redirects, including
		// same-origin ones: a followed redirect could silently mutate
		// another resource while the CLI reports success.
		DisableRedirects: true,
	})
	if err != nil {
		return PartnerUser{}, err
	}
	return confirmPartnerLifecycle(response, userID, true)
}

func confirmPartnerLifecycle(response httpapi.Response, userID string, active bool) (PartnerUser, error) {
	unconfirmed := func(reason string) (PartnerUser, error) {
		return PartnerUser{}, fmt.Errorf("partner account change could not be confirmed (HTTP %d): %s. The change may have applied. Read back the exact account and its tracked-key state before retrying.", response.StatusCode, reason)
	}
	if response.StatusCode != http.StatusOK {
		return unconfirmed("expected HTTP 200 with the account state")
	}

	var wire struct {
		PartnerUser
		Active            *bool `json:"active"`
		RevocationPending bool  `json:"key_revocation_pending"`
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil {
		return unconfirmed("invalid account response")
	}
	// PriceTag normalizes UUID input before the lookup and returns the canonical ID.
	if wire.UserID == "" || wire.UserID != strings.ToLower(strings.TrimSpace(userID)) {
		return unconfirmed("response did not identify the requested account")
	}
	if wire.Active == nil || *wire.Active != active {
		return unconfirmed("response did not confirm the requested active state")
	}
	if wire.RevocationPending {
		return unconfirmed("key revocation is pending")
	}
	wire.PartnerUser.Active = *wire.Active
	return wire.PartnerUser, nil
}

func (client *Client) ListPartnerUsers(ctx context.Context, limit, offset int, includeInactive bool) (PartnerUserPage, error) {
	values := url.Values{}
	if limit > 0 {
		values.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		values.Set("offset", strconv.Itoa(offset))
	}
	if includeInactive {
		values.Set("include_inactive", "true")
	}
	path := "/api/v1/users"
	if encoded := values.Encode(); encoded != "" {
		path += "?" + encoded
	}
	response, err := client.transport.Do(ctx, httpapi.Request{Method: http.MethodGet, Path: path})
	if err != nil {
		return PartnerUserPage{}, err
	}
	return decode[PartnerUserPage](response)
}

func (client *Client) GetQuotaPolicy(ctx context.Context) (QuotaPolicy, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet, Path: "/api/v1/admin/safety-net",
		// Session-authenticated requests never follow redirects: the
		// session cookie must not reach another destination.
		DisableRedirects: true,
	})
	if err != nil {
		return QuotaPolicy{}, err
	}
	policy, err := decodeQuotaPolicy(response.Body, QuotaPolicyUpdate{})
	if err != nil {
		return QuotaPolicy{}, fmt.Errorf("invalid quota policy response: %w", err)
	}
	return policy, nil
}

func (client *Client) SetQuotaPolicy(ctx context.Context, update QuotaPolicyUpdate) (QuotaPolicy, error) {
	request := httpapi.Request{
		Method: http.MethodPut, Path: "/api/v1/admin/safety-net", Body: update,
		// Session-authenticated requests never follow redirects: the
		// session cookie and the Origin header must not reach another
		// destination.
		DisableRedirects: true,
	}
	if client.origin != "" {
		request.Headers = map[string]string{"Origin": client.origin}
	}
	response, err := client.transport.Do(ctx, request)
	var policy QuotaPolicy
	if err == nil {
		policy, err = decodeQuotaPolicy(response.Body, update)
		if err != nil {
			err = fmt.Errorf("PUT %s: HTTP %d: %w", request.Path, response.StatusCode, err)
		}
	}
	if err != nil {
		// The reference handler can commit before failing to read the updated
		// policy. Even an HTTP error can leave the write outcome uncertain.
		return QuotaPolicy{}, fmt.Errorf("could not confirm quota policy update. Run enmaas quota get against the same server before retrying: %w", err)
	}
	return policy, nil
}

// decodeQuotaPolicy validates the shared read and write response. When update
// has fields set, it also confirms that the response reflects those changes.
func decodeQuotaPolicy(body []byte, update QuotaPolicyUpdate) (QuotaPolicy, error) {
	var wire struct {
		DefaultMonthlyUSD      json.RawMessage `json:"default_monthly_usd"`
		DefaultMonthlyTokens   *int64          `json:"default_monthly_tokens"`
		Enforced               *bool           `json:"enforced"`
		AllowedOverLimitModels json.RawMessage `json:"allowed_over_limit_models"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return QuotaPolicy{}, errors.New("expected a JSON policy object with correctly typed fields")
	}
	usd, err := strconv.ParseFloat(string(wire.DefaultMonthlyUSD), 64)
	if err != nil {
		return QuotaPolicy{}, errors.New("policy response must contain numeric default_monthly_usd")
	}
	if wire.Enforced == nil {
		return QuotaPolicy{}, errors.New("policy response must contain boolean enforced")
	}
	var models []*string
	if err := json.Unmarshal(wire.AllowedOverLimitModels, &models); err != nil {
		return QuotaPolicy{}, errors.New("policy response must contain allowed_over_limit_models as an array of strings or null")
	}
	var allowed []string
	if models != nil {
		allowed = make([]string, len(models))
		for i, model := range models {
			if model == nil {
				return QuotaPolicy{}, errors.New("allowed_over_limit_models must contain only strings")
			}
			allowed[i] = *model
		}
	}
	if update.DefaultMonthlyUSD != nil && !confirmsQuotaUSD(*update.DefaultMonthlyUSD, wire.DefaultMonthlyUSD) {
		return QuotaPolicy{}, errors.New("policy response did not confirm the requested default_monthly_usd")
	}
	if update.DefaultMonthlyTokens != nil &&
		(wire.DefaultMonthlyTokens == nil || *wire.DefaultMonthlyTokens != *update.DefaultMonthlyTokens) {
		return QuotaPolicy{}, errors.New("policy response did not confirm the requested default_monthly_tokens")
	}
	if update.Enforced != nil && *wire.Enforced != *update.Enforced {
		return QuotaPolicy{}, errors.New("policy response did not confirm the requested enforced value")
	}
	return QuotaPolicy{
		DefaultMonthlyUSD:      usd,
		DefaultMonthlyTokens:   wire.DefaultMonthlyTokens,
		Enforced:               *wire.Enforced,
		AllowedOverLimitModels: allowed,
	}, nil
}

func confirmsQuotaUSD(requested float64, returned json.RawMessage) bool {
	// lib/pq sends the shortest round-trippable decimal for a float64.
	// PostgreSQL NUMERIC(12,2) rounds that decimal to cents, with ties
	// away from zero. Compare exact decimals before converting for output.
	request, ok := new(big.Rat).SetString(strconv.FormatFloat(requested, 'f', -1, 64))
	if !ok {
		return false
	}
	expected, _ := new(big.Rat).SetString(request.FloatString(2))
	actual, ok := new(big.Rat).SetString(string(returned))
	return ok && actual.Cmp(expected) == 0
}

func (client *Client) UserQuota(ctx context.Context) (UserQuota, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet,
		Path:   "/api/v1/me/usage/summary",
		// Session-authenticated requests never follow redirects: the
		// session cookie must not reach another destination.
		DisableRedirects: true,
	})
	if err != nil {
		return UserQuota{}, err
	}
	var summary userUsageSummary
	if err := json.Unmarshal(response.Body, &summary); err != nil {
		return UserQuota{}, errors.New("quota summary response must be a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(summary.Quota, &fields); err != nil || fields == nil {
		return UserQuota{}, errors.New("quota summary response must contain a quota object")
	}
	// Check presence separately because Go's JSON decoder accepts missing and
	// null scalars as zero values. Optional fields still use UserQuota's tags.
	for _, field := range []string{
		"username", "enforced", "exempt", "base_usd", "limit_usd", "spent_usd",
		"month", "month_ends", "denials_this_month",
	} {
		value, ok := fields[field]
		if !ok || string(value) == "null" {
			return UserQuota{}, fmt.Errorf("quota response must contain a non-null %s field", field)
		}
	}
	var quota UserQuota
	if err := json.Unmarshal(summary.Quota, &quota); err != nil {
		return UserQuota{}, errors.New("quota response contains invalid field types or timestamps")
	}
	if quota.Username == "" {
		return UserQuota{}, fmt.Errorf("quota response did not identify the caller")
	}
	return quota, nil
}
