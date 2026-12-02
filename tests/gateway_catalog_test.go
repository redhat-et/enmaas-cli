//go:build compiled || functional

package tests

import (
	"bytes"
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testGatewayCatalog(t *testing.T, binary string) {
	const recipient = "synthetic-compiled-gateway-recipient"
	const rejected = "synthetic-compiled-gateway-rejected"
	const numericRecipient = "7142046329"
	const untrusted = "untrusted-body-marker"
	var requests, denied, numericResponses atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/models" || r.ProtoMajor != 2 {
			t.Error("compiled CLI did not use the expected HTTP/2 catalog route")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer " + recipient:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"fixture","object":"model","created":0,"owned_by":"praxis"}]}`)
		case "Bearer " + rejected:
			denied.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, untrusted+rejected)
		case "Bearer " + numericRecipient:
			numericResponses.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"object":"list","data":[{"id":"safe-first-entry","created":0},`+
				`{"id":"fixture","created":`+numericRecipient+`}]}`)
		default:
			t.Error("compiled CLI did not use the explicit key file")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	caFile := writePodmanTempFile(t, "gateway-ca.pem", string(certificate))
	for _, tc := range []struct {
		name, key, failure string
	}{
		{"advertised catalog", recipient, ""},
		{"sanitized authentication denial", rejected, "HTTP 401"},
		{"numeric echo rejects whole catalog", numericRecipient, "HTTP 200: unsafe model entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, binary, "models", "gateway", "--server", server.URL,
				"--ca-file", caFile, "--key-file", writeKeyCredentialFile(t, tc.key), "--json")
			command.Env = append(podmanChildEnv(map[string]string{"ENMAAS_TOKEN": "synthetic-ambient-partner-token"}), "GODEBUG=")
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			err := command.Run()
			for _, marker := range []string{recipient, rejected, numericRecipient, untrusted} {
				if strings.Contains(stdout.String()+stderr.String(), marker) {
					t.Fatal("compiled command exposed a credential or untrusted diagnostic")
				}
			}
			if tc.failure == "" {
				if err != nil || stderr.Len() != 0 || !strings.Contains(stdout.String(), `"id": "fixture"`) ||
					!strings.Contains(stdout.String(), `"created": 0`) {
					t.Fatal("compiled command did not produce the expected typed catalog")
				}
				return
			}
			if err == nil || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.failure) {
				t.Fatal("compiled command did not safely reject the request without partial output")
			}
		})
	}
	if requests.Load() != 3 || denied.Load() != 1 || numericResponses.Load() != 1 {
		t.Fatal("expected exactly one request for each HTTP/2 catalog scenario")
	}
}
