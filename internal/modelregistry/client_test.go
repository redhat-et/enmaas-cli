package modelregistry

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func definition() Definition {
	return Definition{ID: "org/qwen:mini", Model: "Qwen/Qwen3", Endpoint: "http://10.0.0.4:8000", Context: 32768, Output: 8192, Credential: "qwen", InputUSDPerMillion: 0, OutputUSDPerMillion: 1.5}
}
func TestRequests(t *testing.T) {
	d := definition()
	for _, method := range []string{"GET", "POST", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				path := "/api/v1/models"
				if method == "DELETE" {
					path += "/" + url.PathEscape(d.ID)
				}
				if r.Method != method || r.URL.EscapedPath() != path || r.URL.RawQuery != "" {
					t.Errorf("request %s %s", r.Method, r.URL)
				}
				if r.Header.Get("Authorization") != "Bearer operator-secret" || r.Header.Get("Accept") != "application/json" {
					t.Error("missing headers")
				}
				switch method {
				case "GET":
					json.NewEncoder(w).Encode(Catalog{Models: []Definition{d}})
				case "POST":
					var body Definition
					if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil || body != d {
						t.Error("incorrect body")
					}
					json.NewEncoder(w).Encode(Registration{Status: "registered", Model: d})
				case "DELETE":
					json.NewEncoder(w).Encode(Removal{Status: "removed", ID: d.ID})
				}
			}))
			defer server.Close()
			c := New(server.URL, "operator-secret", time.Second, registryTestPool(server))
			var err error
			switch method {
			case "GET":
				var got Catalog
				got, err = c.Models(context.Background())
				if len(got.Models) != 1 {
					t.Error("catalog missing")
				}
			case "POST":
				_, err = c.Register(context.Background(), d)
			case "DELETE":
				_, err = c.Unregister(context.Background(), d.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
}
func TestUnsafeResponses(t *testing.T) {
	for _, method := range []string{"GET", "POST", "DELETE"} {
		for _, body := range []string{`{}`, `null`, `{"status":"removed","id":"other"}`, `{"models":null}`, `{"models":[] ,"secret":"operator-secret"}`, `not json operator-secret`} {
			t.Run(method+body, func(t *testing.T) {
				s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
				defer s.Close()
				c := New(s.URL, "operator-secret", time.Second, registryTestPool(s))
				var err error
				switch method {
				case "GET":
					_, err = c.Models(context.Background())
				case "POST":
					_, err = c.Register(context.Background(), definition())
				case "DELETE":
					_, err = c.Unregister(context.Background(), definition().ID)
				}
				if err == nil || strings.Contains(err.Error(), "operator-secret") {
					t.Fatalf("unsafe error: %v", err)
				}
				if method != "GET" && !strings.Contains(err.Error(), "unconfirmed") {
					t.Fatalf("missing reconciliation: %v", err)
				}
			})
		}
	}
}
func TestStatusesAndRedirects(t *testing.T) {
	for _, status := range []int{204, 301, 307, 400, 401, 403, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "/stolen?operator-secret")
				w.WriteHeader(status)
				fmt.Fprint(w, "operator-secret")
			}))
			defer s.Close()
			_, err := New(s.URL, "operator-secret", time.Second, registryTestPool(s)).Register(context.Background(), definition())
			if err == nil || strings.Contains(err.Error(), "operator-secret") || calls != 1 {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
		})
	}
}
func TestValidation(t *testing.T) {
	for _, server := range []string{"http://127.0.0.1:18088", "http://localhost:18088", "http://[::1]:18088", "http://10.0.0.1:18088", "https://user:secret@example.com", "https://example.com/path", "https://example.com?", "https://example.com#", "https://example.com:0"} {
		if ValidateServer(server) == nil {
			t.Errorf("accepted server %s", server)
		}
	}
	for _, server := range []string{"https://127.0.0.1:18088", "https://registry.example.com"} {
		if err := ValidateServer(server); err != nil {
			t.Error(err)
		}
	}
	for _, change := range []func(*Definition){func(d *Definition) { d.ID = "../x" }, func(d *Definition) { d.Context = 262145 }, func(d *Definition) { d.Output = d.Context }, func(d *Definition) { d.Output = 0 }, func(d *Definition) { d.Credential = "/tmp/key" }, func(d *Definition) { d.Model = "" }, func(d *Definition) { d.Endpoint = "http://user:secret@10.0.0.1" }, func(d *Definition) { d.Endpoint = "http://10.0.0.1/v1" }, func(d *Definition) { d.InputUSDPerMillion = -1 }} {
		d := definition()
		change(&d)
		if d.Validate() == nil {
			t.Errorf("accepted invalid definition: %+v", d)
		}
	}
}

