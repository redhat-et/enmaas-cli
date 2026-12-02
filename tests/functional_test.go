//go:build functional

package tests

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestFunctionalCLI(t *testing.T) {
	binary := environmentOrDefault("ENMAAS_BIN", "../dist/enmaas")
	dashboard := environmentOrDefault("ENMAAS_FUNCTIONAL_SERVER", dashboardRoute(t))
	maasServer, stopPortForward := startMaasPortForward(t)
	defer stopPortForward()

	runJSON := func(t *testing.T, arguments ...string) map[string]any {
		t.Helper()
		output := runCLI(t, binary, arguments...)
		var value map[string]any
		if err := json.Unmarshal(output, &value); err != nil {
			t.Fatalf("invalid JSON from %v: %v", redactArguments(arguments), err)
		}
		return value
	}

	t.Run("health and readiness", func(t *testing.T) {
		for _, command := range []string{"health", "ready"} {
			output := runCLI(t, binary, "--server", dashboard, command)
			if !bytes.Contains(output, []byte("ok")) {
				t.Fatalf("%s output = %q", command, output)
			}
		}
	})

	userID := uuid.NewString()
	createPartnerUser(t, dashboard, userID)
	restartMeteringForPolicySync(t)
	subjectID := policySubjectID(t, userID)

	t.Run("model catalog contract", func(t *testing.T) {
		value := runJSON(t, "--json", "--server", dashboard, "--token", secret(t, "metering-partner-api", "model-catalog"), "models", "list")
		assertContractKeys(t, value, "contracts/model-catalog.json")
	})

	t.Run("usage report contract", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		value := runJSON(t, "--json", "--server", dashboard, "--token", secret(t, "metering-partner-api", "usage-report"),
			"usage", "report", "--user-id", userID, "--from", now.Add(-24*time.Hour).Format(time.RFC3339), "--to", now.Format(time.RFC3339))
		assertContractKeys(t, value, "contracts/usage-report.json")
	})

	t.Run("policy decision contract", func(t *testing.T) {
		value := runJSON(t, "--json", "--server", dashboard, "--token", secret(t, "metering-internal-auth", "token"),
			"policy", "decide", "--subject-id", subjectID, "--action", "list")
		assertContractKeys(t, value, "contracts/policy-decision.json", "modelId")
	})

	t.Run("api key lifecycle", func(t *testing.T) {
		created := runJSON(t, "--json", "--server", maasServer, "--username", "functional-cli@example.com", "--groups", "GE",
			"keys", "create", "--name", "functional-cli", "--expires-in", "1h")
		assertContractKeys(t, created, "contracts/api-key-create.json", "labels")

		key, _ := created["key"].(string)
		keyID, _ := created["id"].(string)
		if key == "" || keyID == "" {
			t.Fatalf("created key response missing key or id: %#v", redactCreatedKey(created))
		}

		validated := runJSON(t, "--json", "--server", maasServer, "keys", "validate", "--key", key)
		if valid, _ := validated["valid"].(bool); !valid {
			t.Fatalf("new key did not validate: %#v", validated)
		}

		callerQuota := runJSON(t, "--json", "--server", dashboard, "--token", key, "quota", "me")
		assertContractKeys(t, callerQuota, "contracts/user-quota.json", "base_usd", "role_budget_usd", "credit_usd",
			"budget_source", "base_tokens", "role_token_budget", "token_credit", "token_source", "token_limit",
			"over_limit_models")

		listed := runJSON(t, "--json", "--server", maasServer, "--username", "functional-cli@example.com", "keys", "list")
		if !containsKeyID(listed, keyID) {
			t.Fatalf("created key %s not listed", keyID)
		}

		fetched := runJSON(t, "--json", "--server", maasServer, "--username", "functional-cli@example.com", "--groups", "GE", "keys", "get", keyID)
		if fetched["id"] != keyID {
			t.Fatalf("fetched key ID = %#v, want %s", fetched["id"], keyID)
		}

		revoked := runJSON(t, "--json", "--server", maasServer, "--username", "functional-cli@example.com", "--groups", "GE", "keys", "revoke", keyID)
		if revoked["status"] != "revoked" {
			t.Fatalf("revoked key status = %#v", revoked["status"])
		}

		invalidated := runJSON(t, "--json", "--server", maasServer, "keys", "validate", "--key", key)
		if valid, _ := invalidated["valid"].(bool); valid {
			t.Fatalf("revoked key still validates: %#v", invalidated)
		}
	})
	t.Run("bulk keys follow partner ownership and deactivation", func(t *testing.T) {
		prefix := "functional-cli-bulk-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		token := secret(t, "metering-user-management-api", "token")
		query := func(sql string) []byte {
			t.Helper()
			output, err := exec.Command("oc", "-n", "enmaas-cli-dev", "exec", "aigateway-pg-1", "--", "psql", "-U", "postgres", "-d", "aigateway", "-Atc", sql).Output()
			if err != nil {
				t.Fatal("read bulk fixture records failed")
			}
			return output
		}
		t.Cleanup(func() {
			rows := strings.Fields(string(query("SELECT user_id::text FROM partner_users WHERE tags->>'email' LIKE '" + prefix + "-%@example.com'")))
			for _, id := range rows {
				runCLI(t, binary, "--server", dashboard, "--token", token, "users", "deactivate", id)
			}
		})
		result := runJSON(t, "--json", "--server", dashboard, "--token", token, "users", "bulk-create", "--count", "2", "--email-prefix", prefix, "--create-keys")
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
			runCLI(t, binary, "--server", dashboard, "--token", token, "users", "deactivate", key.UserID)
			value := runJSON(t, "--json", "--server", maasServer, "--username", key.Username, "--groups", "GE", "keys", "get", key.ID)
			if value["status"] != "revoked" {
				t.Fatal("deactivation left a bulk key active")
			}
		}
	})

}

