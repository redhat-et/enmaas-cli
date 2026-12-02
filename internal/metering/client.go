package metering

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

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

type PartnerUser struct {
	UserID string         `json:"user_id"`
	Active bool           `json:"active"`
	Tags   map[string]any `json:"tags"`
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

type QuotaPolicy struct {
	DefaultMonthlyUSD      float64  `json:"default_monthly_usd"`
	DefaultMonthlyTokens   int64    `json:"default_monthly_tokens"`
	Enforced               bool     `json:"enforced"`
	AllowedOverLimitModels []string `json:"allowed_over_limit_models"`
}

type QuotaPolicyUpdate struct {
	DefaultMonthlyUSD    *float64 `json:"default_monthly_usd,omitempty"`
	DefaultMonthlyTokens *int64   `json:"default_monthly_tokens,omitempty"`
	Enforced             *bool    `json:"enforced,omitempty"`
}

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
	BaseTokens       int64     `json:"base_tokens,omitempty"`
	RoleTokenBudget  int64     `json:"role_token_budget,omitempty"`
	TokenCredit      int64     `json:"token_credit,omitempty"`
	TokenSource      string    `json:"token_source,omitempty"`
	TokenLimit       int64     `json:"token_limit,omitempty"`
	OverLimitModels  []string  `json:"over_limit_models,omitempty"`
	Month            string    `json:"month"`
	MonthEnds        time.Time `json:"month_ends"`
	DenialsThisMonth int       `json:"denials_this_month"`
}

type userUsageSummary struct {
	Quota UserQuota `json:"quota"`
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

func (client *Client) CreatePartnerUser(ctx context.Context, request CreatePartnerUserRequest) (PartnerUser, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/api/v1/users", Body: request,
	})
	if err != nil {
		return PartnerUser{}, err
	}
	return decode[PartnerUser](response)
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

func (client *Client) ProvisionLogin(ctx context.Context, request LoginProvision) (ManagedPartnerUser, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPut, Path: "/api/v1/management/users", Body: request,
	})
	if err != nil {
		return ManagedPartnerUser{}, err
	}
	return decode[ManagedPartnerUser](response)
}

func (client *Client) DeactivatePartnerUser(ctx context.Context, userID string) (PartnerUser, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodDelete, Path: "/api/v1/users/" + url.PathEscape(userID),
	})
	if err != nil {
		return PartnerUser{}, err
	}
	return decode[PartnerUser](response)
}

func (client *Client) ReactivatePartnerUser(ctx context.Context, userID string) (PartnerUser, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/api/v1/users/" + url.PathEscape(userID) + "/reactivate",
	})
	if err != nil {
		return PartnerUser{}, err
	}
	return decode[PartnerUser](response)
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
	return decode[QuotaPolicy](response)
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
	if err != nil {
		return QuotaPolicy{}, err
	}
	return decode[QuotaPolicy](response)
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
	summary, err := decode[userUsageSummary](response)
	if err != nil {
		return UserQuota{}, err
	}
	if summary.Quota.Username == "" {
		return UserQuota{}, fmt.Errorf("quota response did not identify the caller")
	}
	return summary.Quota, nil
}
