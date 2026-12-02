package tests

// Local validation for the Podman integration harness. These tests run in
// ordinary `go test ./...` and prove the harness itself behaves correctly
// against deterministic loopback fixtures implementing the verified
// published deployment contracts (enmaas-mini at ecbd5a8, default published
// images): a public HTTPS gateway that only routes allowlisted dashboard
// routes behind a private CA, a private plain-HTTP metering listener whose
// health endpoints answer with an empty body, and a private MaaS listener
// with strict identity and search-ownership enforcement. They do NOT contact
// any real Podman or OpenShift service, and passing them does not establish
// Podman compatibility.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPodmanHarnessLocalValidation executes every harness scenario against
// local fixtures modelling the published deployment, plus the local-only
// controls: gateway route restrictions, hostname verification, quota
// optional-field rendering against a summary-capable backend, and child
// environment scrubbing.
func TestPodmanHarnessLocalValidation(t *testing.T) {
	binary := buildPodmanTestBinary(t)

	maas := newPodmanMaasFixture(t)
	metering := newPodmanMeteringFixture(t)
	authority := newPodmanGatewayAuthority(t)
	gatewayFixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
	gateway := startPodmanGatewayTLS(t, authority, gatewayFixture, "127.0.0.1", "localhost")
	wrongHostname := startPodmanGatewayTLS(t, authority, newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com"), "other.example.com")

	// Summary-capable backends model the source-build deployment line, which
	// registers the quota summary route: one omits the optional token_limit
	// field, one returns an explicit zero. The echo mode on the omitting
	// fixture models the OpenShift-lineage login rejection that echoes the
	// submitted key, which exercises the CLI's own credential redaction.
	summaryFixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
	summaryFixture.setSummaryMode("omit")
	summaryFixture.setEchoRejectedKey(true)
	summaryGateway := startPodmanGatewayTLS(t, authority, summaryFixture, "127.0.0.1", "localhost")
	zeroFixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
	zeroFixture.setSummaryMode("zero")
	zeroGateway := startPodmanGatewayTLS(t, authority, zeroFixture, "127.0.0.1", "localhost")

	untrustedAuthority := newPodmanGatewayAuthority(t)

	config := podmanConfig{
		Binary:         binary,
		GatewayURL:     gateway.URL,
		MeteringURL:    metering.server.URL,
		MaasURL:        maas.server.URL,
		CAFile:         authority.caFile,
		WrongCAFile:    untrustedAuthority.caFile,
		Origin:         authority.origin,
		Username:       "podman-harness@example.com",
		Groups:         []string{"GE"},
		AllowMutations: true,
	}

	t.Run("health and readiness", func(t *testing.T) {
		podmanHealthScenario(t, config)
	})
	t.Run("health requests carry no bearer credentials", func(t *testing.T) {
		metering.requireNoAuthorization(t)
	})
	t.Run("gateway rejects unsupported health routes", func(t *testing.T) {
		// The verified gateway allowlist does not include /health or /ready;
		// non-allowlisted paths receive the static 404 before the router.
		_, err := runPodmanCLI(t, config, "--json", "--server", config.GatewayURL, "--ca-file", config.CAFile, "health")
		requirePodmanStatus(t, err, 404, "health against the public gateway")
	})
	t.Run("API key lifecycle", func(t *testing.T) {
		report := podmanLifecycleScenario(t, config)
		gatewayFixture.requireNoAuthorization(t)
		// The published-shape gateway answers the documented 404 at the quota
		// summary: the session and enforcement controls must be recorded as
		// run, and the summary retrieval as unsupported — never as a verified
		// quota session.
		if !report.sessionControlsRun {
			t.Error("the session and enforcement controls were not recorded as run")
		}
		if report.quotaSummaryVerified || !report.quotaSummaryUnsupported {
			t.Errorf("published-shape summary 404 recorded as %+v; it must not produce a verified quota summary", report)
		}
		if reason := report.quotaSummarySkipReason(config); !strings.Contains(reason, "not registered") {
			t.Errorf("quota summary skip reason = %q, want the unsupported-deployment reason", reason)
		}
	})
	t.Run("quota summary reporting derives from execution outcomes", func(t *testing.T) {
		var unconfigured *podmanGatewayReport
		if reason := unconfigured.quotaSummarySkipReason(podmanConfig{}); !strings.Contains(reason, "ENMAAS_PODMAN_GATEWAY_URL") {
			t.Errorf("unconfigured skip reason = %q, want the prerequisite reason", reason)
		}
		unsupported := &podmanGatewayReport{sessionControlsRun: true, quotaSummaryUnsupported: true}
		if reason := unsupported.quotaSummarySkipReason(config); !strings.Contains(reason, "not registered") {
			t.Errorf("unsupported skip reason = %q, want the unsupported-deployment reason", reason)
		}
		verified := &podmanGatewayReport{sessionControlsRun: true, quotaSummaryVerified: true}
		if reason := verified.quotaSummarySkipReason(config); reason != "" {
			t.Errorf("verified report has skip reason %q, want none", reason)
		}
	})
	t.Run("identity and group requirements", func(t *testing.T) {
		podmanIdentityScenario(t, config)
	})
	t.Run("gateway qualification against a summary-capable backend", func(t *testing.T) {
		// The gateway qualification needs no MaaS key: the gateway fixture
		// validates the login form, so a fixture-only key value exercises
		// the full contract without creating another resource.
		capableConfig := config
		capableConfig.GatewayURL = summaryGateway.URL
		capableReport := &podmanGatewayReport{}
		if err := runPodmanGatewayQualification(t, capableConfig, "sk-podman-fixture-session-key", capableReport); err != nil {
			t.Fatalf("gateway qualification against a summary-capable backend failed: %v", err)
		}
		if !capableReport.quotaSummaryVerified || capableReport.quotaSummaryUnsupported {
			t.Errorf("summary-capable qualification recorded as %+v; a valid summary response must produce a verified quota summary", capableReport)
		}
		output, err := runPodmanCLIEnv(t, capableConfig, map[string]string{"ENMAAS_TOKEN": "sk-podman-fixture-session-key"},
			"--json", "--server", summaryGateway.URL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
		if err != nil {
			t.Fatalf("quota me against an omitting backend failed: %v", err)
		}
		var quota map[string]any
		if err := json.Unmarshal(output, &quota); err != nil {
			t.Fatalf("quota me output is not structured JSON: %v", err)
		}
		if _, present := quota["token_limit"]; present {
			t.Error("an omitted token_limit appeared in the CLI's representation")
		}
		summaryFixture.requireNoAuthorization(t)
	})
	t.Run("explicit zero optional quota fields remain distinguishable", func(t *testing.T) {
		zeroConfig := config
		zeroConfig.GatewayURL = zeroGateway.URL
		output, err := runPodmanCLIEnv(t, zeroConfig, map[string]string{"ENMAAS_TOKEN": "sk-podman-fixture-session-key"},
			"--json", "--server", zeroGateway.URL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
		if err != nil {
			t.Fatalf("quota me with an explicit zero token_limit failed: %v", err)
		}
		var quota map[string]any
		if err := json.Unmarshal(output, &quota); err != nil {
			t.Fatalf("quota me output is not structured JSON: %v", err)
		}
		value, present := quota["token_limit"]
		if !present {
			t.Fatal("an explicit zero token_limit was omitted from the CLI's representation")
		}
		if number, ok := value.(float64); !ok || number != 0 {
			t.Fatalf("token_limit = %#v, want an explicit numeric zero", value)
		}
	})
	t.Run("hostname verification remains enabled", func(t *testing.T) {
		_, err := runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": "sk-podman-fixture-session-key"},
			"--json", "--server", wrongHostname.URL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
		requirePodmanTLSFailure(t, err, "quota session against a wrong-hostname certificate")
	})
	t.Run("child environment is scrubbed of shell credentials", func(t *testing.T) {
		t.Setenv("ENMAAS_TOKEN", "sk-shell-credential")
		t.Setenv("ENMAAS_SERVER", "http://127.0.0.1:1")
		environment := podmanChildEnv(nil)
		for _, entry := range environment {
			if strings.HasPrefix(entry, "ENMAAS_") {
				t.Errorf("child environment retains %q", redactPodmanArguments([]string{entry}))
			}
		}
		// An explicitly intended credential is the only ENMAAS_* entry added
		// back, and nothing else from the shell leaks through.
		environment = podmanChildEnv(map[string]string{"ENMAAS_TOKEN": "sk-intended-credential"})
		var intended int
		for _, entry := range environment {
			if strings.HasPrefix(entry, "ENMAAS_") {
				intended++
				if entry != "ENMAAS_TOKEN=sk-intended-credential" {
					t.Errorf("child environment gained unexpected entry %q", redactPodmanArguments([]string{entry}))
				}
			}
		}
		if intended != 1 {
			t.Errorf("child environment carries %d ENMAAS_* entries, want exactly the intended credential", intended)
		}
	})
}

// TestPodmanHarnessConfigurationSafeguards verifies the configuration gates
// without any fixture: unconfigured runs skip clearly, mutations require the
// explicit opt-in, contradictory or malformed configuration is rejected
// before any request, and shell credentials are not harness credentials.
func TestPodmanHarnessConfigurationSafeguards(t *testing.T) {
	t.Run("unconfigured plan disables every scenario", func(t *testing.T) {
		plan := podmanScenarioPlan(podmanConfig{})
		if len(plan) != 3 {
			t.Fatalf("scenario count = %d, want 3", len(plan))
		}
		for _, scenario := range plan {
			if scenario.enabled {
				t.Errorf("scenario %q enabled without configuration", scenario.name)
			}
			if scenario.reason == "" {
				t.Errorf("scenario %q has no skip reason", scenario.name)
			}
		}
	})

	t.Run("mutating scenarios require explicit opt-in", func(t *testing.T) {
		plan := podmanScenarioPlan(podmanConfig{
			MaasURL:  "https://maas.example.com",
			Username: "podman-harness@example.com",
			Groups:   []string{"GE"},
		})
		var lifecycle *podmanScenario
		for index := range plan {
			if strings.Contains(plan[index].name, "lifecycle") {
				lifecycle = &plan[index]
			}
		}
		if lifecycle == nil {
			t.Fatal("lifecycle scenario missing from plan")
		}
		if lifecycle.enabled {
			t.Error("lifecycle enabled without ENMAAS_PODMAN_ALLOW_MUTATIONS=1")
		}
		for _, want := range []string{"ENMAAS_PODMAN_ALLOW_MUTATIONS=1", "private CA qualification"} {
			if !strings.Contains(lifecycle.reason, want) {
				t.Errorf("lifecycle skip reason = %q, want it to mention %q", lifecycle.reason, want)
			}
		}
	})

	t.Run("identity scenario requires group configuration", func(t *testing.T) {
		plan := podmanScenarioPlan(podmanConfig{
			MaasURL:  "https://maas.example.com",
			Username: "podman-harness@example.com",
		})
		for _, scenario := range plan {
			if strings.Contains(scenario.name, "identity") && scenario.enabled {
				t.Error("identity scenario enabled without groups: a positive full-identity check needs them")
			}
		}
	})

	t.Run("contradictory configuration is rejected", func(t *testing.T) {
		if err := validatePodmanConfig(podmanConfig{AllowMutations: true}); err == nil {
			t.Error("mutations without a username were accepted")
		}
		if err := validatePodmanConfig(podmanConfig{Binary: os.Args[0], Origin: "https://x:8443"}); err == nil {
			t.Error("origin without a gateway URL was accepted")
		}
		if err := validatePodmanConfig(podmanConfig{Binary: "/nonexistent/enmaas"}); err == nil {
			t.Error("missing binary was accepted")
		}
	})

	t.Run("service URLs are validated before execution", func(t *testing.T) {
		binary := os.Args[0]
		cases := []struct {
			name   string
			config podmanConfig
			secret string // synthetic credential material that must not appear in the diagnostic
		}{
			{"public gateway must use https", podmanConfig{Binary: binary, GatewayURL: "http://127.0.0.1:8443"}, ""},
			{"origin must use https", podmanConfig{Binary: binary, GatewayURL: "https://gw:8443", Origin: "http://gw:8443"}, ""},
			{"malformed URL", podmanConfig{Binary: binary, MeteringURL: "127.0.0.1:18087"}, ""},
			{"malformed credential-bearing URL", podmanConfig{Binary: binary, MeteringURL: "http://user:super-secret-password@not a host"}, "super-secret-password"},
			{"unsupported scheme", podmanConfig{Binary: binary, MeteringURL: "ftp://127.0.0.1:18087"}, ""},
			{"embedded credentials", podmanConfig{Binary: binary, MeteringURL: "http://user:super-secret-password@127.0.0.1:18087"}, "super-secret-password"},
			{"credential-bearing query string", podmanConfig{Binary: binary, MeteringURL: "http://127.0.0.1:18087?token=super-secret-query-value"}, "super-secret-query-value"},
			{"sensitive fragment", podmanConfig{Binary: binary, MeteringURL: "http://127.0.0.1:18087#super-secret-fragment"}, "super-secret-fragment"},
			{"query string", podmanConfig{Binary: binary, MeteringURL: "http://127.0.0.1:18087?x=1"}, ""},
			{"fragment", podmanConfig{Binary: binary, MeteringURL: "http://127.0.0.1:18087#section"}, ""},
			{"origin with a trailing slash", podmanConfig{Binary: binary, GatewayURL: "https://gw:8443", Origin: "https://gw:8443/"}, ""},
			{"path changes the endpoint", podmanConfig{Binary: binary, MeteringURL: "http://127.0.0.1:18087/prefix"}, ""},
			{"private HTTP listener is allowed", podmanConfig{Binary: binary, MeteringURL: "http://127.0.0.1:18087", MaasURL: "http://127.0.0.1:18086", GatewayURL: "https://gw:8443", Origin: "https://gw:8443"}, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := validatePodmanConfig(tc.config)
				if tc.name == "private HTTP listener is allowed" {
					if err != nil {
						t.Fatalf("valid private-listener configuration rejected: %v", err)
					}
					return
				}
				if err == nil {
					t.Fatalf("configuration was accepted")
				}
				if !strings.Contains(err.Error(), "ENMAAS_PODMAN_") {
					t.Errorf("diagnostic does not identify the configuration variable: %v", err)
				}
				if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
					t.Errorf("diagnostic disclosed the rejected credential-bearing URL's secret material")
				}
			})
		}
	})

	t.Run("shell EnMaaS credentials are not harness credentials", func(t *testing.T) {
		t.Setenv("ENMAAS_TOKEN", "sk-shell-credential")
		t.Setenv("ENMAAS_SERVER", "http://127.0.0.1:1")
		if podmanConfigured() {
			t.Error("shell ENMAAS_* variables must not count as harness configuration")
		}
		t.Setenv("ENMAAS_PODMAN_MAAS_URL", "https://maas.example.com")
		if !podmanConfigured() {
			t.Error("an ENMAAS_PODMAN_* variable must count as harness configuration")
		}
	})
}

// TestPodmanHarnessCleanupFailurePaths covers the failure-safe cleanup
// contract: cleanup is registered as soon as a usable key ID exists, verifies
// the revocation response, rescues later-step failures, reports its own
// failures explicitly, and never claims success without evidence. An
// ambiguous creation outcome is reported honestly with bounded recovery
// guidance instead of an automatic retry or blind revocation.
func TestPodmanHarnessCleanupFailurePaths(t *testing.T) {
	newConfig := func(t *testing.T, maas *podmanMaasFixture, gateway *httptest.Server, authority *podmanGatewayAuthority) podmanConfig {
		return podmanConfig{
			Binary:         buildPodmanTestBinary(t),
			GatewayURL:     gateway.URL,
			MaasURL:        maas.server.URL,
			CAFile:         authority.caFile,
			Origin:         authority.origin,
			Username:       "podman-harness@example.com",
			Groups:         []string{"GE"},
			AllowMutations: true,
		}
	}
	newStack := func(t *testing.T) (podmanConfig, *podmanMaasFixture, *podmanGatewayFixture) {
		maas := newPodmanMaasFixture(t)
		authority := newPodmanGatewayAuthority(t)
		fixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
		gateway := startPodmanGatewayTLS(t, authority, fixture, "127.0.0.1", "localhost")
		return newConfig(t, maas, gateway, authority), maas, fixture
	}
	revocationsOf := func(maas *podmanMaasFixture, id string) int {
		count := 0
		for _, revoked := range maas.revocations() {
			if revoked == id {
				count++
			}
		}
		return count
	}
	// runLifecycle executes the lifecycle through the recorder so its
	// registered cleanup runs, and is asserted, before the subtest returns.
	// The gateway report is returned so the quota-summary reporting
	// regressions can assert the recorded execution outcomes.
	runLifecycle := func(t *testing.T, config podmanConfig) (error, *podmanCleanupRecorder, *podmanGatewayReport) {
		recorder := &podmanCleanupRecorder{T: t}
		report := &podmanGatewayReport{}
		err := runPodmanKeyLifecycle(recorder, config, report)
		recorder.runCleanups()
		return err, recorder, report
	}

	t.Run("successful lifecycle revokes exactly once", func(t *testing.T) {
		config, maas, _ := newStack(t)
		err, recorder, _ := runLifecycle(t, config)
		if err != nil {
			t.Fatalf("lifecycle failed: %v", err)
		}
		if len(recorder.failures) != 0 {
			t.Fatalf("successful lifecycle reported cleanup failures: %v", recorder.failures)
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 {
			t.Fatalf("created keys = %v, want exactly one", created)
		}
		if count := revocationsOf(maas, created[0]); count != 1 {
			t.Fatalf("key %s revoked %d times, want exactly once (no duplicate cleanup revocation)", created[0], count)
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "revoked" {
			t.Fatalf("key status = %q, %v, want revoked", status, ok)
		}
	})

	// The CLI fails closed on an incomplete creation response, and the
	// harness restores the cleanup guarantee: the created key is
	// unambiguously recoverable by its unique generated name and verified
	// caller identity, so it is reconciled and revoked with a verified
	// outcome.
	t.Run("missing key value is reconciled and revoked by exact name", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingKey")
		err, _, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded without the key value")
		}
		message := err.Error()
		// The harness withholds creation stderr (it may print the one-time
		// key), so the CLI's confirmation diagnostic is asserted at the CLI
		// layer; here the harness-level reconciliation result is asserted,
		// including the independent readback and exact request counts.
		for _, want := range []string{"reconciliation revoked the uniquely matching key", "independently verified its revoked state", "enmaas-podman-harness-"} {
			if !strings.Contains(message, want) {
				t.Errorf("creation failure diagnostic missing %q", want)
			}
		}
		if secret := maas.lastCreatedSecret(); secret != "" && strings.Contains(message, secret) {
			t.Error("creation failure diagnostic leaked the generated key value")
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 || revocationsOf(maas, created[0]) != 1 {
			t.Fatalf("cleanup did not revoke the recoverable key: created = %v, revocations = %v", created, maas.revocations())
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "revoked" {
			t.Fatalf("key status = %q, %v, want revoked", status, ok)
		}
		if maas.getReadbackCount() != 1 {
			t.Fatalf("readback requests = %d, want exactly one independent verification", maas.getReadbackCount())
		}
	})

	// An ambiguous reconciliation match — two entries with the same name —
	// must never trigger an automatic revocation: the unresolved state and
	// the manual recovery guidance are reported instead, and both keys
	// remain untouched.
	t.Run("ambiguous reconciliation match never revokes", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingKey")
		maas.setDuplicateSearchName()
		err, _, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded")
		}
		message := err.Error()
		for _, want := range []string{"could not identify the current run's key unambiguously", "no key was revoked", "keys list --filter-username"} {
			if !strings.Contains(message, want) {
				t.Errorf("ambiguous reconciliation diagnostic missing %q", want)
			}
		}
		if secret := maas.lastCreatedSecret(); secret != "" && strings.Contains(message, secret) {
			t.Error("ambiguous reconciliation diagnostic leaked the generated key value")
		}
		if revocations := len(maas.revocations()); revocations != 0 {
			t.Fatalf("ambiguous match triggered %d revocation(s)", revocations)
		}
		for _, id := range maas.createdKeyIDs() {
			if status, ok := maas.keyStatus(id); !ok || status != "active" {
				t.Fatalf("ambiguous key %s status = %q, %v; unrelated keys must remain untouched", id, status, ok)
			}
		}
	})

	// Unrelated and foreign pre-existing keys are never touched: an
	// unrelated same-caller key with a different name stays active, and a
	// foreign key carrying the same generated name never enters the
	// caller-scoped listing.
	t.Run("unrelated and foreign keys remain untouched", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingKey")
		maas.seedKey("unrelated-key-id", "unrelated-preexisting-key", config.Username)
		maas.seedKey("foreign-key-id", "enmaas-podman-harness-foreign", "someone-else")
		err, _, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded")
		}
		created := maas.createdKeyIDs()
		seeded := map[string]bool{"unrelated-key-id": true, "foreign-key-id": true}
		var runKey string
		for _, id := range created {
			if !seeded[id] {
				if runKey != "" {
					t.Fatalf("created keys = %v, want exactly one unseeded run key", created)
				}
				runKey = id
			}
		}
		if runKey == "" {
			t.Fatalf("created keys = %v, want the run's key alongside the seeded keys", created)
		}
		if revocationsOf(maas, runKey) != 1 {
			t.Fatalf("reconciliation did not revoke the run's key: revocations = %v", maas.revocations())
		}
		if revocationsOf(maas, "unrelated-key-id") != 0 || revocationsOf(maas, "foreign-key-id") != 0 {
			t.Fatal("reconciliation revoked an unrelated or foreign key")
		}
		if status, ok := maas.keyStatus("unrelated-key-id"); !ok || status != "active" {
			t.Fatalf("unrelated key status = %q, %v", status, ok)
		}
		if status, ok := maas.keyStatus("foreign-key-id"); !ok || status != "active" {
			t.Fatalf("foreign key status = %q, %v", status, ok)
		}
	})

	// An incomplete listing — has_more true, missing, or malformed
	// pagination metadata — cannot establish uniqueness, so automatic
	// cleanup is refused with manual recovery guidance even when an
	// apparently matching key is present.
	for _, mode := range []string{"hasMore", "missing", "null", "malformed"} {
		t.Run("incomplete listing "+mode, func(t *testing.T) {
			config, maas, _ := newStack(t)
			maas.setCreateMode("missingKey")
			maas.setSearchPaginationMode(mode)
			err, _, _ := runLifecycle(t, config)
			if err == nil {
				t.Fatal("lifecycle unexpectedly succeeded")
			}
			message := err.Error()
			// A has_more listing is refused as incomplete; a malformed
			// value makes the CLI's listing itself fail. Both leave the
			// outcome unresolved with manual recovery guidance.
			unresolved := strings.Contains(message, "listing was incomplete or malformed") ||
				strings.Contains(message, "reconciliation listing failed")
			if !unresolved {
				t.Errorf("incomplete-listing diagnostic missing an unresolved classification: %v", err)
			}
			for _, want := range []string{"remains unresolved", "keys list --filter-username"} {
				if !strings.Contains(message, want) {
					t.Errorf("incomplete-listing diagnostic missing %q", want)
				}
			}
			if revocations := len(maas.revocations()); revocations != 0 {
				t.Fatalf("incomplete listing triggered %d revocation(s)", revocations)
			}
			if maas.getReadbackCount() != 0 {
				t.Fatalf("incomplete listing triggered %d readback request(s)", maas.getReadbackCount())
			}
			if created := maas.createdKeyIDs(); len(created) != 1 {
				t.Fatalf("created keys = %v, want the visible fixture key", created)
			}
		})
	}
	// A server-side omission or null pagination value is rejected by the
	// CLI's search boundary, so the harness's reconciliation listing fails
	// and automatic revocation stops with manual recovery guidance.

	// A foreign record with the exact generated name that the server
	// actually returns into the caller-scoped listing must reach the
	// reconciliation logic and be refused by the ownership check.
	t.Run("foreign same-name record returned by the listing", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingKey")
		maas.setSearchPaginationMode("foreignOnly")
		err, _, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded")
		}
		message := err.Error()
		for _, want := range []string{"not owned by " + config.Username, "no key was revoked", "keys list --filter-username"} {
			if !strings.Contains(message, want) {
				t.Errorf("foreign-record diagnostic missing %q", want)
			}
		}
		if revocations := len(maas.revocations()); revocations != 0 {
			t.Fatalf("foreign record triggered %d revocation(s)", revocations)
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 {
			t.Fatalf("created keys = %v, want the visible fixture key untouched", created)
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "active" {
			t.Fatalf("fixture key status = %q, %v, want untouched", status, ok)
		}
	})

	// An unusable identifier — empty or whitespace-padded — is rejected
	// before any revocation is attempted.
	t.Run("unusable identifier", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingKey")
		maas.setSearchPaginationMode("blankId")
		err, _, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded")
		}
		message := err.Error()
		for _, want := range []string{"unusable identifier", "no key was revoked", "keys list --filter-username"} {
			if !strings.Contains(message, want) {
				t.Errorf("unusable-identifier diagnostic missing %q", want)
			}
		}
		if revocations := len(maas.revocations()); revocations != 0 {
			t.Fatalf("unusable identifier triggered %d revocation(s)", revocations)
		}
		if maas.getReadbackCount() != 0 {
			t.Fatalf("unusable identifier triggered %d readback request(s)", maas.getReadbackCount())
		}
	})

	// A successful DELETE acknowledgement contradicted by the GET readback
	// is reported unresolved: the revocation is never claimed successful
	// without independent confirmation.
	for _, mode := range []string{"active", "fail"} {
		t.Run("readback "+mode, func(t *testing.T) {
			config, maas, _ := newStack(t)
			maas.setCreateMode("missingKey")
			maas.setReadbackMode(mode)
			err, _, _ := runLifecycle(t, config)
			if err == nil {
				t.Fatal("lifecycle unexpectedly succeeded")
			}
			message := err.Error()
			for _, want := range []string{"remains unresolved", "keys list --filter-username"} {
				if !strings.Contains(message, want) {
					t.Errorf("readback-failure diagnostic missing %q", want)
				}
			}
			if strings.Contains(message, "independently verified") {
				t.Error("unverifiable readback was reported as successful recovery")
			}
			if maas.getReadbackCount() != 1 {
				t.Fatalf("readback requests = %d, want exactly one", maas.getReadbackCount())
			}
			// The DELETE itself ran once; the readback is what failed.
			if revocations := len(maas.revocations()); revocations != 1 {
				t.Fatalf("revocations = %d, want exactly one attempted revoke", revocations)
			}
		})
	}

	// Zero matches remain unresolved: absence from one complete listing is
	// not proof that the creation did not happen.
	t.Run("zero matches remain unresolved", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingKey")
		maas.setSearchPaginationMode("noResults")
		err, _, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded")
		}
		message := err.Error()
		for _, want := range []string{"found no key named", "remains unresolved", "keys list --filter-username"} {
			if !strings.Contains(message, want) {
				t.Errorf("zero-match diagnostic missing %q", want)
			}
		}
		if strings.Contains(message, "appears not to have been applied") {
			t.Error("zero matches were misreported as proof of no mutation")
		}
		if revocations := len(maas.revocations()); revocations != 0 {
			t.Fatalf("zero matches triggered %d revocation(s)", revocations)
		}
	})

	t.Run("failure after a valid key id still revokes", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.failNextGet()
		if err, _, _ := runLifecycle(t, config); err == nil {
			t.Fatal("lifecycle unexpectedly succeeded with a failing get endpoint")
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 || revocationsOf(maas, created[0]) != 1 {
			t.Fatalf("cleanup did not revoke the created key: created = %v, revocations = %v", created, maas.revocations())
		}
	})

	t.Run("failure during listing still revokes", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.failNextSearch()
		if err, _, _ := runLifecycle(t, config); err == nil {
			t.Fatal("lifecycle unexpectedly succeeded with a failing search endpoint")
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 || revocationsOf(maas, created[0]) != 1 {
			t.Fatalf("cleanup did not revoke the created key: created = %v, revocations = %v", created, maas.revocations())
		}
	})

	t.Run("failure during the quota session still revokes", func(t *testing.T) {
		config, maas, fixture := newStack(t)
		fixture.failNextSummary()
		err, _, report := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded with a failing quota summary")
		}
		// An unexpected summary failure must not become unsupported or
		// verified qualification, and the session controls cannot have
		// completed.
		if report.quotaSummaryUnsupported || report.quotaSummaryVerified || report.sessionControlsRun {
			t.Errorf("unexpected summary failure recorded as %+v", report)
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 || revocationsOf(maas, created[0]) != 1 {
			t.Fatalf("cleanup did not revoke the created key: created = %v, revocations = %v", created, maas.revocations())
		}
	})

	t.Run("unverified revocation response is rescued by cleanup", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setBadRevokeResponse()
		err, recorder, _ := runLifecycle(t, config)
		if err == nil || !strings.Contains(err.Error(), "revoke response status") {
			t.Fatalf("lifecycle error = %v, want the unverified revocation diagnostic", err)
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 {
			t.Fatalf("created keys = %v, want exactly one", created)
		}
		// The lifecycle revoke was not confirmed, so cleanup revoked the key
		// and verified it: exactly one applied revocation, key revoked.
		if count := revocationsOf(maas, created[0]); count != 1 {
			t.Fatalf("key %s revoked %d times, want exactly once", created[0], count)
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "revoked" {
			t.Fatalf("key status = %q, %v, want revoked", status, ok)
		}
		if len(recorder.failures) != 0 {
			t.Fatalf("rescuing cleanup reported failures: %v", recorder.failures)
		}
	})

	t.Run("cleanup request failure is reported and never claimed successful", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setRevokeFailure(true)
		err, recorder, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded with a failing revoke endpoint")
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 {
			t.Fatalf("created keys = %v, want exactly one", created)
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "active" {
			t.Fatalf("key status = %q, %v, want still active: an unverified cleanup must not be claimed successful", status, ok)
		}
		if len(recorder.failures) != 1 {
			t.Fatalf("cleanup failures = %d, want exactly one explicit report: %v", len(recorder.failures), recorder.failures)
		}
		failure := recorder.failures[0]
		if !strings.Contains(failure, created[0]) {
			t.Errorf("cleanup failure does not identify the key: %q", failure)
		}
		if secret := maas.lastCreatedSecret(); secret != "" && strings.Contains(failure, secret) {
			t.Errorf("cleanup failure leaked the generated key value")
		}
	})

	t.Run("contradictory post-revocation validation keeps cleanup armed", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setValidateRevokedAsValid()
		err, recorder, _ := runLifecycle(t, config)
		if err == nil || !strings.Contains(err.Error(), "still valid") {
			t.Fatalf("lifecycle error = %v, want the contradictory-validation diagnostic", err)
		}
		message := err.Error()
		for _, want := range []string{"treated as active", "cleanup remains armed", "keys revoke"} {
			if !strings.Contains(message, want) {
				t.Errorf("contradictory-validation diagnostic missing %q", want)
			}
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 {
			t.Fatalf("created keys = %v, want exactly one", created)
		}
		if !strings.Contains(message, created[0]) {
			t.Errorf("contradictory-validation diagnostic does not identify the key")
		}
		if secret := maas.lastCreatedSecret(); secret != "" && strings.Contains(message, secret) {
			t.Errorf("contradictory-validation diagnostic leaked the generated key value")
		}
		// Cleanup stayed armed: both the lifecycle revoke and the cleanup
		// re-revoke reached the service, the re-revoke verified, and no
		// cleanup failure was reported.
		if count := revocationsOf(maas, created[0]); count != 2 {
			t.Fatalf("key %s revoked %d times, want the lifecycle revoke plus the armed cleanup re-revoke", created[0], count)
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "revoked" {
			t.Fatalf("key status = %q, %v, want revoked", status, ok)
		}
		if len(recorder.failures) != 0 {
			t.Fatalf("armed cleanup reported failures: %v", recorder.failures)
		}
	})

	t.Run("missing backend validity keeps cleanup armed", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.mu.Lock()
		maas.omitRevokedValidity = true
		maas.mu.Unlock()
		err, _, _ := runLifecycle(t, config)
		if err == nil || !strings.Contains(err.Error(), "invalid key validation response") {
			t.Fatal("missing backend validity was accepted or incorrectly classified")
		}
		created := maas.createdKeyIDs()
		if len(created) != 1 || revocationsOf(maas, created[0]) != 2 {
			t.Fatal("missing backend validity disarmed cleanup")
		}
	})

	t.Run("creation without a recoverable key id is reported honestly", func(t *testing.T) {
		config, maas, _ := newStack(t)
		maas.setCreateMode("missingID")
		err, recorder, _ := runLifecycle(t, config)
		if err == nil {
			t.Fatal("lifecycle unexpectedly succeeded without a key id")
		}
		if len(recorder.cleanups) != 0 {
			t.Error("cleanup was registered without a usable key id: it could revoke an unrelated resource")
		}
		message := err.Error()
		// The harness withholds creation stderr, so the CLI-level
		// confirmation diagnostic is asserted in the CLI suites; here the
		// harness-level reconciliation result is asserted.
		for _, want := range []string{"reconciliation revoked the uniquely matching key", "independently verified its revoked state", "enmaas-podman-harness-"} {
			if !strings.Contains(message, want) {
				t.Errorf("creation failure diagnostic missing %q", want)
			}
		}
		if !strings.Contains(message, config.Username) {
			t.Errorf("creation failure diagnostic missing the authorized caller identity for recovery")
		}
		if secret := maas.lastCreatedSecret(); secret != "" && strings.Contains(message, secret) {
			t.Errorf("creation failure diagnostic leaked the generated key value")
		}
		// The response carried no usable identifier, but the key is
		// recoverable by its unique generated name and verified caller
		// identity, so the harness reconciles and revokes it, with an
		// independent readback of the revoked state.
		created := maas.createdKeyIDs()
		if len(created) != 1 || revocationsOf(maas, created[0]) != 1 {
			t.Fatalf("reconciliation did not revoke the recoverable key: created = %v, revocations = %v", created, maas.revocations())
		}
		if status, ok := maas.keyStatus(created[0]); !ok || status != "revoked" {
			t.Fatalf("key status = %q, %v, want revoked", status, ok)
		}
		if maas.getReadbackCount() != 1 {
			t.Fatalf("readback requests = %d, want exactly one independent verification", maas.getReadbackCount())
		}
	})
}

