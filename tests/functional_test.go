//go:build functional

package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const (
	functionalAPIServer = "https://api.claws.bxz4.p1.openshiftapps.com:6443"
	functionalNamespace = "enmaas-cli-dev"
	functionalTimeout   = 45 * time.Second
)

type functionalOC func(...string) ([]byte, error)

func TestFunctionalCLI(t *testing.T) {
	binary := os.Getenv("ENMAAS_BIN")
	if binary == "" {
		t.Fatal("set ENMAAS_BIN to the reviewed compiled CLI")
	}
	contextName := os.Getenv("ENMAAS_FUNCTIONAL_CONTEXT")
	dashboard := os.Getenv("ENMAAS_FUNCTIONAL_DASHBOARD")
	oc := func(arguments ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), functionalTimeout)
		defer cancel()
		command := exec.CommandContext(ctx, "oc", arguments...)
		command.Stderr = io.Discard
		command.WaitDelay = time.Second
		return command.Output()
	}
	boundOC, err := bindFunctionalTarget(oc, contextName, os.Getenv("ENMAAS_FUNCTIONAL_NAMESPACE"), dashboard, os.Getenv("ENMAAS_FUNCTIONAL_SERVER"))
	if err != nil {
		t.Fatal(err)
	}
	runFunctionalScenarios(t, binary, dashboard, boundOC, contextName, os.Getenv("ENMAAS_FUNCTIONAL_ALLOW_MUTATIONS") == "1")
}

func bindFunctionalTarget(oc functionalOC, contextName, namespace, dashboard, override string) (functionalOC, error) {
	if strings.TrimSpace(contextName) == "" || namespace != functionalNamespace {
		return nil, errors.New("explicit OpenShift context and approved functional namespace required")
	}
	endpoint, err := url.Parse(dashboard)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.Host != endpoint.Hostname() || dashboard != "https://"+endpoint.Host {
		return nil, errors.New("explicit dashboard HTTPS origin without credentials, port, or path required")
	}
	if override != "" && override != dashboard {
		return nil, errors.New("functional server override must match the approved dashboard origin")
	}
	output, err := oc("--context="+contextName, "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}")
	if err != nil || strings.TrimSpace(string(output)) != functionalAPIServer {
		return nil, errors.New("functional context does not resolve to the approved OpenShift API server")
	}
	bound := func(arguments ...string) ([]byte, error) {
		return oc(functionalTargetArgs(contextName, arguments...)...)
	}
	output, err = bound("get", "route", "dashboard", "-o", "json")
	var route struct {
		Spec struct {
			Host string
			TLS  *struct{ Termination string }
		}
		Status struct {
			Ingress []struct {
				Host       string
				Conditions []struct{ Type, Status string }
			}
		}
	}
	if err != nil || json.Unmarshal(output, &route) != nil || route.Spec.Host != endpoint.Host ||
		route.Spec.TLS == nil || route.Spec.TLS.Termination == "" {
		return nil, errors.New("verified dashboard route does not match the approved HTTPS destination")
	}
	admitted := false
	for _, ingress := range route.Status.Ingress {
		for _, condition := range ingress.Conditions {
			if ingress.Host == endpoint.Host && condition.Type == "Admitted" && condition.Status == "True" {
				admitted = true
			}
		}
	}
	if !admitted {
		return nil, errors.New("approved dashboard host is not admitted by the verified route")
	}
	output, err = bound("get", "service", "maas-api", "-o", "jsonpath={.metadata.name}")
	if err != nil || strings.TrimSpace(string(output)) != "maas-api" {
		return nil, errors.New("could not verify the MaaS service in the approved namespace")
	}
	return bound, nil
}

func functionalTargetArgs(contextName string, arguments ...string) []string {
	return append([]string{"--context=" + contextName, "--server=" + functionalAPIServer, "--namespace=" + functionalNamespace}, arguments...)
}

type functionalCLI func(operation, token string, args ...string) (map[string]any, error)

func newFunctionalCLI(binary string, timeout time.Duration) functionalCLI {
	return func(operation, token string, arguments ...string) (map[string]any, error) {
		for _, arg := range arguments {
			flag, _, _ := strings.Cut(arg, "=")
			if flag == "--token" || flag == "--key" {
				return nil, fmt.Errorf("%s: credential arguments are forbidden", operation)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		command := exec.CommandContext(ctx, binary, append([]string{"--json"}, arguments...)...)
		var credentials map[string]string
		if token != "" {
			credentials = map[string]string{"ENMAAS_TOKEN": token}
		}
		command.Env = functionalChildEnv(credentials)
		// Use successful stdout as structured data only. Neither arguments
		// nor server-controlled stdout or stderr belongs in a diagnostic.
		command.Stderr = io.Discard
		command.WaitDelay = time.Second
		output, err := command.Output()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: CLI timed out", operation)
		}
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return nil, fmt.Errorf("%s: CLI exited with status %d", operation, exit.ExitCode())
			}
			return nil, fmt.Errorf("%s: could not execute CLI", operation)
		}
		var value map[string]any
		if json.Unmarshal(output, &value) != nil || value == nil {
			return nil, fmt.Errorf("%s: expected a JSON object", operation)
		}
		return value, nil
	}
}

