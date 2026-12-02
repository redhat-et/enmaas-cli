//go:build functional

package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFunctionalOfflineTargetBinding(t *testing.T) {
	const dashboard = "https://dashboard.example.test"
	const route = `{"spec":{"host":"dashboard.example.test","tls":{"termination":"edge"}},"status":{"ingress":[{"host":"dashboard.example.test","conditions":[{"type":"Admitted","status":"True"}]}]}}`
	for _, tc := range []struct {
		name, server, namespace, approved, override, route, service string
		calls                                                       int
	}{
		{"valid", functionalAPIServer, functionalNamespace, dashboard, dashboard, route, "maas-api", 3},
		{"cluster", "https://wrong.example.test", functionalNamespace, dashboard, "", route, "maas-api", 1},
		{"namespace", functionalAPIServer, "wrong", dashboard, "", route, "maas-api", 0},
		{"destination", functionalAPIServer, functionalNamespace, "https://wrong.example.test", "", route, "maas-api", 2},
		{"override", functionalAPIServer, functionalNamespace, dashboard, "https://wrong.example.test", route, "maas-api", 0},
		{"not admitted", functionalAPIServer, functionalNamespace, dashboard, "", strings.Replace(route, "True", "False", 1), "maas-api", 2},
		{"service", functionalAPIServer, functionalNamespace, dashboard, "", route, "wrong", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls [][]string
			oc := func(args ...string) ([]byte, error) {
				calls = append(calls, args)
				switch len(calls) {
				case 1:
					if args[0] != "--context=approved" || args[1] != "config" {
						t.Fatal("context lookup was not pinned")
					}
					return []byte(tc.server), nil
				case 2, 3:
					if !reflect.DeepEqual(args[:3], []string{"--context=approved", "--server=" + functionalAPIServer, "--namespace=" + functionalNamespace}) ||
						args[3] != "get" || (args[4] != "route" && args[4] != "service") {
						t.Fatal("preflight performed an unpinned or unexpected operation")
					}
					if len(calls) == 2 {
						return []byte(tc.route), nil
					}
					return []byte(tc.service), nil
				default:
					t.Fatal("preflight attempted an unexpected operation")
					return nil, nil
				}
			}
			bound, err := bindFunctionalTarget(oc, "approved", tc.namespace, tc.approved, tc.override)
			if (err == nil) != (tc.name == "valid") || (bound != nil) != (tc.name == "valid") || len(calls) != tc.calls {
				t.Fatalf("binding did not fail closed at the expected step, calls=%d error=%v", len(calls), err)
			}
		})
	}
}

func writeFunctionalFixture(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cli-fixture")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+source), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFunctionalOfflineCredentials(t *testing.T) {
	const marker = "synthetic-service-credential"
	t.Setenv("ENMAAS_TOKEN", "ambient-token")
	t.Setenv("ENMAAS_USERNAME", "ambient-identity")
	t.Setenv("ENMAAS_TIMEOUT", "12s")
	path := writeFunctionalFixture(t, `
[ "$1" = --json ] && [ "$#" -eq 2 ] || exit 10
[ -z "${ENMAAS_USERNAME:-}" ] && [ "$ENMAAS_TIMEOUT" = 12s ] || exit 11
case "$2" in
  public) [ -z "${ENMAAS_TOKEN:-}" ] || exit 12 ;;
  *) [ "$ENMAAS_TOKEN" = synthetic-service-credential ] || exit 13 ;;
esac
case "$2" in
  failed) printf '%s' "$ENMAAS_TOKEN"; printf '%s' unrelated-cookie >&2; exit 7 ;;
  malformed) printf '%s' "$ENMAAS_TOKEN"; exit 0 ;;
  timeout) exec /bin/sleep 5 ;;
esac
printf '%s' '{"ok":true}'
printf '%s' "$ENMAAS_TOKEN" >&2
`)
	for _, scenario := range []string{"public", "credential", "failed", "malformed", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			token := marker
			if scenario == "public" {
				token = ""
			}
			timeout := 5 * time.Second
			if scenario == "timeout" {
				timeout = 100 * time.Millisecond
			}
			value, err := newFunctionalCLI(path, timeout)(scenario, token, scenario)
			want := map[string]string{"failed": "status 7", "malformed": "expected a JSON object", "timeout": "timed out"}[scenario]
			if want == "" {
				if err != nil || value["ok"] != true {
					t.Fatal("fixture did not receive the intended scoped authentication")
				}
			} else if value != nil || err == nil || !strings.Contains(err.Error(), want) ||
				strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), "unrelated-cookie") {
				t.Fatal("failed invocation did not produce a sanitized diagnostic")
			}
		})
	}
	for _, args := range [][]string{{"--token", marker}, {"--key=" + marker}} {
		_, err := newFunctionalCLI("/nonexistent/cli", time.Second)("offline", "", args...)
		if err == nil || !strings.Contains(err.Error(), "credential arguments are forbidden") || strings.Contains(err.Error(), marker) {
			t.Fatal("raw credential arguments were not safely rejected before execution")
		}
	}

}

