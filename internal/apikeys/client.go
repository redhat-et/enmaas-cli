package apikeys

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/rcook/enmaas-cli/internal/httpapi"
)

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

func (client *Client) Create(ctx context.Context, request CreateRequest) (CreateResponse, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/v1/api-keys", Body: request, Headers: client.identityHeaders(),
	})
	if err != nil {
		return CreateResponse{}, err
	}
	return decode[CreateResponse](response)
}

func (client *Client) Search(ctx context.Context, request SearchRequest) (SearchResponse, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/v1/api-keys/search", Body: request, Headers: client.identityHeaders(),
	})
	if err != nil {
		return SearchResponse{}, err
	}
	return decode[SearchResponse](response)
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
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodGet, Path: "/v1/api-keys/" + id, Headers: client.identityHeaders(),
	})
	if err != nil {
		return APIKey{}, err
	}
	return decode[APIKey](response)
}

func (client *Client) Revoke(ctx context.Context, id string) (APIKey, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodDelete, Path: "/v1/api-keys/" + id, Headers: client.identityHeaders(),
	})
	if err != nil {
		return APIKey{}, err
	}
	return decode[APIKey](response)
}

func (client *Client) Validate(ctx context.Context, key string) (ValidationResult, error) {
	response, err := client.transport.Do(ctx, httpapi.Request{
		Method: http.MethodPost, Path: "/internal/v1/api-keys/validate", Body: ValidationRequest{Key: key},
	})
	if err != nil {
		return ValidationResult{}, err
	}
	return decode[ValidationResult](response)
}