// TestPodmanHarnessDiagnostics proves the harness's subprocess diagnostics
// are credential-safe even when the executed binary misbehaves: known
// credentials are redacted from embedded stderr, output that may carry a
// newly generated credential is withheld, malformed JSON is never embedded,
// and execution is bounded by a timeout.
func TestPodmanHarnessDiagnostics(t *testing.T) {
	config := podmanConfig{Binary: writePodmanFakeCLI(t, "exit 0"), Timeout: 10 * time.Second}

	t.Run("known argument credentials are redacted from stderr", func(t *testing.T) {
		config := config
		config.Binary = writePodmanFakeCLI(t, `echo "token sk-diagnostic-known-secret" >&2; exit 1`)
		_, err := runPodmanCLI(t, config, "--token", "sk-diagnostic-known-secret", "quota", "me")
		if err == nil {
			t.Fatal("command unexpectedly succeeded")
		}
		if strings.Contains(err.Error(), "sk-diagnostic-known-secret") {
			t.Error("diagnostic leaked the submitted token")
		}
		if !strings.Contains(err.Error(), "[redacted]") {
			t.Error("diagnostic does not show the redaction marker")
		}
	})

	t.Run("environment credentials are redacted from stderr", func(t *testing.T) {
		config := config
		config.Binary = writePodmanFakeCLI(t, `echo "credential $ENMAAS_TOKEN" >&2; exit 1`)
		_, err := runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": "sk-diagnostic-env-secret"}, "quota", "me")
		if err == nil {
			t.Fatal("command unexpectedly succeeded")
		}
		if strings.Contains(err.Error(), "sk-diagnostic-env-secret") {
			t.Error("diagnostic leaked the environment credential")
		}
	})

	t.Run("credential-bearing create output is withheld", func(t *testing.T) {
		config := config
		config.Binary = writePodmanFakeCLI(t, `echo "generated sk-diagnostic-create-secret" >&2; exit 1`)
		_, err := runPodmanCLI(t, config, "--json", "keys", "create", "--name", "diagnostic")
		if err == nil {
			t.Fatal("command unexpectedly succeeded")
		}
		if strings.Contains(err.Error(), "sk-diagnostic-create-secret") {
			t.Error("diagnostic leaked a generated credential from withheld stderr")
		}
		if !strings.Contains(err.Error(), "withheld") {
			t.Error("diagnostic does not state that stderr was withheld")
		}
	})

	t.Run("malformed JSON output is not embedded", func(t *testing.T) {
		config := config
		config.Binary = writePodmanFakeCLI(t, `printf '{"key":"sk-diagnostic-unknown-generated","id":"k1"'`)
		_, err := runPodmanJSON(t, config, "--json", "keys", "create", "--name", "diagnostic")
		if err == nil {
			t.Fatal("decoding unexpectedly succeeded")
		}
		if strings.Contains(err.Error(), "sk-diagnostic-unknown-generated") {
			t.Error("decoding diagnostic leaked an unknown generated credential")
		}
		if !strings.Contains(err.Error(), "output withheld") {
			t.Error("decoding diagnostic does not state that output was withheld")
		}
	})

	t.Run("file-based credentials are redacted from stderr", func(t *testing.T) {
		config := config
		// The fake CLI prints the key credential file's contents to stderr,
		// exactly what a misbehaving binary must never be able to leak
		// through a harness diagnostic.
		config.Binary = writePodmanFakeCLI(t, `for last; do :; done; cat "$last" >&2; exit 1`)
		key := "sk-diagnostic-file-based-secret"
		keyFile := writeKeyCredentialFile(t, key)
		_, err := runPodmanCLI(t, config, "--json", "keys", "validate", "--key-file", keyFile)
		if err == nil {
			t.Fatal("command unexpectedly succeeded")
		}
		if strings.Contains(err.Error(), key) {
			t.Error("diagnostic leaked the file-based API key from captured stderr")
		}
		if !strings.Contains(err.Error(), "[redacted]") {
			t.Error("diagnostic does not show the redaction marker")
		}
	})

	t.Run("an unreadable key file withholds stderr", func(t *testing.T) {
		config := config
		config.Binary = writePodmanFakeCLI(t, `echo captured-stderr-marker >&2; exit 1`)
		_, err := runPodmanCLI(t, config, "--json", "keys", "validate", "--key-file", "/nonexistent/api-key")
		if err == nil {
			t.Fatal("command unexpectedly succeeded")
		}
		if strings.Contains(err.Error(), "captured-stderr-marker") {
			t.Error("diagnostic embedded stderr whose key file could not be read back for redaction")
		}
		if !strings.Contains(err.Error(), "withheld") {
			t.Error("diagnostic does not state that stderr was withheld")
		}
	})

	t.Run("subprocess execution is bounded", func(t *testing.T) {
		config := config
		config.Binary = writePodmanFakeCLI(t, "exec sleep 30")
		config.Timeout = 500 * time.Millisecond
		started := time.Now()
		_, err := runPodmanCLI(t, config, "health")
		if err == nil {
			t.Fatal("command unexpectedly succeeded")
		}
		if !strings.Contains(err.Error(), "exceeded") {
			t.Errorf("diagnostic = %v, want the execution bound", err)
		}
		if elapsed := time.Since(started); elapsed > 10*time.Second {
			t.Fatalf("bounded command took %s to fail", elapsed)
		}
	})
}