func runCLI(t *testing.T, binary string, arguments ...string) []byte {
	t.Helper()
	command := exec.Command(binary, arguments...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run %v: %v\nstderr:\n%s", redactArguments(arguments), err, stderr.String())
	}
	return stdout.Bytes()
}

func redactArguments(arguments []string) []string {
	redacted := make([]string, len(arguments))
	copy(redacted, arguments)
	for index := 0; index < len(redacted)-1; index++ {
		if redacted[index] == "--token" || redacted[index] == "--key" {
			redacted[index+1] = "[redacted]"
		}
	}
	return redacted
}

func startMaasPortForward(t *testing.T) (string, func()) {
	t.Helper()
	command := exec.Command("oc", "-n", "enmaas-cli-dev", "port-forward", "svc/maas-api", "18080:8080")
	if err := command.Start(); err != nil {
		t.Fatalf("start maas-api port-forward: %v", err)
	}
	server := "http://127.0.0.1:18080"
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		response, err := http.Get(server + "/health")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return server, func() { _ = command.Process.Kill(); _, _ = command.Process.Wait() }
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	_ = command.Process.Kill()
	_, _ = command.Process.Wait()
	t.Fatal("maas-api port-forward did not become healthy")
	return server, func() {}
}

func dashboardRoute(t *testing.T) string {
	t.Helper()
	output, err := exec.Command("oc", "-n", "enmaas-cli-dev", "get", "route", "dashboard", "-o", "jsonpath={.spec.host}").Output()
	if err != nil {
		t.Fatalf("read dashboard route: %v", err)
	}
	return "https://" + string(output)
}

func secret(t *testing.T, name, key string) string {
	t.Helper()
	output, err := exec.Command("oc", "-n", "enmaas-cli-dev", "get", "secret", name, "-o", "jsonpath={.data."+key+"}").Output()
	if err != nil {
		t.Fatalf("read secret %s/%s: %v", name, key, err)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(output))
	if err != nil {
		t.Fatalf("decode secret %s/%s: %v", name, key, err)
	}
	return string(decoded)
}

func createPartnerUser(t *testing.T, server, userID string) {
	t.Helper()
	body := fmt.Sprintf(`{"user_id":%q,"tags":{"email":%q,"first_name":"Functional","last_name":"CLI"}}`, userID, userID+"@example.com")
	request, err := http.NewRequest(http.MethodPost, server+"/api/v1/users", bytes.NewBufferString(body))
	if err != nil {
		t.Fatalf("create partner user request: %v", err)
	}
	request.Header.Set("Authorization", "Bearer "+secret(t, "metering-user-management-api", "token"))
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("create partner user: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create partner user status = %d", response.StatusCode)
	}
}

func restartMeteringForPolicySync(t *testing.T) {
	t.Helper()
	commands := [][]string{
		{"rollout", "restart", "deploy/metering-service"},
		{"rollout", "status", "deploy/metering-service", "--timeout=5m"},
	}
	for _, arguments := range commands {
		command := exec.Command("oc", append([]string{"-n", "enmaas-cli-dev"}, arguments...)...)
		var stdout, stderr bytes.Buffer
		command.Stdout = &stdout
		command.Stderr = &stderr
		if err := command.Run(); err != nil {
			t.Fatalf("run oc %v: %v\nstdout:\n%s\nstderr:\n%s", arguments, err, stdout.String(), stderr.String())
		}
	}
}

func policySubjectID(t *testing.T, userID string) string {
	t.Helper()
	query := fmt.Sprintf("select subject_id::text from policy_subjects where principal_type='partner_user' and external_id='%s'", userID)
	output, err := exec.Command("oc", "-n", "enmaas-cli-dev", "exec", "aigateway-pg-1", "--", "psql", "-U", "postgres", "-d", "aigateway", "-Atc", query).Output()
	if err != nil {
		t.Fatalf("read policy subject for %s: %v", userID, err)
	}
	subjectID := strings.TrimSpace(string(output))
	if subjectID == "" {
		t.Fatalf("partner user %s has no policy subject", userID)
	}
	return subjectID
}

func assertContractKeys(t *testing.T, actual map[string]any, fixture string, optionalKeys ...string) {
	t.Helper()
	fixtureBytes, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read contract fixture: %v", err)
	}
	var expected map[string]any
	if err := json.Unmarshal(fixtureBytes, &expected); err != nil {
		t.Fatalf("decode contract fixture: %v", err)
	}
	optional := make(map[string]bool, len(optionalKeys))
	for _, key := range optionalKeys {
		optional[key] = true
	}
	for _, key := range topLevelKeys(actual) {
		if _, ok := expected[key]; !ok && !optional[key] {
			t.Errorf("live contract includes unexpected key %q", key)
		}
	}
	for _, key := range topLevelKeys(expected) {
		_, present := actual[key]
		if !present && !optional[key] {
			t.Errorf("live contract is missing required key %q", key)
		}
	}
}

func containsKeyID(value map[string]any, keyID string) bool {
	data, _ := value["data"].([]any)
	for _, item := range data {
		key, _ := item.(map[string]any)
		if key["id"] == keyID {
			return true
		}
	}
	return false
}

func redactCreatedKey(value map[string]any) map[string]any {
	redacted := make(map[string]any, len(value))
	for key, item := range value {
		if key == "key" {
			redacted[key] = "<redacted>"
		} else {
			redacted[key] = item
		}
	}
	return redacted
}

func environmentOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
