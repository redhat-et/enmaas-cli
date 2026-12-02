package praxis_test

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/praxis"
)

const recipientKey = "synthetic-praxis-recipient-key"
const catalogFixture = `{"object":"list","data":[{"id":"fixture","object":"model","created":0,"owned_by":"praxis"}]}`

func newCatalogClient(t *testing.T, key string, handler http.HandlerFunc) (*praxis.Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	return praxis.New(server.URL, key, 5*time.Second, pool), server
}

func TestModelsContract(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		want int
	}{
		{"populated", catalogFixture, 1},
		{"empty", `{"object":"list","data":[]}`, 0},
		{"body exactly at limit", catalogFixture + strings.Repeat(" ", (1<<20)-len(catalogFixture)), 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			client, _ := newCatalogClient(t, recipientKey, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/models" ||
					err != nil || len(body) != 0 || r.Header.Get("Accept") != "application/json" {
					t.Error("unexpected catalog request")
				}
				if auth := r.Header.Values("Authorization"); len(auth) != 1 || auth[0] != "Bearer "+recipientKey {
					t.Error("unexpected gateway authentication")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tt.body)
			})
			catalog, err := client.Models(context.Background())
			if err != nil || catalog.Object != "list" || catalog.Data == nil || len(catalog.Data) != tt.want || calls.Load() != 1 {
				t.Fatal("catalog request or decoded envelope did not match the expected contract")
			}
			if tt.want == 1 {
				model := catalog.Data[0]
				if model.ID != "fixture" || model.OwnedBy != "praxis" || model.Object != "model" || model.Created == nil || *model.Created != 0 {
					t.Fatal("model did not preserve the expected fields and explicit zero")
				}
			}
		})
	}
}