// TestPodmanHarnessNegativeClassification proves the failure classifier
// behind the negative controls distinguishes the expected rejections from
// unrelated failures, so a timeout or an incorrect route cannot satisfy a
// security control.
func TestPodmanHarnessNegativeClassification(t *testing.T) {
	binary := buildPodmanTestBinary(t)
	maas := newPodmanMaasFixture(t)
	authority := newPodmanGatewayAuthority(t)
	gatewayFixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
	gateway := startPodmanGatewayTLS(t, authority, gatewayFixture, "127.0.0.1", "localhost")
	metering := newPodmanMeteringFixture(t)

	// A deployment that enforces authorization after the session instead of
	// at login: the downstream fixture accepts any Origin and any key at
	// login and rejects the quota summary with 403. The login security
	// controls must not accept that downstream rejection as their evidence.
	downstreamFixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
	downstreamFixture.setDownstreamRejection()
	downstreamGateway := startPodmanGatewayTLS(t, authority, downstreamFixture, "127.0.0.1", "localhost")

	// The alternative rejection contract: login answers 403 and echoes the
	// submitted key, which the CLI redacts from its error output.
	echoFixture := newPodmanGatewayFixture(t, authority.origin, "podman-harness@example.com")
	echoFixture.setEchoRejectedKey(true)
	echoGateway := startPodmanGatewayTLS(t, authority, echoFixture, "127.0.0.1", "localhost")

	config := podmanConfig{
		Binary:      binary,
		GatewayURL:  gateway.URL,
		MeteringURL: metering.server.URL,
		MaasURL:     maas.server.URL,
		CAFile:      authority.caFile,
		Origin:      authority.origin,
		Username:    "podman-harness@example.com",
		Groups:      []string{"GE"},
	}
	credentials := map[string]string{"ENMAAS_TOKEN": "sk-classification-session-key"}

	// A closed port for the connection-refused control.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("open listener: %v", err)
	}
	refusedURL := "http://" + listener.Addr().String()
	listener.Close()

	cases := []struct {
		name string
		run  func() error
		want func(class podmanFailureClass) bool
	}{
		{
			name: "TLS verification failure",
			run: func() error {
				_, err := runPodmanCLIEnv(t, config, credentials, "--json", "--server", config.GatewayURL, "--origin", config.Origin, "quota", "me")
				return err
			},
			want: func(class podmanFailureClass) bool { return class.TLS && !class.Connection && class.Status == 0 },
		},
		{
			name: "connection refused",
			run: func() error {
				_, err := runPodmanCLIEnv(t, config, credentials, "--json", "--server", refusedURL, "--origin", config.Origin, "quota", "me")
				return err
			},
			want: func(class podmanFailureClass) bool { return class.Connection && !class.TLS && class.Status == 0 },
		},
		{
			name: "HTTP 403 from the login Origin contract",
			run: func() error {
				_, err := runPodmanCLIEnv(t, config, credentials, "--json", "--server", config.GatewayURL, "--origin", "https://wrong-origin.invalid:8443", "--ca-file", config.CAFile, "quota", "me")
				return err
			},
			want: func(class podmanFailureClass) bool {
				return class.Status == 403 && class.Path == "/login" && !class.TLS
			},
		},
		{
			name: "HTTP 404 from the gateway route contract",
			run: func() error {
				_, err := runPodmanCLI(t, config, "--json", "--server", config.GatewayURL, "--ca-file", config.CAFile, "health")
				return err
			},
			want: func(class podmanFailureClass) bool { return class.Status == 404 && class.Path == "/health" },
		},
		{
			name: "HTTP 500 identity rejection",
			run: func() error {
				_, err := runPodmanCLI(t, config, "--json", "--server", config.MaasURL, "--username", config.Username, "keys", "config")
				return err
			},
			want: func(class podmanFailureClass) bool { return class.Status == 500 && !class.TLS && !class.Connection },
		},
		{
			name: "login rejection without a session cookie",
			run: func() error {
				_, err := runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": "enmaas-podman-harness-rejected-key"}, "--json", "--server", config.GatewayURL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
				return err
			},
			want: func(class podmanFailureClass) bool { return class.LoginRejected && class.Status == 0 && !class.TLS },
		},
		{
			name: "downstream quota 403 after an unenforced login",
			run: func() error {
				_, err := runPodmanCLIEnv(t, config, credentials, "--json", "--server", downstreamGateway.URL, "--origin", "", "--ca-file", config.CAFile, "quota", "me")
				return err
			},
			want: func(class podmanFailureClass) bool {
				return class.Status == 403 && class.Path == "/api/v1/me/usage/summary" && !class.LoginRejected
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			class := classifyPodmanFailure(tc.run())
			if !tc.want(class) {
				t.Fatalf("failure class = %+v, want the expected classification", class)
			}
		})
	}

	// Discrimination: a representative unrelated failure must not satisfy
	// any other control's expectation.
	t.Run("unrelated failures do not satisfy other controls", func(t *testing.T) {
		class := classifyPodmanFailure(cases[1].run()) // connection refused
		if class.TLS || class.Status != 0 {
			t.Fatalf("connection refusal classified as %+v; it must not satisfy the TLS or HTTP controls", class)
		}
		class = classifyPodmanFailure(cases[0].run()) // TLS failure
		if class.Connection || class.Status != 0 || class.LoginRejected {
			t.Fatalf("TLS failure classified as %+v; it must not satisfy the connection, HTTP, or login controls", class)
		}
		class = classifyPodmanFailure(cases[3].run()) // 404
		if class.Status == 403 || class.TLS {
			t.Fatalf("route 404 classified as %+v; it must not satisfy the Origin or TLS controls", class)
		}
	})

	t.Run("downstream quota 403 cannot satisfy the login controls", func(t *testing.T) {
		// Without the required Origin, the downstream fixture lets the login
		// succeed and the quota summary rejects the session with 403.
		withoutOrigin := func() error {
			_, err := runPodmanCLIEnv(t, config, credentials, "--json", "--server", downstreamGateway.URL, "--origin", "", "--ca-file", config.CAFile, "quota", "me")
			return err
		}
		if err := withoutOrigin(); isPodmanLoginOriginRejection(err) {
			t.Error("a downstream quota 403 satisfied the login Origin control")
		}
		// An unknown key accepted at login and rejected downstream must not
		// satisfy the login rejection control either.
		withUnknownKey := func() error {
			_, err := runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": "enmaas-podman-harness-rejected-key"}, "--json", "--server", downstreamGateway.URL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
			return err
		}
		if err := withUnknownKey(); isPodmanLoginRejection(err) {
			t.Error("a downstream quota 403 after an accepted unknown key satisfied the login rejection control")
		}
		// Positive controls: the genuine login rejections are recognized.
		genuineOriginRejection := func() error {
			_, err := runPodmanCLIEnv(t, config, credentials, "--json", "--server", config.GatewayURL, "--origin", "https://wrong-origin.invalid:8443", "--ca-file", config.CAFile, "quota", "me")
			return err
		}
		if err := genuineOriginRejection(); !isPodmanLoginOriginRejection(err) {
			t.Errorf("the genuine login Origin rejection was not recognized: %v", err)
		}
		genuineKeyRejection := func() error {
			_, err := runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": "enmaas-podman-harness-rejected-key"}, "--json", "--server", config.GatewayURL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
			return err
		}
		if err := genuineKeyRejection(); !isPodmanLoginRejection(err) {
			t.Errorf("the published login rejection was not recognized: %v", err)
		}
		// The alternative rejection contract: HTTP 403 from /login with the
		// authentication-rejection diagnostic (the key redacted by the CLI).
		alternativeKeyRejection := func() error {
			_, err := runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": "enmaas-podman-harness-rejected-key"}, "--json", "--server", echoGateway.URL, "--origin", config.Origin, "--ca-file", config.CAFile, "quota", "me")
			return err
		}
		if err := alternativeKeyRejection(); !isPodmanLoginRejection(err) {
			t.Errorf("the alternative fixture's login rejection was not recognized: %v", err)
		}
		// An Origin rejection from the same endpoint carries a different
		// diagnostic and must not satisfy the rejected-key control.
		if err := genuineOriginRejection(); isPodmanLoginRejection(err) {
			t.Error("a login Origin rejection satisfied the rejected-key control")
		}
		// The published diagnostic accompanied by an unrelated transport
		// failure must not satisfy the control either.
		combined := fmt.Errorf("execute request: POST https://gw/login: connection failed; login response did not set a metering_session session cookie")
		if isPodmanLoginRejection(combined) {
			t.Error("a transport failure accompanying the session-cookie diagnostic satisfied the rejected-key control")
		}
	})
}