func TestFunctionalOfflineHealthContract(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		passes bool
	}{
		{"verified empty status passes", `{"status":""}`, true},
		{"unexpected ok status fails", `{"status":"ok"}`, false},
		{"missing status field fails", `{}`, false},
		{"non-string status fails", `{"status":7}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFunctionalFixture(t, "printf '%s' '"+tc.body+"'")
			run := newFunctionalCLI(path, 5*time.Second)
			err := functionalHealth(run, "https://dashboard.example.test")
			if tc.passes && err != nil {
				t.Fatalf("verified health contract rejected: %v", err)
			}
			if !tc.passes && (err == nil || !strings.Contains(err.Error(), "verified metering health contract")) {
				t.Fatalf("unexpected health response accepted: %v", err)
			}
		})
	}

	// The failure diagnostic must not disclose the server-controlled status
	// value: a sensitive marker returned as the status never reaches the
	// error message.
	const marker = "synthetic-health-marker"
	path := writeFunctionalFixture(t, "printf '%s' '{\"status\":\""+marker+"\"}'")
	err := functionalHealth(newFunctionalCLI(path, 5*time.Second), "https://dashboard.example.test")
	if err == nil {
		t.Fatal("unexpected health response accepted")
	}
	if !strings.Contains(err.Error(), "non-empty status") {
		t.Fatalf("diagnostic lost the failure shape: %v", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatal("health diagnostic disclosed the server-controlled status value")
	}
}

func TestFunctionalOfflineReadOnly(t *testing.T) {
	t.Setenv("ENMAAS_FUNCTIONAL_USAGE_USER", "2ea3afa7-307e-4091-8590-456aee9e904d")
	t.Setenv("PATH", t.TempDir()) // a regression must never reach a real oc binary
	path := writeFunctionalFixture(t, `
case "$4/$5" in
  health/|ready/) [ -z "${ENMAAS_TOKEN:-}" ] || exit 10; printf '%s' '{"status":""}' ;;
  models/list) [ "$ENMAAS_TOKEN" = catalog ] || exit 11; /bin/cat contracts/model-catalog.json ;;
  usage/report) [ "$ENMAAS_TOKEN" = usage ] || exit 12; /bin/cat contracts/usage-report.json ;;
  *) exit 13 ;;