// functionalHealth asserts the verified metering health contract. Every
// verified PriceTag lineage — the OpenShift main line
// (redhat-et/pricetag-metering cmd/main.go healthHandler/readyHandler),
// the published single-server image ce9c6c51, and the source build
// e4ba826d — answers /health and /ready with HTTP 200 and an empty body,
// which the CLI reports in JSON mode as {"status":""}. Any other value —
// including "ok", which no verified deployment returns — fails loudly
// instead of counting as qualified health, so an unexpected or incomplete
// backend response cannot produce a misleading PASS.
func functionalHealth(run functionalCLI, dashboard string) error {
	for _, command := range []string{"health", "ready"} {
		value, err := run(command, "", "--server", dashboard, command)
		if err != nil {
			return fmt.Errorf("%s: %w", command, err)
		}
		// The diagnostic classifies the failure shape without echoing the
		// response value: the status is server-controlled and must not
		// appear in test output.
		status, ok := value["status"].(string)
		if !ok {
			return fmt.Errorf("%s did not report a status string; the verified metering health contract is an empty status", command)
		}
		if status != "" {
			return fmt.Errorf("%s reported a non-empty status; the verified metering health contract is an empty status", command)
		}
	}
	return nil
}

func runFunctionalScenarios(t *testing.T, binary, dashboard string, oc functionalOC, contextName string, allowMutations bool) {
	run := newFunctionalCLI(binary, functionalTimeout)
	mustRun := func(t *testing.T, operation, token string, arguments ...string) map[string]any {
		t.Helper()
		value, err := run(operation, token, arguments...)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	t.Run("health and readiness", func(t *testing.T) {
		if err := functionalHealth(run, dashboard); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("model catalog contract", func(t *testing.T) {
		value := mustRun(t, "models list", functionalSecret(t, oc, "metering-partner-api", "model-catalog"),
			"--server", dashboard, "models", "list")
		if err := checkFunctionalContract(value, "contracts/model-catalog.json"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("usage report contract", func(t *testing.T) {
		userID := functionalFixtureID(t, "ENMAAS_FUNCTIONAL_USAGE_USER")
		now := time.Now().UTC().Truncate(time.Second)
		value := mustRun(t, "usage report", functionalSecret(t, oc, "metering-partner-api", "usage-report"),
			"--server", dashboard, "usage", "report", "--user-id", userID,
			"--from", now.Add(-24*time.Hour).Format(time.RFC3339), "--to", now.Format(time.RFC3339))
		if err := checkFunctionalContract(value, "contracts/usage-report.json"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("policy decision contract", func(t *testing.T) {
		if !allowMutations {
			t.Skip("policy decisions may write audit records; set ENMAAS_FUNCTIONAL_ALLOW_MUTATIONS=1 after approval")
		}
		subjectID := functionalFixtureID(t, "ENMAAS_FUNCTIONAL_POLICY_SUBJECT")
		value := mustRun(t, "policy decide", functionalSecret(t, oc, "metering-internal-auth", "token"),
			"--server", dashboard, "policy", "decide", "--subject-id", subjectID, "--action", "list", "--policy-tenant", "default")
		if err := checkFunctionalContract(value, "contracts/policy-decision.json", "modelId"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("api key lifecycle", func(t *testing.T) {
		if !allowMutations {
			t.Skip("key creation requires ENMAAS_FUNCTIONAL_ALLOW_MUTATIONS=1 and operator approval")
		}
		ctx, cancel := context.WithCancel(context.Background())
		command := exec.CommandContext(ctx, "oc", functionalTargetArgs(contextName,
			"port-forward", "--address", "127.0.0.1", "service/maas-api", ":8080")...)
		forward, err := startFunctionalForward(command, cancel, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(forward.stop)
		if _, err := forward.run(run, "forwarded MaaS health", "", "--server", forward.server, "health"); err != nil {
			t.Fatal(err)
		}
		boundRun := func(operation, token string, args ...string) (map[string]any, error) {
			return forward.run(run, operation, token, args...)
		}
		if err := runFunctionalKeyLifecycle(t, boundRun, forward.server, dashboard, "functional-cli-"+uuid.NewString()); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("bulk keys follow partner ownership and deactivation", func(t *testing.T) {
		if !allowMutations {
			t.Skip("bulk user/key creation requires ENMAAS_FUNCTIONAL_ALLOW_MUTATIONS=1 and operator approval")
		}
		ctx, cancel := context.WithCancel(context.Background())
		command := exec.CommandContext(ctx, "oc", functionalTargetArgs(contextName,
			"port-forward", "--address", "127.0.0.1", "service/maas-api", ":8080")...)
		forward, err := startFunctionalForward(command, cancel, 30*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(forward.stop)
		prefix := "functional-cli-bulk-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		token := functionalSecret(t, oc, "metering-user-management-api", "token")
		query := func(sql string) []byte {
			t.Helper()
			output, err := oc("exec", "aigateway-pg-1", "--", "psql", "-U", "postgres", "-d", "aigateway", "-Atc", sql)
			if err != nil {
				t.Fatal("read bulk fixture records failed")
			}
			return output
		}
		t.Cleanup(func() {
			rows := strings.Fields(string(query("SELECT user_id::text FROM partner_users WHERE tags->>'email' LIKE '" + prefix + "-%@example.com'")))
			for _, id := range rows {
				if _, err := run("cleanup bulk user", token, "--server", dashboard, "users", "deactivate", id); err != nil {
					t.Error(err)
				}
			}
		})
		result := mustRun(t, "bulk create partner-owned keys", token, "--server", dashboard, "users", "bulk-create", "--count", "2", "--email-prefix", prefix, "--create-keys")
		if result["created_users"] != float64(2) || result["created_keys"] != float64(2) {
			t.Fatal("bulk counts mismatch")
		}
		var keys []struct {
			UserID   string `json:"user_id"`
			Username string `json:"username"`
			ID       string `json:"key_id"`
		}
		output := query("SELECT COALESCE(json_agg(json_build_object('user_id',u.user_id,'username',k.username,'key_id',k.key_id)), '[]'::json) FROM partner_users u JOIN partner_user_keys k ON k.user_id=u.user_id WHERE u.tags->>'email' LIKE '" + prefix + "-%@example.com'")
		if err := json.Unmarshal(output, &keys); err != nil || len(keys) != 2 {
			t.Fatal("bulk keys were not tracked for their users")
		}
		for _, key := range keys {
			if !strings.HasPrefix(key.Username, prefix+"-") {
				t.Fatal("bulk key has wrong owner")
			}
			mustRun(t, "deactivate bulk user", token, "--server", dashboard, "users", "deactivate", key.UserID)
			value, err := forward.run(run, "read deactivated bulk key", "", "--server", forward.server, "--username", key.Username, "--groups", "GE", "keys", "get", key.ID)
			if err != nil {
				t.Fatal(err)
			}
			if value["status"] != "revoked" {
				t.Fatal("deactivation left a bulk key active")
			}
		}
	})

}

func functionalFixtureID(t *testing.T, variable string) string {
	t.Helper()
	id, err := uuid.Parse(os.Getenv(variable))
	if err != nil || id == uuid.Nil {
		t.Fatalf("set %s to the approved existing synthetic fixture UUID", variable)
	}
	return id.String()
}

func functionalSecret(t *testing.T, oc functionalOC, name, key string) string {
	t.Helper()
	output, err := oc("get", "secret", name, "-o", "jsonpath={.data."+key+"}")
	if err != nil {
		t.Fatalf("could not read service credential %s/%s", name, key)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(output))
	if err != nil || len(decoded) == 0 {
		t.Fatalf("service credential %s/%s was missing or invalid", name, key)
	}
	return string(decoded)
}
func checkFunctionalContract(actual map[string]any, fixture string, optionalKeys ...string) error {
	fixtureBytes, err := os.ReadFile(fixture)
	if err != nil {
		return fmt.Errorf("read contract fixture: %w", err)
	}
	var expected map[string]any
	if err := json.Unmarshal(fixtureBytes, &expected); err != nil {
		return fmt.Errorf("decode contract fixture: %w", err)
	}
	optional := make(map[string]bool, len(optionalKeys))
	for _, key := range optionalKeys {
		optional[key] = true
	}
	for _, key := range topLevelKeys(actual) {
		if _, ok := expected[key]; !ok && !optional[key] {
			return fmt.Errorf("%s: live response contains an unexpected contract field", fixture)
		}
	}
	for _, key := range topLevelKeys(expected) {
		_, present := actual[key]
		if !present && !optional[key] {
			return fmt.Errorf("%s: live response is missing required key %q", fixture, key)
		}
	}
	return nil
}