// buildPodmanTestBinary compiles a throwaway binary from the current source
// so local validation never depends on a stale dist/enmaas.
func buildPodmanTestBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "enmaas")
	command := exec.Command("go", "build", "-o", binary, "./cmd/enmaas")
	command.Dir = ".."
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build test binary: %v\n%s", err, output)
	}
	return binary
}

// writePodmanFakeCLI writes a throwaway executable that emulates diagnostic
// shapes a faithful CLI must never produce, so the harness's own redaction
// can be tested without relying on production behavior.
func writePodmanFakeCLI(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "enmaas-fake")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write fake CLI: %v", err)
	}
	return path
}

// podmanCleanupRecorder captures cleanup registration and error reporting
// from runPodmanKeyLifecycle so cleanup-failure regressions can assert the
// reported outcome without failing the whole suite.
type podmanCleanupRecorder struct {
	*testing.T
	mu       sync.Mutex
	failures []string
	cleanups []func()
}

func (recorder *podmanCleanupRecorder) Helper() {}

func (recorder *podmanCleanupRecorder) Log(_ ...any) {}

func (recorder *podmanCleanupRecorder) Logf(_ string, _ ...any) {}

func (recorder *podmanCleanupRecorder) Error(arguments ...any) {
	recorder.Errorf("%s", fmt.Sprint(arguments...))
}

