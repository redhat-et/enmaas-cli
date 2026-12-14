package cli_test

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rcook/enmaas-cli/internal/cli"
	"github.com/rcook/enmaas-cli/internal/modelregistry"
)

func registryFlags() []string {
	return []string{"--upstream-model", "Qwen/Qwen3", "--endpoint", "http://10.0.0.4:8000", "--credential", "qwen", "--input-usd-per-million", "0", "--output-usd-per-million", "1.5"}
}
func TestRegistryCommands(t *testing.T) {
	t.Setenv("ENMAAS_TOKEN", "operator-secret")
	for _, action := range []string{"register", "registered", "unregister"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Header.Get("Authorization") != "Bearer operator-secret" {
					t.Error("missing auth")
				}
				switch action {
				case "register":
					var d modelregistry.Definition
					json.NewDecoder(r.Body).Decode(&d)
					if d.Context != 32768 || d.Output != 8192 {
						t.Error("wrong defaults")
					}
					json.NewEncoder(w).Encode(modelregistry.Registration{Status: "registered", Model: d})
				case "registered":
					fmt.Fprint(w, `{"models":[]}`)
				case "unregister":
					fmt.Fprint(w, `{"status":"removed","id":"org/qwen:mini"}`)
				}
			}))
			defer s.Close()
			var out, errout bytes.Buffer
			c := cli.NewRootCommand(&out, &errout)
			args := []string{"--server", s.URL, "--ca-file", registryTestCAFile(t, s), "--json", "models", action}
			if action != "registered" {
				args = append(args, "org/qwen:mini")
			}
			if action == "register" {
				args = append(args, registryFlags()...)
			}
			c.SetArgs(args)
			if err := c.Execute(); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || !json.Valid(out.Bytes()) || errout.Len() != 0 {
				t.Fatal("missing valid receipt")
			}
		})
	}
}
func TestRegistryMissingFlags(t *testing.T) {
	t.Setenv("ENMAAS_TOKEN", "operator-secret")
	flags := registryFlags()
	for i := 0; i < len(flags); i += 2 {
		t.Run(flags[i], func(t *testing.T) {
			calls := 0
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
			defer s.Close()
			var out bytes.Buffer
			c := cli.NewRootCommand(&out, &out)
			args := []string{"--server", s.URL, "--ca-file", registryTestCAFile(t, s), "models", "register", "fixture"}
			args = append(args, flags[:i]...)
			args = append(args, flags[i+2:]...)
			c.SetArgs(args)
			if err := c.Execute(); err == nil || !strings.Contains(err.Error(), flags[i]) {
				t.Errorf("expected missing flag %s: %v", flags[i], err)
			}
			if calls != 0 || out.Len() != 0 {
				t.Error("unexpected request or output")
			}
		})
	}
}
func TestRegistryCommandFailures(t *testing.T) {
	for _, action := range []string{"register", "registered", "unregister"} {
		for _, body := range []string{`{}`, `{"error":"operator-secret payload-marker"}`} {
			t.Run(action+body, func(t *testing.T) {
				s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
				defer s.Close()
				var out bytes.Buffer
				c := cli.NewRootCommand(&out, &out)
				args := []string{"--server", s.URL, "--ca-file", registryTestCAFile(t, s), "--token", "operator-secret", "--json", "models", action}
				if action != "registered" {
					args = append(args, "fixture")
				}
				if action == "register" {
					args = append(args, registryFlags()...)
				}
				c.SetArgs(args)
				err := c.Execute()
				if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "operator-secret") || strings.Contains(err.Error(), "payload-marker") {
					t.Fatalf("unsafe failure: %v", err)
				}
			})
		}
	}
}

func TestRegistryValidationBeforeRequests(t *testing.T) {
	t.Setenv("ENMAAS_TOKEN", "")
	calls := 0
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer s.Close()
	cases := [][]string{{"models", "registered"}, {"models", "registered", "extra"}, {"models", "unregister"}, {"models", "unregister", "../bad"}, {"models", "register"}, {"models", "register", "fixture", "extra"}}
	for _, args := range cases {
		var out bytes.Buffer
		c := cli.NewRootCommand(&out, &out)
		c.SetArgs(append([]string{"--server", s.URL}, args...))
		if err := c.Execute(); err == nil || out.Len() != 0 {
			t.Errorf("accepted %v", args)
		}
	}
	for _, extra := range [][]string{{"--credential", "Qwen"}, {"--credential", "3qwen"}, {"--credential", strings.Repeat("q", 33)}, {"--input-usd-per-million", "1000000"}, {"--output-usd-per-million", "0.00001"}, {"--upstream-model", "Qwen model"}, {"--upstream-model", strings.Repeat("a", 201)}, {"--context", "8192"}, {"--output", "0"}, {"--context", "262145"}, {"--endpoint", "http://user:private@10.0.0.1"}, {"--credential", "/tmp/secret"}, {"--input-usd-per-million", "NaN"}} {
		var out bytes.Buffer
		c := cli.NewRootCommand(&out, &out)
		args := append([]string{"--server", s.URL, "--ca-file", registryTestCAFile(t, s), "--token", "operator-secret", "models", "register", "fixture"}, registryFlags()...)
		c.SetArgs(append(args, extra...))
		if err := c.Execute(); err == nil || out.Len() != 0 {
			t.Error("accepted invalid register flags")
		}
	}
	if calls != 0 {
		t.Fatal("validation made requests")
	}
}

func registryTestCAFile(t *testing.T, server *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "registry.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(path, cert, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
