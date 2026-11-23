package metering_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/httpapi"
	"github.com/rcook/enmaas-cli/internal/metering"
)

func TestHealthReadyAndModels(t *testing.T) {
	var methods []string
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		methods = append(methods, request.Method)
		paths = append(paths, request.URL.Path)
		if request.URL.Path == "/api/v1/models" {
			_, _ = writer.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o","owned_by":"openai"}]}`))
			return
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
	if _, err := client.Health(context.Background()); err != nil {
		t.Fatalf("Health() error = %v", err)
	}
	if _, err := client.Ready(context.Background()); err != nil {
		t.Fatalf("Ready() error = %v", err)
	}
	models, err := client.Models(context.Background())
	if err != nil {
		t.Fatalf("Models() error = %v", err)
	}

	wantMethods := []string{http.MethodGet, http.MethodGet, http.MethodGet}
	wantPaths := []string{"/health", "/ready", "/api/v1/models"}
	for index := range wantMethods {
		if methods[index] != wantMethods[index] || paths[index] != wantPaths[index] {
			t.Fatalf("request %d = %s %s, want %s %s", index, methods[index], paths[index], wantMethods[index], wantPaths[index])
		}
	}
	if len(models.Data) != 1 || models.Data[0].ID != "gpt-4o" {
		t.Errorf("models = %#v", models)
	}
}

func TestUserUsageUsesEscapedPathSegment(t *testing.T) {
	var path, authorization string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		path = request.URL.Path
		authorization = request.Header.Get("Authorization")
		_, _ = writer.Write([]byte(`{"username":"user@example.com","month":"2026-11","asOf":"2026-11-21T12:00:00Z","totals":{"requests":3},"models":[]}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
	report, err := client.UserUsage(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("UserUsage() error = %v", err)
	}
	if path != "/api/v1/usage/users/user@example.com" {
		t.Errorf("path = %q", path)
	}
	if authorization != "Bearer partner-token" {
		t.Errorf("Authorization = %q", authorization)
	}
	if report.Totals.Requests != 3 {
		t.Errorf("requests = %d, want 3", report.Totals.Requests)
	}
}

func TestUsageReportSendsHalfOpenRange(t *testing.T) {
	var body metering.UsageReportRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/usage/reports" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		_, _ = writer.Write([]byte(`{"from":"2026-11-01T00:00:00Z","to":"2026-11-02T00:00:00Z","as_of":"2026-11-21T12:00:00Z","users":[],"missing_user_ids":[]}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
	report, err := client.UsageReport(context.Background(), metering.UsageReportRequest{
		UserIDs: []string{"123e4567-e89b-12d3-a456-426614174000"},
		From:    "2026-11-01T00:00:00Z",
		To:      "2026-11-02T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("UsageReport() error = %v", err)
	}
	if len(body.UserIDs) != 1 || body.From != "2026-11-01T00:00:00Z" || body.To != "2026-11-02T00:00:00Z" {
		t.Errorf("request = %#v", body)
	}
	if !report.AsOf.IsZero() == false && report.AsOf.Format(time.RFC3339) != "2026-11-21T12:00:00Z" {
		t.Errorf("as_of = %s", report.AsOf)
	}
}

func TestPolicyDecideSendsAuthZENRequest(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v2/policy/decide" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		_, _ = writer.Write([]byte(`{"decisionId":"decision-id","tenant":"tenant-id","subjectId":"subject-id","action":"invoke","decision":"allow","reason":"allowed","policyVersion":1,"allowedModels":null,"latencyMs":1,"evaluatedAt":"2026-11-21T12:00:00Z"}`))
	}))
	defer server.Close()

	client := metering.New(httpapi.New(server.URL, "partner-token", time.Second))
	decision, err := client.PolicyDecide(context.Background(), metering.PolicyDecisionRequest{
		Subject:  metering.PolicySubject{Type: "partner_user", ID: "123e4567-e89b-12d3-a456-426614174000"},
		Resource: metering.PolicyResource{Type: "model", ID: "gpt-4o"},
		Action:   metering.PolicyAction{Name: "invoke"},
		Context:  metering.PolicyContext{Tenant: "default"},
	})
	if err != nil {
		t.Fatalf("PolicyDecide() error = %v", err)
	}
	subject := body["subject"].(map[string]any)
	resource := body["resource"].(map[string]any)
	if subject["id"] != "123e4567-e89b-12d3-a456-426614174000" || resource["id"] != "gpt-4o" {
		t.Errorf("request = %#v", body)
	}
	if decision.Decision != "allow" || decision.Reason != "allowed" {
		t.Errorf("decision = %#v", decision)
	}
}