func (recorder *podmanCleanupRecorder) Errorf(format string, arguments ...any) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.failures = append(recorder.failures, fmt.Sprintf(format, arguments...))
}

func (recorder *podmanCleanupRecorder) Fatal(arguments ...any) {
	recorder.Fatalf("%s", fmt.Sprint(arguments...))
}

func (recorder *podmanCleanupRecorder) Fatalf(format string, arguments ...any) {
	panic(fmt.Sprintf(format, arguments...))
}

func (recorder *podmanCleanupRecorder) Cleanup(action func()) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.cleanups = append(recorder.cleanups, action)
}

func (recorder *podmanCleanupRecorder) runCleanups() {
	recorder.mu.Lock()
	actions := append([]func(){}, recorder.cleanups...)
	recorder.mu.Unlock()
	for _, action := range actions {
		action()
	}
}

// podmanGatewayAuthority generates a private CA, signs gateway leaf
// certificates, the management origin, and the CA PEM file path.
type podmanGatewayAuthority struct {
	caFile string
	caKey  *ecdsa.PrivateKey
	ca     *x509.Certificate
	origin string
}

func newPodmanGatewayAuthority(t *testing.T) *podmanGatewayAuthority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "Podman Harness Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	authority := &podmanGatewayAuthority{
		caKey:  key,
		ca:     certificate,
		origin: "https://podman-harness.example.com:8443",
	}
	authority.caFile = writePodmanTempFile(t, "ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	return authority
}

