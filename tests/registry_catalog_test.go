//go:build compiled || functional

package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/modelregistry"
)

// This offline lifecycle is also used by upgrade regression against ENMAAS_BIN.
func testRegistryLifecycle(t *testing.T, binary string) {
	const token = "synthetic-registry-operator-token"
	var calls atomic.Int32
	d := modelregistry.Definition{ID: "org/qwen:mini", Model: "Qwen/Qwen3", Endpoint: "http://10.0.0.4:8000", Context: 32768, Output: 8192, Credential: "qwen"}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.RawQuery != "" {
			t.Error("wrong authentication or query")
			w.WriteHeader(400)
			return
		}
		switch r.Method {
		case "POST":
			var body modelregistry.Definition
			if r.URL.EscapedPath() != "/api/v1/models" || json.NewDecoder(r.Body).Decode(&body) != nil || body != d {
				t.Error("wrong definition")
			}
			json.NewEncoder(w).Encode(modelregistry.Registration{Status: "registered", Model: d})
		case "GET":
			if r.URL.Path != "/api/v1/models" {
				t.Error("wrong catalog route")
			}
			json.NewEncoder(w).Encode(modelregistry.Catalog{Models: []modelregistry.Definition{d}})
		case "DELETE":
			if r.URL.EscapedPath() != "/api/v1/models/org%2Fqwen:mini" {
				t.Error("wrong escaped route")
			}
			fmt.Fprint(w, `{"status":"removed","id":"wrong","error":"`+token+`"}`)
		default:
			t.Error("wrong method")
		}
	}))
	defer s.Close()
	caFile := writePodmanTempFile(t, "registry.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
	for _, action := range []string{"register", "registered", "unregister"} {
		t.Run(action, func(t *testing.T) {
			args := []string{"--server", s.URL, "--ca-file", caFile, "--json", "models", action}
			if action != "registered" {
				args = append(args, d.ID)
			}
			if action == "register" {
				args = append(args, "--upstream-model", d.Model, "--endpoint", d.Endpoint, "--credential", d.Credential, "--input-usd-per-million", "0", "--output-usd-per-million", "0")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Env = podmanChildEnv(map[string]string{"ENMAAS_TOKEN": token})
			var out, errout bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &errout
			err := cmd.Run()
			if strings.Contains(out.String()+errout.String(), token) {
				t.Fatal("exposed operator token")
			}
			if action == "unregister" {
				if err == nil || out.Len() != 0 || !strings.Contains(errout.String(), "unconfirmed") {
					t.Fatal("unsafe mutation receipt accepted")
				}
			} else if err != nil || errout.Len() != 0 || !json.Valid(out.Bytes()) {
				t.Fatal("missing valid registry output")
			}
		})
	}
	if calls.Load() != 3 {
		t.Fatal("expected exactly three requests")
	}
}
