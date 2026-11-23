package apikeys_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/apikeys"
	"github.com/rcook/enmaas-cli/internal/httpapi"
)

func identity() apikeys.Identity {
	return apikeys.Identity{
		Username: "user@example.com",
		Groups:   []string{"GE", "platform"},
		Tenant:   "models-as-a-service",
	}
}

func TestCreateSendsContractRequest(t *testing.T) {
	var method, path, username, groups, tenant string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		username = request.Header.Get("X-MaaS-Username")
		groups = request.Header.Get("X-MaaS-Group")
		tenant = request.Header.Get("X-MaaS-Tenant")
		_ = json.NewDecoder(request.Body).Decode(&body)
		writer.WriteHeader(http.StatusCreated)
		_, _ = writer.Write([]byte(`{"key":"sk-oai-test_secret","keyPrefix":"sk-oai-test_","id":"key-id","name":"dev","subscription":"","createdAt":"2026-11-21T12:00:00Z","ephemeral":false,"labels":{"team":"enmaas"}}`))
	}))
	defer server.Close()

	client := apikeys.New(httpapi.New(server.URL, "bearer", time.Second), identity())
	response, err := client.Create(context.Background(), apikeys.CreateRequest{
		Name:        "dev",
		Description: "development key",
		ExpiresIn:   "1h",
		Labels:      map[string]string{"team": "enmaas"},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if method != http.MethodPost || path != "/v1/api-keys" {
		t.Errorf("request = %s %s, want POST /v1/api-keys", method, path)
	}
	if username != "user@example.com" {
		t.Errorf("username header = %q", username)
	}
	if groups != `["GE","platform"]` {
		t.Errorf("groups header = %q", groups)
	}
	if tenant != "models-as-a-service" {
		t.Errorf("tenant header = %q", tenant)
	}
	if body["name"] != "dev" || body["description"] != "development key" || body["expiresIn"] != "1h" {
		t.Errorf("request body = %#v", body)
	}
	if response.Key != "sk-oai-test_secret" || response.ID != "key-id" {
		t.Errorf("response = %#v", response)
	}
}

func TestSearchSendsFiltersSortAndPagination(t *testing.T) {
	var body apikeys.SearchRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/v1/api-keys/search" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"key-id","name":"dev","username":"user@example.com","subscription":"","tenant":"models-as-a-service","creationDate":"2026-11-21T12:00:00Z","status":"active","ephemeral":false}],"has_more":false}`))
	}))
	defer server.Close()

	client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
	response, err := client.Search(context.Background(), apikeys.SearchRequest{
		Filters:    &apikeys.SearchFilters{Username: "user@example.com", Status: []string{"active"}},
		Sort:       &apikeys.SortParams{By: "created_at", Order: "desc"},
		Pagination: &apikeys.PaginationParams{Limit: 10, Offset: 2},
	})
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}

	if body.Filters == nil || body.Filters.Username != "user@example.com" || len(body.Filters.Status) != 1 {
		t.Errorf("filters = %#v", body.Filters)
	}
	if body.Pagination.Limit != 10 || body.Pagination.Offset != 2 {
		t.Errorf("pagination = %#v", body.Pagination)
	}
	if len(response.Data) != 1 || response.Data[0].ID != "key-id" {
		t.Errorf("response = %#v", response)
	}
}

func TestConfigReadsExpirationLimits(t *testing.T) {
	var method, path string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		method = request.Method
		path = request.URL.Path
		_, _ = writer.Write([]byte(`{"max_expiration_days":30,"ephemeral_max_expiration":"1h0m0s"}`))
	}))
	defer server.Close()

	client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
	config, err := client.Config(context.Background())
	if err != nil {
		t.Fatalf("Config() error = %v", err)
	}
	if method != http.MethodGet || path != "/v1/api-keys/config" {
		t.Errorf("request = %s %s, want GET /v1/api-keys/config", method, path)
	}
	if config.MaxExpirationDays != 30 || config.EphemeralMaxExpiration != "1h0m0s" {
		t.Errorf("config = %#v", config)
	}
}

func TestGetRevokeAndValidateUseCorrectPaths(t *testing.T) {
	tests := []struct {
		name   string
		invoke func(client *apikeys.Client) error
		method string
		path   string
	}{
		{
			name: "get",
			invoke: func(client *apikeys.Client) error {
				_, err := client.Get(context.Background(), "key-id")
				return err
			},
			method: http.MethodGet,
			path:   "/v1/api-keys/key-id",
		},
		{
			name: "revoke",
			invoke: func(client *apikeys.Client) error {
				_, err := client.Revoke(context.Background(), "key-id")
				return err
			},
			method: http.MethodDelete,
			path:   "/v1/api-keys/key-id",
		},
		{
			name: "validate",
			invoke: func(client *apikeys.Client) error {
				_, err := client.Validate(context.Background(), "secret")
				return err
			},
			method: http.MethodPost,
			path:   "/internal/v1/api-keys/validate",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var method, path string
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				method = request.Method
				path = request.URL.Path
				_, _ = writer.Write([]byte(`{}`))
			}))
			defer server.Close()

			client := apikeys.New(httpapi.New(server.URL, "", time.Second), identity())
			if err := test.invoke(client); err != nil {
				t.Fatalf("invoke() error = %v", err)
			}
			if method != test.method || path != test.path {
				t.Errorf("request = %s %s, want %s %s", method, path, test.method, test.path)
			}
		})
	}
}