// issue signs a gateway leaf certificate for the given hostnames.
func (authority *podmanGatewayAuthority) issue(t *testing.T, hostnames ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "podman-gateway"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, hostname := range hostnames {
		if ip := net.ParseIP(hostname); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, hostname)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, authority.ca, &key.PublicKey, authority.caKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// startPodmanGatewayTLS starts an HTTPS gateway fixture.
func startPodmanGatewayTLS(t *testing.T, authority *podmanGatewayAuthority, handler http.Handler, hostnames ...string) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{authority.issue(t, hostnames...)}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// writePodmanFixtureJSON writes a JSON response with standard encoding.
func writePodmanFixtureJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

// podmanMeteringFixture models the private PriceTag metering listener of the
// selected deployment: plain HTTP reached through approved SSH-local
// forwarding, health and readiness answering with an empty successful body,
// and no credential expected on either endpoint.
type podmanMeteringFixture struct {
	server           *httptest.Server
	mu               sync.Mutex
	sawAuthorization bool
}

func newPodmanMeteringFixture(t *testing.T) *podmanMeteringFixture {
	fixture := &podmanMeteringFixture{}
	fixture.server = httptest.NewServer(fixture)
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (fixture *podmanMeteringFixture) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	fixture.mu.Lock()
	sawAuthorization := request.Header.Get("Authorization") != ""
	fixture.sawAuthorization = fixture.sawAuthorization || sawAuthorization
	fixture.mu.Unlock()

	switch request.URL.Path {
	case "/health", "/ready":
		if request.Header.Get("Authorization") != "" {
			// The health endpoints are unauthenticated: a bearer credential
			// reaching them is a harness failure, not a contract.
			http.Error(writer, "unexpected credential on unauthenticated endpoint", http.StatusUnauthorized)
			return
		}
		// The published metering answers health and readiness with an empty
		// successful body; readiness fails closed with 503 when unhealthy.
		writer.WriteHeader(http.StatusOK)
	default:
		http.Error(writer, "not found", http.StatusNotFound)
	}
}

func (fixture *podmanMeteringFixture) requireNoAuthorization(t *testing.T) {
	t.Helper()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.sawAuthorization {
		t.Error("a bearer credential reached the unauthenticated health endpoints")
	}
}

// podmanGatewayFixture models the public HTTPS gateway of the selected
// deployment. Only allowlisted dashboard routes pass — the login and the
// quota summary — and every other path, including /health and /ready,
// receives the gateway's static 404. Login enforces the management Origin,
// issues the named metering_session cookie, and rejects unknown keys the way
// the published metering does (a redirect without a session cookie); the
// echo mode models the OpenShift-lineage rejection that echoes the submitted
// key, which exercises the CLI's own credential redaction. Quota requests
// authenticate with the session cookie alone. The real gateway's dashboard
// chain also strips Authorization and identity headers; the fixture rejects
// them instead, which fails louder if a credential is ever sent.
type podmanGatewayFixture struct {
	origin              string
	username            string
	mu                  sync.Mutex
	sawAuthorization    bool
	echoRejectedKey     bool
	summaryMode         string // "" (not registered, the published contract), "omit", "zero"
	failSummary         bool
	downstreamRejection bool
}

func newPodmanGatewayFixture(t *testing.T, origin, username string) *podmanGatewayFixture {
	return &podmanGatewayFixture{origin: origin, username: username}
}

func (fixture *podmanGatewayFixture) setSummaryMode(mode string) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.summaryMode = mode
}

func (fixture *podmanGatewayFixture) setEchoRejectedKey(enabled bool) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.echoRejectedKey = enabled
}

func (fixture *podmanGatewayFixture) failNextSummary() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.failSummary = true
}

// setDownstreamRejection models a deployment that enforces authorization
// after the session instead of at login: the Origin check is skipped, any
// api_key is accepted, and the quota summary rejects the request with 403.
// The Origin and rejected-key controls must not accept this as evidence of a
// login rejection.
func (fixture *podmanGatewayFixture) setDownstreamRejection() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.downstreamRejection = true
}