func TestStrictDefinitionsAndIdentity(t *testing.T) {
	d := definition()
	encoded, _ := json.Marshal(d)
	for _, body := range []string{
		`{"models":[` + strings.Replace(string(encoded), `"input_usd_per_million":0,`, "", 1) + `]}`,
		`{"models":[` + strings.Replace(string(encoded), `"credential":"qwen"`, `"credential":"qwen","secret":"hidden"`, 1) + `]}`,
		`{"models":[],"models":[]}`,
		`{"models":[` + string(encoded) + `,` + string(encoded) + `]}`,
		`{"models":[` + strings.Replace(string(encoded), `Qwen/Qwen3`, `operator-\u0073ecret`, 1) + `]}`,
	} {
		t.Run(body, func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer s.Close()
			if _, err := New(s.URL, "operator-secret", time.Second, registryTestPool(s)).Models(context.Background()); err == nil {
				t.Fatal("accepted unsafe catalog")
			}
		})
	}
	for _, mutate := range []func(*Definition){func(d *Definition) { d.ID = "other" }, func(d *Definition) { d.Output++ }, func(d *Definition) { d.InputUSDPerMillion++ }} {
		changed := d
		mutate(&changed)
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(Registration{Status: "registered", Model: changed})
		}))
		_, err := New(s.URL, "operator-secret", time.Second, registryTestPool(s)).Register(context.Background(), d)
		s.Close()
		if err == nil {
			t.Error("accepted changed registration")
		}
	}
}
func TestLocalFailuresDoNotRequest(t *testing.T) {
	calls := 0
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer s.Close()
	c := New(s.URL, "", time.Second, registryTestPool(s))
	if _, err := c.Models(context.Background()); err == nil {
		t.Error("accepted absent token")
	}
	d := definition()
	d.Endpoint = "http://secret@example.com"
	if _, err := New(s.URL, "operator-secret", time.Second, registryTestPool(s)).Register(context.Background(), d); err == nil {
		t.Error("accepted bad input")
	}
	if calls != 0 {
		t.Error("unexpected request")
	}
}

func TestPrivateCATrustAndCancellation(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"models":[]}`) }))
	defer s.Close()
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	if _, err := New(s.URL, "operator-secret", time.Second, pool).Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s.URL, "operator-secret", time.Second, nil).Models(context.Background()); err == nil {
		t.Error("accepted untrusted certificate")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(s.URL, "operator-secret", time.Second, pool).Register(ctx, definition()); err == nil || !strings.Contains(err.Error(), "unconfirmed") {
		t.Error("missing cancellation reconciliation")
	}
}
func TestResponseLimit(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, strings.Repeat("x", (1<<20)+1)) }))
	defer s.Close()
	if _, err := New(s.URL, "operator-secret", time.Second, registryTestPool(s)).Models(context.Background()); err == nil {
		t.Fatal("accepted oversized response")
	}
}

func TestUpstreamModelUsesIDContract(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		valid       bool
	}{
		{"qualified", "Qwen/Qwen3:mini-v1.0", true},
		{"maximum length", "a" + strings.Repeat("b", 199), true},
		{"too long", "a" + strings.Repeat("b", 200), false},
		{"spaces", "Qwen model", false},
		{"unicode", "Qwen/模型", false},
		{"leading separator", "/Qwen", false},
		{"query separator", "Qwen?model", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := definition()
			d.Model = tc.model
			err := d.Validate()
			if (err == nil) != tc.valid {
				t.Fatalf("validation valid=%v, want %v", err == nil, tc.valid)
			}
			if err != nil && !strings.Contains(err.Error(), "--upstream-model") {
				t.Fatalf("missing flag context: %v", err)
			}
		})
	}
}

func TestCredentialAliasServerContract(t *testing.T) {
	for _, tc := range []struct {
		name, alias string
		valid       bool
	}{
		{"configured", "qwen", true}, {"lowercase separators", "qwen_3-mini", true}, {"maximum length", "q" + strings.Repeat("a", 31), true},
		{"uppercase", "Qwen", false}, {"uppercase interior", "qWen", false}, {"numeric prefix", "3qwen", false}, {"underscore prefix", "_qwen", false}, {"too long", "q" + strings.Repeat("a", 32), false}, {"path", "/tmp/qwen", false}, {"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := definition()
			d.Credential = tc.alias
			err := d.Validate()
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, want %v", err == nil, tc.valid)
			}
			if err != nil && !strings.Contains(err.Error(), "--credential") {
				t.Fatalf("missing credential context: %v", err)
			}
		})
	}
}

func TestPricingServerContract(t *testing.T) {
	for _, field := range []string{"input", "output"} {
		for _, tc := range []struct {
			name  string
			rate  float64
			valid bool
		}{
			{"zero", 0, true}, {"four places", 1.2345, true}, {"minimum positive", 0.0001, true}, {"decimal float", 0.1, true}, {"float multiplication artifact", 0.0003, true}, {"maximum", 999999.9999, true},
			{"above maximum", 1000000, false}, {"maximum extra digit", 999999.99991, false}, {"five places", 1.23456, false}, {"tiny", 0.00001, false}, {"negative", -0.0001, false}, {"nan", math.NaN(), false}, {"infinity", math.Inf(1), false},
		} {
			t.Run(field+"/"+tc.name, func(t *testing.T) {
				d := definition()
				if field == "input" {
					d.InputUSDPerMillion = tc.rate
				} else {
					d.OutputUSDPerMillion = tc.rate
				}
				err := d.Validate()
				if (err == nil) != tc.valid {
					t.Fatalf("valid=%v, want %v", err == nil, tc.valid)
				}
			})
		}
	}
}

func registryTestPool(server *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	return pool
}

func TestPlaintextLoopbackRejectedBeforeSendingOperatorBearer(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"models":[]}`)
	}))
	defer s.Close()
	c := New(s.URL, "synthetic-operator-secret", time.Second, nil)
	for _, action := range []string{"list", "register", "remove"} {
		var err error
		switch action {
		case "list":
			_, err = c.Models(context.Background())
		case "register":
			_, err = c.Register(context.Background(), definition())
		case "remove":
			_, err = c.Unregister(context.Background(), definition().ID)
		}
		if err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Errorf("%s: expected HTTPS validation before request, got %v", action, err)
		}
	}
	if calls != 0 {
		t.Fatalf("plaintext listener received %d privileged requests", calls)
	}
}