func TestModelsNumericCredentialEcho(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		created   int64
		rejected  bool
	}{
		{"exact numeric echo", "7142046329", 7142046329, true},
		{"exact zero echo", "0", 0, true},
		{"numeric key with different created", "71", 7142046329, false},
		{"nonmatching zero", "7142046329", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newCatalogClient(t, tc.key, func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"object":"list","data":[{"id":"fixture","owned_by":"praxis","created":%d}]}`, tc.created)
			})
			catalog, err := client.Models(context.Background())
			if tc.rejected {
				if err == nil || err.Error() != "gateway catalog: HTTP 200: unsafe model entry" || catalog.Data != nil {
					t.Fatal("exact numeric echo was not rejected with an empty result")
				}
				return
			}
			if err != nil || len(catalog.Data) != 1 || catalog.Data[0].Created == nil || *catalog.Data[0].Created != tc.created {
				t.Fatal("legitimate created value was not preserved")
			}
		})
	}
}

func TestModelsRejectsUnsafeResponses(t *testing.T) {
	const untrusted = "untrusted-upstream-diagnostic"
	for _, tt := range []struct {
		name, body, want string
		status           int
		truncate         bool
	}{
		{name: "denied authentication", status: 401, body: untrusted + recipientKey, want: "HTTP 401"},
		{name: "denied authorization", status: 403, body: untrusted + recipientKey, want: "HTTP 403"},
		{name: "missing route", status: 404, body: untrusted + recipientKey, want: "HTTP 404"},
		{name: "backend failure", status: 503, body: untrusted + recipientKey, want: "HTTP 503"},
		{name: "requires exact 200", status: 201, body: catalogFixture, want: "HTTP 201"},
		{name: "empty body", status: 200, want: "invalid OpenAI model list"},
		{name: "HTML", status: 200, body: "<html>" + untrusted + recipientKey, want: "invalid OpenAI model list"},
		{name: "malformed JSON", status: 200, body: `{"object":` + recipientKey, want: "invalid OpenAI model list"},
		{name: "invalid UTF-8", status: 200, body: `{"object":"list","data":[{"id":"` + "\xff" + `"}]}`, want: "invalid OpenAI model list"},
		{name: "wrong discriminator", status: 200, body: `{"object":"` + recipientKey + `","data":[]}`, want: "invalid OpenAI model list"},
		{name: "missing data", status: 200, body: `{"object":"list"}`, want: "invalid OpenAI model list"},
		{name: "null data", status: 200, body: `{"object":"list","data":null}`, want: "invalid OpenAI model list"},
		{name: "wrong field type", status: 200, body: `{"object":"list","data":[{"id":42}]}`, want: "invalid OpenAI model list"},
		{name: "blank ID", status: 200, body: `{"object":"list","data":[{"id":"  "}]}`, want: "invalid model entry"},
		{name: "wrong entry discriminator", status: 200, body: `{"object":"list","data":[{"id":"fixture","object":"unexpected"}]}`, want: "invalid model entry"},
		{name: "echoed ID", status: 200, body: `{"object":"list","data":[{"id":"escaped-\u0073ynthetic-praxis-recipient-key"}]}`, want: "unsafe model entry"},
		{name: "echoed owner", status: 200, body: `{"object":"list","data":[{"id":"fixture","owned_by":"` + recipientKey + `"}]}`, want: "unsafe model entry"},
		{name: "escape in ID", status: 200, body: `{"object":"list","data":[{"id":"fixture\u001b[2J"}]}`, want: "unsafe model entry"},
		{name: "newline in owner", status: 200, body: `{"object":"list","data":[{"id":"fixture","owned_by":"praxis\nmodel"}]}`, want: "unsafe model entry"},
		{name: "format control in owner", status: 200, body: `{"object":"list","data":[{"id":"fixture","owned_by":"praxis\u202e"}]}`, want: "unsafe model entry"},
		{name: "size limit on 200", status: 200, body: catalogFixture + strings.Repeat(" ", 1<<20), want: "exceeds the size limit"},
		{name: "status on oversized denial", status: 403, body: strings.Repeat("x", (1<<20)+1), want: "HTTP 403"},
		{name: "truncated HTTP 200", status: 200, body: catalogFixture, truncate: true, want: "read response"},
		{name: "status on truncated denial", status: 503, body: untrusted, truncate: true, want: "HTTP 503"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := newCatalogClient(t, recipientKey, func(w http.ResponseWriter, _ *http.Request) {
				if tt.truncate {
					w.Header().Set("Content-Length", fmt.Sprint(len(tt.body)+8))
				}
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			})
			result, err := client.Models(context.Background())
			if result.Data != nil || result.Object != "" || err == nil {
				t.Fatal("invalid response did not fail without returning a catalog")
			}
			diagnostic := err.Error()
			if strings.Contains(diagnostic, untrusted) || strings.Contains(diagnostic, recipientKey) {
				t.Fatal("diagnostic leaked response content or a key")
			}
			if !strings.Contains(diagnostic, tt.want) || !strings.Contains(diagnostic, fmt.Sprintf("HTTP %d", tt.status)) {
				t.Fatalf("expected %q and original HTTP status in a safe diagnostic, got %q", tt.want, diagnostic)
			}
		})
	}
}

func TestModelsNeverFollowsRedirects(t *testing.T) {
	const locationMarker = "hidden-location"
	var destinationCalls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destinationCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	tlsDestination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destinationCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsDestination.Close()

	for _, tt := range []struct {
		name, target string
		status       int
	}{
		{"same origin", "/" + locationMarker, 302},
		{"cross origin and downgrade", destination.URL + "/" + locationMarker, 307},
		{"cross origin via HTTPS", tlsDestination.URL + "/" + locationMarker, 308},
		{"malformed location", "/%" + locationMarker, 302},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			client, _ := newCatalogClient(t, recipientKey, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", tt.target+"?key="+recipientKey)
				w.WriteHeader(tt.status)
				fmt.Fprint(w, "hidden redirect body")
			})
			_, err := client.Models(context.Background())
			if err == nil || calls.Load() != 1 || destinationCalls.Load() != 0 {
				t.Fatal("redirect was not refused at the original response")
			}
			diagnostic := err.Error()
			if strings.Contains(diagnostic, recipientKey) || strings.Contains(diagnostic, locationMarker) ||
				strings.Contains(diagnostic, "hidden redirect body") {
				t.Fatal("redirect diagnostic leaked response or destination")
			}
			if !strings.Contains(diagnostic, fmt.Sprintf("HTTP %d: redirect refused", tt.status)) {
				t.Fatal("redirect diagnostic lost the original status")
			}
		})
	}
}