func (fixture *podmanGatewayFixture) requireNoAuthorization(t *testing.T) {
	t.Helper()
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.sawAuthorization {
		t.Error("a bearer credential reached a session-authenticated endpoint")
	}
}

func (fixture *podmanGatewayFixture) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	fixture.mu.Lock()
	sawAuthorization := request.Header.Get("Authorization") != ""
	fixture.sawAuthorization = fixture.sawAuthorization || sawAuthorization
	echoRejectedKey := fixture.echoRejectedKey
	summaryMode := fixture.summaryMode
	downstreamRejection := fixture.downstreamRejection
	fixture.mu.Unlock()

	switch request.URL.Path {
	case "/login":
		// The published login contract: same-origin enforcement, an api_key
		// form field validated against MaaS, a redirect without a session
		// cookie for unknown keys, and the metering_session cookie on
		// success. The downstream-rejection mode skips the enforcement to
		// model a deployment that authorizes after the session instead.
		if !downstreamRejection && request.Header.Get("Origin") != fixture.origin {
			http.Error(writer, "same-origin request required", http.StatusForbidden)
			return
		}
		if err := request.ParseForm(); err != nil {
			http.Error(writer, "invalid login form", http.StatusBadRequest)
			return
		}
		apiKey := request.Form.Get("api_key")
		if apiKey == "" {
			http.Redirect(writer, request, "/login?error=invalid", http.StatusFound)
			return
		}
		if !downstreamRejection && strings.Contains(apiKey, "rejected") {
			if echoRejectedKey {
				// OpenShift-lineage rejection that echoes the submitted key:
				// the CLI must redact it from its error output.
				http.Error(writer, fmt.Sprintf("authentication failed for key %s", apiKey), http.StatusForbidden)
				return
			}
			http.Redirect(writer, request, "/login?error=invalid", http.StatusFound)
			return
		}
		http.SetCookie(writer, &http.Cookie{Name: "lb-route", Value: "routing"})
		http.SetCookie(writer, &http.Cookie{Name: "metering_session", Value: "podman-session-value"})
		http.Redirect(writer, request, "/dashboard", http.StatusFound)
	case "/api/v1/me/usage/summary":
		if request.Header.Get("Authorization") != "" {
			http.Error(writer, "session endpoints take no bearer credential", http.StatusUnauthorized)
			return
		}
		// Session authentication uses the named cookie alone; the published
		// service redirects unauthenticated requests to the login page.
		if request.Header.Get("Cookie") != "metering_session=podman-session-value" {
			http.Redirect(writer, request, "/login", http.StatusFound)
			return
		}
		// The forced summary failure is consumed by the first summary
		// request only, after the session cookie has been established.
		fixture.mu.Lock()
		failSummary := fixture.failSummary
		fixture.failSummary = false
		fixture.mu.Unlock()
		if downstreamRejection {
			writePodmanFixtureJSON(writer, http.StatusForbidden, map[string]string{"error": "downstream session rejection"})
			return
		}
		if failSummary {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "forced summary failure"})
			return
		}
		quota := map[string]any{
			"username":           fixture.username,
			"enforced":           true,
			"exempt":             false,
			"base_usd":           0,
			"limit_usd":          100,
			"spent_usd":          25,
			"base_tokens":        0,
			"month":              "2026-11",
			"month_ends":         "2026-12-01T00:00:00Z",
			"denials_this_month": 0,
		}
		switch summaryMode {
		case "omit":
			// The optional token_limit is absent: the CLI must omit it too.
		case "zero":
			quota["token_limit"] = 0
		default:
			// The published deployment line does not register the quota
			// summary route; the gateway routes the path but the metering
			// answers with the standard 404.
			http.NotFound(writer, request)
			return
		}
		writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{"quota": quota})
	default:
		// The verified gateway allowlist rejects every other route with its
		// static response, before any routing.
		http.Error(writer, "Route not available", http.StatusNotFound)
	}
}

// podmanMaasFixture models the private MaaS listener of the selected
// deployment: strict identity headers on management routes (500
// AUTH_FAILURE on partial identity), an empty list when no identity is
// supplied to search, ownership-enforced cross-user rejection (403 for a
// non-admin), and a validate endpoint without identity requirements. Toggle
// methods force the failure shapes the cleanup regressions need.
type podmanMaasFixture struct {
	server                  *httptest.Server
	mu                      sync.Mutex
	keys                    map[string]maasFixtureKey
	revoked                 []string
	failSearch              bool
	failGet                 bool
	failRevoke              bool
	failNextRevoke          bool
	badRevoke               bool
	validateRevokedAsValid  bool
	omitRevokedValidity     bool
	createMode              string
	duplicateSearchName     bool
	searchPaginationMode    string // "", "hasMore", "missing", "malformed", "leakForeign", "blankId", "noResults"
	readbackMode            string // "", "active", "fail"
	getReadbacks            []string
	lastCreatedKeyValueName string
	lastSecret              string
	next                    int
}

type maasFixtureKey struct {
	id       string
	name     string
	username string
	status   string
	key      string
}

// maasFixtureAdminGroups are the groups this fixture treats as authorized to
// search another user's keys. The harness configures a non-admin caller, so
// the cross-user scenario exercises the ownership rejection.
var maasFixtureAdminGroups = map[string]bool{"admin": true}

func newPodmanMaasFixture(t *testing.T) *podmanMaasFixture {
	fixture := &podmanMaasFixture{keys: map[string]maasFixtureKey{}}
	fixture.server = httptest.NewServer(fixture)
	t.Cleanup(fixture.server.Close)
	return fixture
}

func (fixture *podmanMaasFixture) failNextSearch() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.failSearch = true
}

func (fixture *podmanMaasFixture) failNextGet() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.failGet = true
}

func (fixture *podmanMaasFixture) setRevokeFailure(enabled bool) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.failRevoke = enabled
}

func (fixture *podmanMaasFixture) setBadRevokeResponse() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.badRevoke = true
}

// setValidateRevokedAsValid makes the validate endpoint contradict the
// revoke endpoint: a revoked key still reports valid, the contradictory
// backend the R3 regression reproduces.
func (fixture *podmanMaasFixture) setValidateRevokedAsValid() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.validateRevokedAsValid = true
}

func (fixture *podmanMaasFixture) setCreateMode(mode string) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.createMode = mode
}

func (fixture *podmanMaasFixture) revocations() []string {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return append([]string(nil), fixture.revoked...)
}

func (fixture *podmanMaasFixture) createdKeyIDs() []string {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	ids := make([]string, 0, len(fixture.keys))
	for id := range fixture.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (fixture *podmanMaasFixture) keyStatus(id string) (string, bool) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	key, ok := fixture.keys[id]
	return key.status, ok
}

// seedKey inserts a pre-existing fixture key owned by the given caller,
// simulating unrelated or foreign state created outside the current run.
func (fixture *podmanMaasFixture) seedKey(id, name, username string) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.keys[id] = maasFixtureKey{id: id, name: name, username: username, status: "active"}
}

// setDuplicateSearchName makes the search response report every entry
// matching the most recently created key name twice, simulating an
// ambiguous reconciliation match.
func (fixture *podmanMaasFixture) setDuplicateSearchName() {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.duplicateSearchName = true
}

// setSearchPaginationMode controls the pagination metadata and record
// leakage of the search response for reconciliation coverage.
func (fixture *podmanMaasFixture) setSearchPaginationMode(mode string) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.searchPaginationMode = mode
}

// setReadbackMode controls the keys-get response after a reconciliation
// revocation: "active" contradicts the acknowledgement, "fail" errors.
func (fixture *podmanMaasFixture) setReadbackMode(mode string) {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	fixture.readbackMode = mode
}

func (fixture *podmanMaasFixture) getReadbackCount() int {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return len(fixture.getReadbacks)
}

func (fixture *podmanMaasFixture) lastCreatedName() string {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return fixture.lastCreatedKeyValueName
}

func (fixture *podmanMaasFixture) lastCreatedSecret() string {
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	return fixture.lastSecret
}

func maasFixtureGroups(request *http.Request) []string {
	raw := request.Header.Get("X-MaaS-Group")
	if raw == "" {
		return nil
	}
	var groups []string
	if err := json.Unmarshal([]byte(raw), &groups); err != nil {
		return nil
	}
	return groups
}

func maasFixtureIsAdmin(groups []string) bool {
	for _, group := range groups {
		if maasFixtureAdminGroups[group] {
			return true
		}
	}
	return false
}