esac
`)
	var calls int
	oc := func(args ...string) ([]byte, error) {
		calls++
		if len(args) != 5 || args[0] != "get" || args[1] != "secret" || args[2] != "metering-partner-api" {
			t.Fatal("read-only scenarios attempted setup, rollout, or unexpected credential access")
		}
		switch args[4] {
		case "jsonpath={.data.model-catalog}":
			return []byte("Y2F0YWxvZw=="), nil
		case "jsonpath={.data.usage-report}":
			return []byte("dXNhZ2U="), nil
		default:
			t.Fatal("unexpected service credential")
			return nil, nil
		}
	}
	runFunctionalScenarios(t, path, "https://dashboard.example.test", oc, "offline-only", false)
	if calls != 2 {
		t.Fatalf("expected exactly two scoped credential reads, got %d", calls)
	}
}

func TestFunctionalOfflineForward(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for _, tc := range []struct{ name, script string }{
		{"collision", "printf 'address already in use: %s\\n' " + listener.Addr().String() + " >&2; exit 1"},
		{"failed startup", "exit 1"},
		{"foreign announcement", "printf 'Forwarding from 0.0.0.0:12345 -> 8080\\n'; exec /bin/sleep 5"},
		{"own announcement", "printf 'Forwarding from 127.0.0.1:12345 -> 8080\\n'; exec /bin/sleep 5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			command := exec.CommandContext(ctx, "/bin/sh", "-c", tc.script)
			timeout := 3 * time.Second
			if tc.name == "foreign announcement" {
				timeout = 100 * time.Millisecond
			}
			forward, err := startFunctionalForward(command, cancel, timeout)
			if tc.name != "own announcement" {
				if err == nil || forward != nil || command.ProcessState == nil {
					t.Fatal("unverified forward was accepted or was not reaped")
				}
				return
			}
			if err != nil || forward.server != "http://127.0.0.1:12345" {
				t.Fatal("the subprocess announcement did not determine the target")
			}
			forward.stop()
			if forward.running() || command.ProcessState == nil {
				t.Fatal("forward was not reaped")
			}
			if _, err := forward.run(nil, "offline command", ""); err == nil {
				t.Fatal("a stopped forward was accepted")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	if forward, err := startFunctionalForward(exec.CommandContext(ctx, "/nonexistent/oc"), cancel, time.Second); forward != nil || err == nil {
		t.Fatal("a missing oc binary was accepted")
	}
}

func TestFunctionalOfflineLifecycle(t *testing.T) {
	for _, failure := range []string{"success", "incomplete creation", "excess lifetime", "active validation", "quota", "listing", "retrieval", "revoke",
		"revocation mismatch", "post-revoke validation", "contradictory validation", "readback", "ambiguous creation", "foreign owner"} {
		t.Run(failure, func(t *testing.T) {
			const name = "functional-cli-synthetic-run"
			const key = "synthetic-lifecycle-secret"
			var revoked, injected bool
			var revocations int
			metadata := func() map[string]any {
				status := "active"
				if revoked {
					status = "revoked"
				}
				return map[string]any{"id": "fixture-id", "name": name, "username": functionalKeyOwner, "status": status}
			}
			inject := func(at string) bool {
				if failure == at && !injected {
					injected = true
					return true
				}
				return false
			}
			run := func(operation, token string, args ...string) (map[string]any, error) {
				for _, arg := range args {
					if strings.Contains(arg, key) {
						t.Fatal("key appeared in process arguments")
					}
				}
				failed := errors.New("offline operation failed")
				switch operation {
				case "create synthetic key":
					if !strings.HasSuffix(strings.Join(args, " "), "--name "+name+" --expires-in 1h") {
						t.Fatal("creation was not scoped to the unique one-hour key")
					}
					if failure == "ambiguous creation" || failure == "foreign owner" {
						return nil, failed
					}
					created := functionalFixture(t, "contracts/api-key-create.json")
					created["id"], created["name"], created["key"] = "fixture-id", name, key
					created["createdAt"], created["expiresAt"] = "2026-11-28T12:00:00Z", "2026-11-28T13:00:00Z"
					if inject("excess lifetime") {
						created["expiresAt"] = "2026-11-28T14:00:00Z"
					}
					if inject("incomplete creation") {
						delete(created, "key")
					}
					return created, nil
				case "validate synthetic key":
					if token != "" || args[len(args)-2] != "--key-file" {
						t.Fatal("validation did not use the credential file")
					}
					if (!revoked && inject("active validation")) || (revoked && inject("post-revoke validation")) {
						return map[string]any{"valid": nil}, nil
					}
					if revoked && failure == "contradictory validation" {
						return map[string]any{"valid": true}, nil
					}
					return map[string]any{"valid": !revoked}, nil
				case "read synthetic caller quota":
					if token != key {
						t.Fatal("quota invocation lacked the intended scoped credential")
					}
					if inject("quota") {
						return nil, failed
					}
					quota := functionalFixture(t, "contracts/user-quota.json")
					quota["username"] = functionalKeyOwner
					return quota, nil
				case "list synthetic keys":
					if inject("listing") {
						return nil, failed
					}
					match := metadata()
					if failure == "foreign owner" {
						match["username"] = "someone-else"
					}
					return map[string]any{"has_more": false, "data": []any{
						map[string]any{"id": "unrelated-id", "name": "unrelated-key", "username": functionalKeyOwner}, match,
					}}, nil
				case "get synthetic key metadata", "read back revoked key":
					if (revoked && inject("readback")) || (!revoked && inject("retrieval")) {
						return nil, failed
					}
					return metadata(), nil
				case "revoke synthetic key":
					if args[len(args)-1] != "fixture-id" {
						t.Fatal("cleanup tried to revoke an unrelated key")
					}
					revocations++
					if inject("revoke") {
						return nil, failed
					}
					revoked = true
					if inject("revocation mismatch") {
						return map[string]any{"id": "unrelated-id", "status": "revoked"}, nil
					}
					return metadata(), nil
				default:
					return nil, fmt.Errorf("unexpected fixture operation %s", operation)
				}
			}

			err := runFunctionalKeyLifecycle(t, run, "http://127.0.0.1:1", "https://dashboard.example.test", name)
			if (err == nil) != (failure == "success") {
				t.Fatalf("unexpected lifecycle result: %v", err)
			}
			wantUnconfirmed := contains([]string{"ambiguous creation", "incomplete creation", "foreign owner", "contradictory validation"}, failure)
			if err != nil && strings.Contains(err.Error(), "cleanup unconfirmed") != wantUnconfirmed {
				t.Fatalf("incorrect cleanup disposition: %v", err)
			}
			if failure == "foreign owner" {
				if revocations != 0 {
					t.Fatal("ambiguous ownership allowed a revocation")
				}
			} else if !revoked {
				t.Fatal("synthetic key remained active")
			}
			if contains([]string{"revoke", "revocation mismatch", "post-revoke validation", "contradictory validation", "readback"}, failure) && revocations != 2 {
				t.Fatal("unconfirmed revocation disarmed cleanup")
			}
		})
	}
}

func functionalFixture(t *testing.T, path string) map[string]any {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(content, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}