func (fixture *podmanMaasFixture) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	username := request.Header.Get("X-MaaS-Username")
	group := request.Header.Get("X-MaaS-Group")

	writer.Header().Set("Content-Type", "application/json")
	switch {
	case request.Method == http.MethodPost && request.URL.Path == "/v1/api-keys":
		if username == "" || group == "" {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "Exception thrown while generating token", "exceptionCode": "AUTH_FAILURE"})
			return
		}
		var create struct {
			Name      string `json:"name"`
			ExpiresIn string `json:"expiresIn"`
		}
		if err := json.NewDecoder(request.Body).Decode(&create); err != nil {
			http.Error(writer, "invalid create request", http.StatusBadRequest)
			return
		}
		fixture.mu.Lock()
		fixture.next++
		id := fmt.Sprintf("podman-key-%d", fixture.next)
		secret := fmt.Sprintf("sk-podman-secret-%d", fixture.next)
		fixture.lastSecret = secret
		fixture.lastCreatedKeyValueName = create.Name
		fixture.keys[id] = maasFixtureKey{id: id, name: create.Name, username: username, status: "active", key: secret}
		createMode := fixture.createMode
		fixture.mu.Unlock()
		response := map[string]any{
			"keyPrefix":    "sk-podman",
			"id":           id,
			"name":         create.Name,
			"subscription": "",
			"createdAt":    "2026-11-26T12:00:00Z",
			"ephemeral":    false,
		}
		switch createMode {
		case "missingKey":
			// The key value is absent: the CLI rejects the response as an
			// unconfirmed mutation, and the harness reports the recovery
			// procedure rather than acting on unconfirmed data.
		case "missingID":
			// No usable ID is recoverable: the creation outcome is
			// uncertain and the harness must report it honestly.
			delete(response, "id")
			response["key"] = secret
		default:
			response["key"] = secret
		}
		writePodmanFixtureJSON(writer, http.StatusCreated, response)
	case request.Method == http.MethodPost && request.URL.Path == "/v1/api-keys/search":
		fixture.mu.Lock()
		failSearch := fixture.failSearch
		fixture.failSearch = false
		fixture.mu.Unlock()
		if failSearch {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "forced search failure"})
			return
		}
		if username != "" && group == "" {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "Exception thrown while generating token", "exceptionCode": "AUTH_FAILURE"})
			return
		}
		if username == "" {
			writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{"object": "list", "data": []any{}, "has_more": false})
			return
		}
		var search struct {
			Filters struct {
				Username string `json:"username"`
			} `json:"filters"`
		}
		if err := json.NewDecoder(request.Body).Decode(&search); err != nil {
			http.Error(writer, "invalid search request", http.StatusBadRequest)
			return
		}
		target := search.Filters.Username
		if target == "" {
			target = username
		}
		if target != username && !maasFixtureIsAdmin(maasFixtureGroups(request)) {
			writePodmanFixtureJSON(writer, http.StatusForbidden, map[string]string{"error": "non-admin users can only search their own API keys"})
			return
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		data := make([]map[string]any, 0, len(fixture.keys))
		var duplicate map[string]any
		for _, id := range fixture.sortedKeyIDs() {
			key := fixture.keys[id]
			if key.username != target {
				continue
			}
			entry := map[string]any{
				"id": key.id, "name": key.name, "username": key.username,
				"subscription": "", "tenant": "t",
				"creationDate": "2026-11-26T12:00:00Z", "status": key.status, "ephemeral": false,
			}
			data = append(data, entry)
			// fixture.mu is already held here: read the tracked field
			// directly rather than the locking accessor.
			if fixture.duplicateSearchName && key.name == fixture.lastCreatedKeyValueName {
				clone := make(map[string]any, len(entry))
				for field, value := range entry {
					clone[field] = value
				}
				clone["id"] = "ambiguous-" + key.id
				duplicate = clone
			}
		}
		if duplicate != nil {
			data = append(data, duplicate)
		}
		if fixture.searchPaginationMode == "leakForeign" && fixture.lastCreatedKeyValueName != "" {
			// Simulate a server that returns a foreign record carrying the
			// current run's exact generated name into the caller-scoped
			// listing, so the reconciliation logic itself must apply the
			// ownership check rather than relying on server-side filtering.
			data = append(data, map[string]any{
				"id": "leaked-foreign-id", "name": fixture.lastCreatedKeyValueName, "username": "someone-else",
				"subscription": "", "tenant": "t",
				"creationDate": "2026-11-26T12:00:00Z", "status": "active", "ephemeral": false,
			})
		}
		if fixture.searchPaginationMode == "blankId" {
			// Return the run's key with an unusable whitespace-padded
			// identifier, so the identifier check is exercised before any
			// revocation.
			for index := range data {
				if data[index]["name"] == fixture.lastCreatedKeyValueName {
					data[index] = map[string]any{
						"id": "  ", "name": data[index]["name"], "username": data[index]["username"],
						"subscription": "", "tenant": "t",
						"creationDate": "2026-11-26T12:00:00Z", "status": "active", "ephemeral": false,
					}
				}
			}
		}
		if fixture.searchPaginationMode == "noResults" {
			data = make([]map[string]any, 0)
		}
		if fixture.searchPaginationMode == "foreignOnly" && fixture.lastCreatedKeyValueName != "" {
			// Only a foreign record carrying the run's exact name is
			// returned, so the ownership check is the sole guard.
			data = []map[string]any{{
				"id": "leaked-foreign-id", "name": fixture.lastCreatedKeyValueName, "username": "someone-else",
				"subscription": "", "tenant": "t",
				"creationDate": "2026-11-26T12:00:00Z", "status": "active", "ephemeral": false,
			}}
		}
		response := map[string]any{"object": "list", "data": data}
		switch fixture.searchPaginationMode {
		case "hasMore":
			response["has_more"] = true
		case "missing":
			// has_more deliberately omitted
		case "malformed":
			response["has_more"] = "yes"
		case "null":
			response["has_more"] = nil
		default:
			response["has_more"] = false
		}
		writePodmanFixtureJSON(writer, http.StatusOK, response)
	case request.Method == http.MethodGet && request.URL.Path == "/v1/api-keys/config":
		if username == "" || group == "" {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "Exception thrown while generating token", "exceptionCode": "AUTH_FAILURE"})
			return
		}
		writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{"max_expiration_days": 90, "ephemeral_max_expiration": "1h0m0s"})
	case request.Method == http.MethodPost && request.URL.Path == "/internal/v1/api-keys/validate":
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "read validation body", http.StatusBadRequest)
			return
		}
		var validation struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(body, &validation); err != nil {
			http.Error(writer, "invalid validation body", http.StatusBadRequest)
			return
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		for id, key := range fixture.keys {
			if key.key == validation.Key {
				if key.status == "revoked" && fixture.omitRevokedValidity {
					writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{})
					return
				}
				valid := key.status == "active" || (fixture.validateRevokedAsValid && key.status == "revoked")
				writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{"valid": valid, "keyId": id, "username": key.username})
				return
			}
		}
		writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{"valid": false, "reason": "key not found"})
	case request.Method == http.MethodGet && strings.HasPrefix(request.URL.Path, "/v1/api-keys/"):
		if username == "" || group == "" {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "Exception thrown while generating token", "exceptionCode": "AUTH_FAILURE"})
			return
		}
		fixture.mu.Lock()
		failGet := fixture.failGet
		fixture.failGet = false
		fixture.mu.Unlock()
		if failGet {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "forced get failure"})
			return
		}
		id := strings.TrimPrefix(request.URL.Path, "/v1/api-keys/")
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.getReadbacks = append(fixture.getReadbacks, id)
		if key, ok := fixture.keys[id]; ok {
			status := key.status
			if fixture.readbackMode == "active" && status == "revoked" {
				// Contradict the revocation acknowledgement.
				status = "active"
			}
			if fixture.readbackMode == "fail" {
				writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "forced readback failure"})
				return
			}
			writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{
				"id": key.id, "name": key.name, "username": key.username,
				"subscription": "", "tenant": "t",
				"creationDate": "2026-11-26T12:00:00Z", "status": status, "ephemeral": false,
			})
			return
		}
		writePodmanFixtureJSON(writer, http.StatusNotFound, map[string]string{"error": "API key not found"})
	case request.Method == http.MethodDelete && strings.HasPrefix(request.URL.Path, "/v1/api-keys/"):
		if username == "" || group == "" {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "Exception thrown while generating token", "exceptionCode": "AUTH_FAILURE"})
			return
		}
		id := strings.TrimPrefix(request.URL.Path, "/v1/api-keys/")
		fixture.mu.Lock()
		failRevoke := fixture.failRevoke || fixture.failNextRevoke
		fixture.failNextRevoke = false
		badRevoke := fixture.badRevoke
		fixture.badRevoke = false
		key, ok := fixture.keys[id]
		fixture.mu.Unlock()
		if !ok {
			writePodmanFixtureJSON(writer, http.StatusNotFound, map[string]string{"error": "API key not found"})
			return
		}
		if failRevoke {
			writePodmanFixtureJSON(writer, http.StatusInternalServerError, map[string]string{"error": "forced revoke failure"})
			return
		}
		fixture.mu.Lock()
		if !badRevoke {
			key.status = "revoked"
			fixture.keys[id] = key
			fixture.revoked = append(fixture.revoked, id)
		}
		fixture.mu.Unlock()
		status := key.status
		if badRevoke {
			// The revoke exits successfully but the response does not
			// confirm revocation; the harness must not accept it.
			status = "active"
		}
		writePodmanFixtureJSON(writer, http.StatusOK, map[string]any{
			"id": key.id, "name": key.name, "username": key.username,
			"subscription": "", "tenant": "t",
			"creationDate": "2026-11-26T12:00:00Z", "status": status, "ephemeral": false,
		})
	default:
		http.Error(writer, "not found", http.StatusNotFound)
	}
}

func (fixture *podmanMaasFixture) sortedKeyIDs() []string {
	ids := make([]string, 0, len(fixture.keys))
	for id := range fixture.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
