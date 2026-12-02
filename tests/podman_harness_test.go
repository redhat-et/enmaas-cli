package tests

// Podman integration harness: the configuration, CLI runner, failure
// classification, and scenario functions shared by the opt-in live entry
// point (tests/podman_live_test.go, built only with the "podman" tag) and
// the local fixture validation (tests/podman_local_test.go, which runs in
// ordinary go test ./... runs).
//
// The scenarios model the selected EnMaaS Mini deployment (enmaas-mini at
// ecbd5a8 with the default published images): a public HTTPS gateway on 8443
// behind a private CA that only routes allowlisted dashboard routes, a
// private MaaS listener, and a private PriceTag metering listener whose
// health endpoints answer with an empty body. See docs/capability-matrix.md
// for the verified deployment profiles and qualification boundaries.
//
// The scenario functions execute the compiled enmaas binary against
// explicitly configured service URLs. They never discover infrastructure,
// never read shell EnMaaS credentials, and never contact OpenShift. Passing
// the local fixture validation proves the harness behaves correctly; it does
// NOT establish compatibility with a real Podman deployment.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// podmanDefaultCommandTimeout bounds every harness subprocess so a failed
// command or cleanup operation cannot hang a live run indefinitely.
const podmanDefaultCommandTimeout = 90 * time.Second

// podmanConfig carries every setting the harness accepts. Values come from
// environment variables for live execution, or are constructed in-process
// for local fixture validation. No defaults point at any real environment.
type podmanConfig struct {
	Binary         string        // compiled enmaas binary
	GatewayURL     string        // public management HTTPS endpoint (login, quota sessions)
	MeteringURL    string        // private PriceTag metering endpoint (health, readiness)
	MaasURL        string        // private MaaS API endpoint (key lifecycle)
	CAFile         string        // PEM bundle for the gateway's private CA
	WrongCAFile    string        // optional PEM bundle expected NOT to validate
	Origin         string        // management origin for session authentication
	Username       string        // authorized synthetic caller username
	Groups         []string      // authorized synthetic caller groups
	AllowMutations bool          // explicit opt-in for resource-creating scenarios
	Timeout        time.Duration // per-command subprocess bound; zero uses the default
}

// loadPodmanConfig reads the harness configuration from environment
// variables only. It deliberately does not read any ENMAAS_* variable used
// by the CLI itself.
func loadPodmanConfig() podmanConfig {
	return podmanConfig{
		Binary:         envOr("ENMAAS_BIN", "../dist/enmaas"),
		GatewayURL:     os.Getenv("ENMAAS_PODMAN_GATEWAY_URL"),
		MeteringURL:    os.Getenv("ENMAAS_PODMAN_METERING_URL"),
		MaasURL:        os.Getenv("ENMAAS_PODMAN_MAAS_URL"),
		CAFile:         os.Getenv("ENMAAS_PODMAN_CA_FILE"),
		WrongCAFile:    os.Getenv("ENMAAS_PODMAN_WRONG_CA_FILE"),
		Origin:         os.Getenv("ENMAAS_PODMAN_ORIGIN"),
		Username:       os.Getenv("ENMAAS_PODMAN_USERNAME"),
		Groups:         splitComma(os.Getenv("ENMAAS_PODMAN_GROUPS")),
		AllowMutations: os.Getenv("ENMAAS_PODMAN_ALLOW_MUTATIONS") == "1",
		Timeout:        podmanDefaultCommandTimeout,
	}
}

// podmanConfigured reports whether any harness variable was set, so an
// unconfigured live run can skip with an explicit message instead of
// silently qualifying nothing.
func podmanConfigured() bool {
	for _, name := range []string{
		"ENMAAS_PODMAN_GATEWAY_URL",
		"ENMAAS_PODMAN_METERING_URL",
		"ENMAAS_PODMAN_MAAS_URL",
		"ENMAAS_PODMAN_CA_FILE",
		"ENMAAS_PODMAN_WRONG_CA_FILE",
		"ENMAAS_PODMAN_ORIGIN",
		"ENMAAS_PODMAN_USERNAME",
		"ENMAAS_PODMAN_GROUPS",
		"ENMAAS_PODMAN_ALLOW_MUTATIONS",
		"ENMAAS_BIN",
	} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

// validatePodmanEndpoint rejects URLs that are not absolute http(s) endpoints
// or that carry components that would change the intended endpoint. Private
// listeners reached over plain HTTP through approved SSH-local forwarding are
// accepted; the public management gateway must use HTTPS. The rejected value
// is never reproduced in the error: it may itself carry credentials.
func validatePodmanEndpoint(name, value string, requireHTTPS bool) error {
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%s must be an absolute http or https URL with a host", name)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("%s must use an http or https scheme", name)
	}
	if requireHTTPS && parsed.Scheme != "https" {
		return fmt.Errorf("%s must use https: it is a public management endpoint", name)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("%s must not include credentials, query strings, or fragments", name)
	}
	if path := parsed.EscapedPath(); path != "" && path != "/" {
		return fmt.Errorf("%s must not include a path", name)
	}
	return nil
}

// validatePodmanConfig rejects contradictory or unusable configuration
// before any request is made.
func validatePodmanConfig(config podmanConfig) error {
	if config.Binary == "" {
		return fmt.Errorf("ENMAAS_BIN or a default binary is required")
	}
	if information, err := os.Stat(config.Binary); err != nil || information.IsDir() {
		return fmt.Errorf("compiled CLI binary %q is not usable: build it with make build or set ENMAAS_BIN", config.Binary)
	}
	if err := validatePodmanEndpoint("ENMAAS_PODMAN_GATEWAY_URL", config.GatewayURL, true); err != nil {
		return err
	}
	if err := validatePodmanEndpoint("ENMAAS_PODMAN_METERING_URL", config.MeteringURL, false); err != nil {
		return err
	}
	if err := validatePodmanEndpoint("ENMAAS_PODMAN_MAAS_URL", config.MaasURL, false); err != nil {
		return err
	}
	if err := validatePodmanEndpoint("ENMAAS_PODMAN_ORIGIN", config.Origin, true); err != nil {
		return err
	}
	if config.AllowMutations && config.Username == "" {
		return fmt.Errorf("ENMAAS_PODMAN_USERNAME is required when ENMAAS_PODMAN_ALLOW_MUTATIONS=1")
	}
	if config.AllowMutations && len(config.Groups) == 0 {
		return fmt.Errorf("ENMAAS_PODMAN_GROUPS is required when ENMAAS_PODMAN_ALLOW_MUTATIONS=1")
	}
	if config.Origin != "" && config.GatewayURL == "" {
		return fmt.Errorf("ENMAAS_PODMAN_GATEWAY_URL is required when ENMAAS_PODMAN_ORIGIN is set")
	}
	if config.Origin != "" && strings.HasSuffix(config.Origin, "/") {
		return fmt.Errorf("ENMAAS_PODMAN_ORIGIN must not include a path or trailing slash; the CLI rejects it on every request")
	}
	if config.CAFile != "" {
		if information, err := os.Stat(config.CAFile); err != nil || information.IsDir() {
			return fmt.Errorf("ENMAAS_PODMAN_CA_FILE %q is not usable", config.CAFile)
		}
	}
	if config.WrongCAFile != "" {
		if information, err := os.Stat(config.WrongCAFile); err != nil || information.IsDir() {
			return fmt.Errorf("ENMAAS_PODMAN_WRONG_CA_FILE %q is not usable", config.WrongCAFile)
		}
	}
	return nil
}

// podmanScenario is one named, gated scenario in the integration plan.
type podmanScenario struct {
	name    string
	enabled bool
	reason  string
	run     func(t *testing.T, config podmanConfig)
}

// podmanScenarioPlan derives the scenario set and skip reasons from the
// configuration, so the gating logic is testable without live services. The
// authenticated quota session and private CA qualification run inside the
// key lifecycle (they reuse its short-lived synthetic key), so they are
// skipped together with it.
func podmanScenarioPlan(config podmanConfig) []podmanScenario {
	lifecycleReady := config.MaasURL != "" && config.Username != "" && len(config.Groups) > 0
	lifecycleEnabled := lifecycleReady && config.AllowMutations
	lifecycleReason := "skipped: requires ENMAAS_PODMAN_MAAS_URL, ENMAAS_PODMAN_USERNAME, and ENMAAS_PODMAN_GROUPS"
	if lifecycleReady && !config.AllowMutations {
		lifecycleReason = "skipped: requires explicit opt-in via ENMAAS_PODMAN_ALLOW_MUTATIONS=1 (creates and revokes a synthetic API key). " +
			"The session controls, quota summary retrieval, and private CA qualification run inside this scenario using that key, so they are skipped with it"
	}

	return []podmanScenario{
		{
			name:    "health and readiness",
			enabled: config.MeteringURL != "",
			reason:  "skipped: requires ENMAAS_PODMAN_METERING_URL (the private PriceTag metering endpoint, not the public gateway)",
			run:     podmanHealthScenario,
		},
		{
			name:    "API key lifecycle",
			enabled: lifecycleEnabled,
			reason:  lifecycleReason,
			run: func(t *testing.T, config podmanConfig) {
				podmanLifecycleScenario(t, config)
			},
		},
		{
			name:    "identity and group requirements",
			enabled: lifecycleReady,
			reason:  "skipped: requires ENMAAS_PODMAN_MAAS_URL, ENMAAS_PODMAN_USERNAME, and ENMAAS_PODMAN_GROUPS (a positive full-identity check needs group configuration)",
			run:     podmanIdentityScenario,
		},
	}
}

// podmanChildEnv builds the environment for the compiled binary with every
// ENMAAS_* variable removed, so a developer's shell configuration cannot
// implicitly add credentials or redirect the harness to another server. The
// extra credentials parameter adds back only the explicitly intended
// credential for one specific subprocess, such as the quota session's API
// key supplied through the CLI's supported ENMAAS_TOKEN mechanism.
func podmanChildEnv(extraCredentials map[string]string) []string {
	environment := make([]string, 0, len(os.Environ())+len(extraCredentials))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "ENMAAS_") {
			continue
		}
		environment = append(environment, entry)
	}
	for name, value := range extraCredentials {
		environment = append(environment, name+"="+value)
	}
	return environment
}

// runPodmanCLIUnredacted executes the compiled binary with a scrubbed
// environment and returns its raw outputs. Callers that embed these outputs
// in diagnostics must redact them first; callers that assert on the CLI's
// own redaction must inspect them without echoing the content.
func runPodmanCLIUnredacted(t testing.TB, config podmanConfig, extraCredentials map[string]string, arguments ...string) (string, string, error) {
	t.Helper()
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = podmanDefaultCommandTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, config.Binary, arguments...)
	command.Env = podmanChildEnv(extraCredentials)
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", "", fmt.Errorf("run %v: exceeded the %s execution bound", redactPodmanArguments(arguments), timeout)
	}
	return stdout.String(), stderr.String(), err
}

// runPodmanCLI executes the compiled binary and returns credential-safe
// diagnostics on failure: the values of --token and --key arguments and of
// any extra environment credential are removed from captured stderr before
// it is embedded, stdout is never embedded, and commands whose output may
// carry a newly generated credential have their stderr withheld entirely.
func runPodmanCLI(t testing.TB, config podmanConfig, arguments ...string) ([]byte, error) {
	return runPodmanCLIEnv(t, config, nil, arguments...)
}

func runPodmanCLIEnv(t testing.TB, config podmanConfig, extraCredentials map[string]string, arguments ...string) ([]byte, error) {
	t.Helper()
	stdout, stderr, err := runPodmanCLIUnredacted(t, config, extraCredentials, arguments...)
	if err != nil {
		return nil, fmt.Errorf("run %v: %w%s", redactPodmanArguments(arguments), err, redactedStderrDetail(stderr, arguments, extraCredentials))
	}
	return []byte(stdout), nil
}

func runPodmanJSON(t testing.TB, config podmanConfig, arguments ...string) (map[string]any, error) {
	t.Helper()
	output, err := runPodmanCLI(t, config, arguments...)
	if err != nil {
		return nil, err
	}
	var value map[string]any
	if err := json.Unmarshal(output, &value); err != nil {
		// The output is never embedded: it may carry generated credentials,
		// and its content is server-controlled.
		return nil, fmt.Errorf("invalid JSON from %v: %w (output withheld: %d bytes)", redactPodmanArguments(arguments), err, len(output))
	}
	return value, nil
}

// podmanOutputMayCarryGeneratedCredentials reports whether an invocation may
// place a newly generated credential in its output. `keys create` prints the
// complete generated key on success, and an externally supplied binary could
// equally print it on failure, so its captured output is never embedded in
// diagnostics.
func podmanOutputMayCarryGeneratedCredentials(arguments []string) bool {
	for index, argument := range arguments {
		if argument == "keys" && index+1 < len(arguments) && arguments[index+1] == "create" {
			return true
		}
	}
	return false
}

// redactPodmanArguments copies arguments, replacing the values that follow
// --token and --key with a marker.
func redactPodmanArguments(arguments []string) []string {
	redacted := make([]string, len(arguments))
	copy(redacted, arguments)
	for index := 0; index < len(redacted)-1; index++ {
		if redacted[index] == "--token" || redacted[index] == "--key" {
			redacted[index+1] = "[redacted]"
		}
	}
	return redacted
}

// redactPodmanOutput removes every credential the harness knows about from
// captured subprocess output: the values passed as --token or --key
// arguments, the values of extra environment credentials, and the contents
// of files passed via --key-file, read back while the credential file still
// exists. A --key-file that cannot be read back is handled by withholding
// the output entirely (see keyFileRedactable).
func redactPodmanOutput(output string, arguments []string, extraCredentials map[string]string) string {
	redacted := output
	for index := 0; index < len(arguments)-1; index++ {
		switch arguments[index] {
		case "--token", "--key":
			redacted = strings.ReplaceAll(redacted, arguments[index+1], "[redacted]")
		case "--key-file":
			if content, err := os.ReadFile(arguments[index+1]); err == nil {
				if trimmed := strings.TrimSpace(string(content)); trimmed != "" {
					redacted = strings.ReplaceAll(redacted, trimmed, "[redacted]")
				}
			}
		}
	}
	for _, value := range extraCredentials {
		if value != "" {
			redacted = strings.ReplaceAll(redacted, value, "[redacted]")
		}
	}
	return redacted
}

// redactedStderrDetail returns the diagnostic detail for captured
// subprocess stderr, shared by every harness runner: withheld when the
// command may print a generated credential or a --key-file cannot be read
// back for redaction, otherwise redacted of every credential the harness
// knows about. The result is empty when there is no stderr to embed.
func redactedStderrDetail(stderr string, arguments []string, credentials map[string]string) string {
	switch {
	case podmanOutputMayCarryGeneratedCredentials(arguments):
		return "\nstderr withheld: this command may print a generated credential"
	case !keyFileRedactable(arguments):
		return "\nstderr withheld: the key credential file could not be read back for redaction"
	case stderr == "":
		return ""
	}
	return "\nstderr:\n" + redactPodmanOutput(stderr, arguments, credentials)
}

// keyFileRedactable reports whether every --key-file argument still refers
// to a readable file whose contents can be redacted from captured output.
// When it returns false, the caller withholds the output rather than risk
// exposing a file-based credential it cannot redact.
func keyFileRedactable(arguments []string) bool {
	for index := 0; index < len(arguments)-1; index++ {
		if arguments[index] == "--key-file" {
			if _, err := os.ReadFile(arguments[index+1]); err != nil {
				return false
			}
		}
	}
	return true
}

// podmanFailureClass classifies a CLI failure using the CLI's stable,
// contract-tested diagnostics: the transport layer's controlled TLS and
// connection classifications, the API error's method/path/status format, and
// the login session-cookie diagnostic. It lets negative controls require the
// expected rejection instead of accepting any failure.
type podmanFailureClass struct {
	TLS           bool
	Connection    bool
	LoginRejected bool
	Status        int    // HTTP status when the service answered with an error
	Path          string // request path from the API error, when available
}

var podmanHTTPErrorPattern = regexp.MustCompile(`(?:GET|POST|PUT|DELETE|PATCH) (\S+): ([1-5][0-9][0-9]): `)

// classifyPodmanFailure inspects a runPodmanCLI error and reports which
// failure class its diagnostics indicate.
func classifyPodmanFailure(err error) podmanFailureClass {
	var class podmanFailureClass
	if err == nil {
		return class
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "tls certificate verification failed"):
		class.TLS = true
	case strings.Contains(message, "connection refused"),
		strings.Contains(message, "connection failed"),
		strings.Contains(message, "request timed out"),
		strings.Contains(message, "request canceled"),
		strings.Contains(message, "request failed"):
		class.Connection = true
	}
	if match := podmanHTTPErrorPattern.FindStringSubmatch(message); match != nil {
		class.Status, _ = strconv.Atoi(match[2])
		class.Path = match[1]
	}
	// A rejected login surfaces as the CLI's exact session-cookie diagnostic
	// on the published deployment (the service redirects without a cookie).
	// The full diagnostic is matched so an arbitrary mention of the cookie
	// name in an unrelated error cannot satisfy the login-rejection controls.
	class.LoginRejected = strings.Contains(message, "login response did not set a metering_session session cookie")
	return class
}

// isPodmanLoginOriginRejection reports whether a failure is the verified
// login Origin rejection: HTTP 403 from POST /login carrying the published
// service's same-origin diagnostic. A downstream quota rejection cannot
// satisfy it.
func isPodmanLoginOriginRejection(err error) bool {
	if err == nil {
		return false
	}
	class := classifyPodmanFailure(err)
	return class.Status == 403 && class.Path == "/login" && strings.Contains(err.Error(), "same-origin request required")
}

// isPodmanLoginRejection reports whether a failure matches one of the two
// verified login rejection contracts: the published redirect without a
// session cookie (the CLI's exact diagnostic), or an HTTP 403 from /login.
func isPodmanLoginRejection(err error) bool {
	if err == nil {
		return false
	}
	class := classifyPodmanFailure(err)
	// The published rejection: the CLI's exact missing-session-cookie
	// diagnostic, with no unrelated HTTP or transport failure attached.
	if class.LoginRejected && !class.TLS && !class.Connection && class.Status == 0 {
		return true
	}
	// The alternative fixture's rejection: HTTP 403 from /login carrying the
	// authentication-rejection diagnostic. An Origin rejection from the same
	// endpoint — a different diagnostic — must not satisfy this control.
	return class.Status == 403 && class.Path == "/login" && strings.Contains(err.Error(), "authentication failed for key")
}

// requirePodmanLoginOriginRejection asserts the failure is the verified
// login Origin rejection, not a downstream quota rejection.
func requirePodmanLoginOriginRejection(t testing.TB, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s unexpectedly succeeded", what)
	}
	if !isPodmanLoginOriginRejection(err) {
		t.Fatalf("%s failed for an unexpected reason (want HTTP 403 from /login with the same-origin rejection diagnostic): %v", what, err)
	}
}

// requirePodmanEndpointStatus asserts the command failed with a specific
// HTTP status from a specific service endpoint, so an authorization failure
// from another operation cannot satisfy the control.
func requirePodmanEndpointStatus(t testing.TB, err error, status int, endpoint, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s unexpectedly succeeded", what)
	}
	if class := classifyPodmanFailure(err); class.Status != status || class.Path != endpoint {
		t.Fatalf("%s failed for an unexpected reason (want HTTP %d from %s): %v", what, status, endpoint, err)
	}
}

// requirePodmanTLSFailure asserts the command failed specifically because
// TLS certificate verification failed.
func requirePodmanTLSFailure(t testing.TB, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s unexpectedly succeeded", what)
	}
	if class := classifyPodmanFailure(err); !class.TLS {
		t.Fatalf("%s failed for an unexpected reason (want a TLS certificate verification failure): %v", what, err)
	}
}

// requirePodmanStatus asserts the command failed with a specific HTTP status
// from the service rather than a transport, timeout, or decoding failure.
func requirePodmanStatus(t testing.TB, err error, status int, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s unexpectedly succeeded", what)
	}
	if class := classifyPodmanFailure(err); class.Status != status {
		t.Fatalf("%s failed for an unexpected reason (want HTTP %d): %v", what, status, err)
	}
}

// requirePodmanIdentityFailure asserts the command was rejected by the
// verified strict-identity contract: HTTP 500 with the AUTH_FAILURE
// exception code, not an unrelated server failure.
func requirePodmanIdentityFailure(t testing.TB, err error, what string) {
	t.Helper()
	requirePodmanStatus(t, err, 500, what)
	if !strings.Contains(err.Error(), "AUTH_FAILURE") {
		t.Fatalf("%s returned HTTP 500 without the verified AUTH_FAILURE identity rejection: %v", what, err)
	}
}

// podmanHealthScenario verifies health and readiness against the configured
// private metering endpoint. The published metering answers both with an
// empty successful body, so the assertion verifies the CLI's structured
// representation of that response rather than backend fields the service
// does not send.
func podmanHealthScenario(t *testing.T, config podmanConfig) {
	for _, name := range []string{"health", "ready"} {
		t.Run(name, func(t *testing.T) {
			arguments := []string{"--json", "--server", config.MeteringURL}
			if config.CAFile != "" {
				arguments = append(arguments, "--ca-file", config.CAFile)
			}
			arguments = append(arguments, name)
			output, err := runPodmanCLI(t, config, arguments...)
			if err != nil {
				t.Fatalf("%s failed: %v", name, err)
			}
			var health struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(output, &health); err != nil {
				t.Fatalf("%s output is not the CLI's structured health representation: %v", name, err)
			}
			if health.Status != "" && health.Status != "ok" {
				t.Errorf("%s status = %q, want the CLI's representation of an empty successful response", name, health.Status)
			}
		})
	}
}

// podmanGatewayReport records what the authenticated gateway qualification
// actually established, so the qualification ledger reports execution
// outcomes rather than configuration availability.
type podmanGatewayReport struct {
	sessionControlsRun      bool // login, Origin, CA, and rejected-key controls executed and passed
	quotaSummaryVerified    bool // the quota summary was read and its fields asserted
	quotaSummaryUnsupported bool // the deployment answered the verified 404 at the summary route
}

// quotaSummarySkipReason returns why the quota summary retrieval
// qualification did not pass, or "" when it was verified.
func (report *podmanGatewayReport) quotaSummarySkipReason(config podmanConfig) string {
	if config.GatewayURL == "" || config.Origin == "" {
		return "skipped: requires ENMAAS_PODMAN_GATEWAY_URL and ENMAAS_PODMAN_ORIGIN (exercised inside the lifecycle while the synthetic key is active)"
	}
	if report == nil {
		return "skipped: the gateway qualification did not run"
	}
	if report.quotaSummaryUnsupported {
		return "skipped: the quota summary route is not registered on this deployment (the verified published metering contract); the session, Origin, and CA controls passed, and reading the quota summary requires the source-build deployment line"
	}
	if !report.quotaSummaryVerified {
		return "skipped: the quota summary was not verified"
	}
	return ""
}

// podmanLifecycleScenario runs the bounded synthetic key lifecycle with
// failure-safe cleanup and then reports the conditional qualifications that
// executed inside it. The gateway report is returned so local validation can
// assert the recorded outcomes.
func podmanLifecycleScenario(t *testing.T, config podmanConfig) *podmanGatewayReport {
	report := &podmanGatewayReport{}
	if err := runPodmanKeyLifecycle(t, config, report); err != nil {
		t.Fatalf("key lifecycle failed: %v", err)
	}
	reportPodmanQualifications(t, config, report)
	return report
}

// reportPodmanQualifications records the conditional qualifications that run
// inside the key lifecycle while the synthetic key is active. Session and
// enforcement controls are reported separately from quota summary retrieval:
// on the published deployment the login, Origin, and CA controls pass while
// the summary route is not registered, and that distinction must stay
// visible instead of collapsing into a single pass.
func reportPodmanQualifications(t *testing.T, config podmanConfig, report *podmanGatewayReport) {
	t.Run("session establishment and enforcement controls", func(t *testing.T) {
		if config.GatewayURL == "" || config.Origin == "" {
			t.Skip("skipped: requires ENMAAS_PODMAN_GATEWAY_URL and ENMAAS_PODMAN_ORIGIN (exercised inside the lifecycle while the synthetic key is active)")
		}
	})
	t.Run("quota summary retrieval", func(t *testing.T) {
		if reason := report.quotaSummarySkipReason(config); reason != "" {
			t.Skip(reason)
		}
	})
	t.Run("private CA qualification", func(t *testing.T) {
		if config.GatewayURL == "" || config.Origin == "" || config.CAFile == "" {
			t.Skip("skipped: requires ENMAAS_PODMAN_GATEWAY_URL, ENMAAS_PODMAN_ORIGIN, and ENMAAS_PODMAN_CA_FILE (exercised inside the lifecycle using the synthetic key)")
		}
	})
	t.Run("wrong-CA negative control", func(t *testing.T) {
		if config.GatewayURL == "" || config.Origin == "" || config.WrongCAFile == "" {
			t.Skip("skipped: requires ENMAAS_PODMAN_GATEWAY_URL, ENMAAS_PODMAN_ORIGIN, and ENMAAS_PODMAN_WRONG_CA_FILE")
		}
	})
}

// runPodmanKeyLifecycle creates one short-lived synthetic API key, verifies
// the create, validate, list, get, quota session, private CA, revoke, and
// post-revocation contracts, and revokes the key. Cleanup is registered as
// soon as a usable key ID exists — before the remaining creation-response
// fields are validated — and verifies the revocation response, so a failure
// at any later step still revokes the key or reports that it could not.
func runPodmanKeyLifecycle(t testing.TB, config podmanConfig, report *podmanGatewayReport) error {
	keyName := fmt.Sprintf("enmaas-podman-harness-%d", time.Now().UnixNano())
	identityArguments := []string{"--json", "--server", config.MaasURL, "--username", config.Username, "--groups", strings.Join(config.Groups, ",")}
	recovery := fmt.Sprintf(
		"the creation outcome is uncertain; an operator can recover by running `enmaas --server %s --username %s --groups %s keys list --filter-username %s` and revoking the key named %q before its one-hour expiry",
		config.MaasURL, config.Username, strings.Join(config.Groups, ","), config.Username, keyName,
	)

	created, err := runPodmanJSON(t, config, append(append([]string{}, identityArguments...), "keys", "create", "--name", keyName, "--expires-in", "1h")...)
	if err != nil {
		// The creation outcome is uncertain — the CLI rejects incomplete or
		// failed responses without knowing whether the backend applied the
		// mutation — so the harness reconciles through the caller's own
		// listing. A key is revoked only when the exact generated name and
		// the verified caller identity identify it unambiguously; anything
		// else is reported for manual recovery, and unrelated keys are
		// never touched.
		return fmt.Errorf("create: %w\n%s", err, reconcileCreatedKey(t, config, keyName, recovery))
	}
	key, _ := created["key"].(string)
	keyID, _ := created["id"].(string)
	name, _ := created["name"].(string)

	// Failure-safe cleanup: registered as soon as a usable key ID exists,
	// before the remaining response fields are validated, so a malformed
	// create response cannot leave an active key behind. The revoke is
	// verified, runs at most once, and reports failures explicitly.
	var cleanup sync.Once
	if keyID != "" {
		t.Cleanup(func() {
			cleanup.Do(func() {
				if err := revokeSyntheticKey(t, config, keyID, keyName); err != nil {
					t.Errorf("cleanup could not confirm revocation of key %s (%s): %v", keyID, keyName, err)
				}
			})
		})
	}

	if keyID == "" {
		return fmt.Errorf("create response has no usable key id; %s", recovery)
	}
	if key == "" {
		return fmt.Errorf("create response for key %s is missing the generated key value; cleanup will revoke it", keyID)
	}
	if name != keyName {
		return fmt.Errorf("create response name = %#v, want the requested name %q", name, keyName)
	}

	// The complete key travels to `keys validate` through a mode-0600
	// temporary file, so it never appears in the process argument list.
	keyFile := writeKeyCredentialFile(t, key)

	validate, err := runPodmanJSON(t, config, keyValidateArguments(config.MaasURL, keyFile)...)
	if err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	if valid, ok := validate["valid"].(bool); !ok || !valid {
		return fmt.Errorf("newly created key did not validate: the response did not state validity as true")
	}

	listed, err := runPodmanJSON(t, config, append(append([]string{}, identityArguments...), "keys", "list", "--filter-username", config.Username)...)
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	if !topLevelContainsID(listed, keyID) {
		return fmt.Errorf("created key %s was not listed for its owner", keyID)
	}
	if username := topLevelUsernameForID(listed, keyID); username != config.Username {
		return fmt.Errorf("listed key %s username = %#v, want the configured caller %q", keyID, username, config.Username)
	}

	unfiltered, err := runPodmanJSON(t, config, append(append([]string{}, identityArguments...), "keys", "list")...)
	if err != nil {
		return fmt.Errorf("unfiltered list: %w", err)
	}
	if !topLevelContainsID(unfiltered, keyID) {
		return fmt.Errorf("created key %s was not listed without a username filter; the verified contract returns the caller's own keys", keyID)
	}

	fetched, err := runPodmanJSON(t, config, append(append([]string{}, identityArguments...), "keys", "get", keyID)...)
	if err != nil {
		return fmt.Errorf("get: %w", err)
	}
	if fetched["id"] != keyID {
		return fmt.Errorf("fetched key id = %#v, want %q", fetched["id"], keyID)
	}
	if fetched["username"] != config.Username {
		return fmt.Errorf("fetched key username = %#v, want the configured caller %q", fetched["username"], config.Username)
	}

	// Identity matrix: a read without group configuration must be rejected by
	// the strict identity contract; a success is recorded as a divergence
	// rather than a failure. The verified service contract is HTTP 500
	// AUTH_FAILURE; unrelated failures are not accepted.
	_, err = runPodmanCLI(t, config, "--json", "--server", config.MaasURL, "--username", config.Username, "keys", "get", keyID)
	if err == nil {
		t.Logf("divergence: keys get succeeded without group configuration on this deployment")
	} else {
		requirePodmanIdentityFailure(t, err, "keys get without groups")
	}

	// Authenticated gateway qualification (session controls, Origin, private
	// CA, quota summary) runs while the key is active. Its controls are hard
	// failures, so reaching the end of the qualification establishes them.
	if config.GatewayURL != "" && config.Origin != "" {
		if err := runPodmanGatewayQualification(t, config, key, report); err != nil {
			return fmt.Errorf("gateway qualification: %w", err)
		}
		if report != nil {
			report.sessionControlsRun = true
		}
	}

	if err := revokeSyntheticKey(t, config, keyID, keyName); err != nil {
		return fmt.Errorf("revoke: %w", err)
	}

	// Post-revocation validation establishes that the key is actually
	// invalid. Cleanup stays armed until it does: a revoke response claiming
	// success is not sufficient when the deployment contradicts itself, and
	// an unconfirmed or contradictory outcome keeps the bounded, authorized
	// cleanup revocation available with explicit recovery guidance.
	invalidated, err := runPodmanJSON(t, config, keyValidateArguments(config.MaasURL, keyFile)...)
	if err != nil {
		return fmt.Errorf("post-revocation validate: %w\nThe revocation of key %s (%s) is unconfirmed and cleanup remains armed; if cleanup cannot confirm it either, an operator can revoke it with `enmaas --server %s --username %s --groups %s keys revoke %s` before its one-hour expiry",
			err, keyID, keyName, config.MaasURL, config.Username, strings.Join(config.Groups, ","), keyID)
	}
	valid, stated := invalidated["valid"].(bool)
	if !stated {
		return fmt.Errorf("post-revocation validation for key %s (%s) did not state validity; the revocation is unconfirmed and cleanup remains armed; if cleanup cannot confirm it either, an operator can revoke it with `enmaas --server %s --username %s --groups %s keys revoke %s` before its one-hour expiry",
			keyID, keyName, config.MaasURL, config.Username, strings.Join(config.Groups, ","), keyID)
	}
	if valid {
		return fmt.Errorf("the deployment reported key %s (%s) revoked but validation reports it still valid; the key must be treated as active and cleanup remains armed; if cleanup cannot confirm revocation, an operator can revoke it with `enmaas --server %s --username %s --groups %s keys revoke %s` before its one-hour expiry",
			keyID, keyName, config.MaasURL, config.Username, strings.Join(config.Groups, ","), keyID)
	}
	// Invalidation is confirmed: only now suppress the duplicate cleanup
	// revocation. Suppression follows confirmed invalidation only, never a
	// subprocess exit status or a revocation response alone.
	cleanup.Do(func() {})

	// Identity matrix for the mutating operation: revoke without group
	// configuration must be rejected by the strict identity contract. It runs
	// on the already-revoked key, so an unexpected success cannot compromise
	// the resource or its cleanup.
	_, err = runPodmanCLI(t, config, "--json", "--server", config.MaasURL, "--username", config.Username, "keys", "revoke", keyID)
	if err == nil {
		t.Logf("divergence: keys revoke succeeded without group configuration on the already-revoked key %s", keyID)
	} else {
		requirePodmanIdentityFailure(t, err, "keys revoke without groups")
	}
	return nil
}

// reconcileCreatedKey reconciles a key whose creation outcome is
// uncertain. It lists the caller's own keys — the listing is scoped to the
// verified caller identity — and revokes exactly one entry whose name
// matches the harness's unique generated name and whose owner is that
// caller, verifying the revocation through an independent keys-get
// readback of the identifier, owner and revoked status. Automatic cleanup
// fails closed: an incomplete or malformed listing, an unusable
// identifier, an ambiguous or foreign-owned match, or an unverifiable
// readback is reported for manual recovery without touching unrelated
// keys.
func reconcileCreatedKey(t testing.TB, config podmanConfig, keyName, recovery string) string {
	identityArguments := []string{"--json", "--server", config.MaasURL,
		"--username", config.Username, "--groups", strings.Join(config.Groups, ",")}
	listed, err := runPodmanJSON(t, config, append(append([]string{}, identityArguments...),
		"keys", "list", "--filter-username", config.Username)...)
	if err != nil {
		return fmt.Sprintf("reconciliation listing failed; the creation outcome remains unresolved; %s", recovery)
	}
	// The listing must be established complete before any revocation:
	// missing or malformed pagination metadata is not proof of
	// completeness, and a partial listing cannot establish uniqueness.
	if hasMore, ok := listed["has_more"].(bool); !ok || hasMore {
		return fmt.Sprintf("reconciliation listing was incomplete or malformed; the creation outcome remains unresolved; no key was revoked; %s", recovery)
	}
	data, _ := listed["data"].([]any)
	var matches []struct{ id, username string }
	for _, entry := range data {
		record, _ := entry.(map[string]any)
		if record["name"] != keyName {
			continue
		}
		id, _ := record["id"].(string)
		username, _ := record["username"].(string)
		matches = append(matches, struct{ id, username string }{id, username})
	}
	if len(matches) == 0 {
		return fmt.Sprintf("reconciliation found no key named %q owned by %s; the creation outcome remains unresolved; %s", keyName, config.Username, recovery)
	}
	if len(matches) > 1 {
		return fmt.Sprintf("reconciliation found %d entries named %q and could not identify the current run's key unambiguously; no key was revoked; %s", len(matches), keyName, recovery)
	}
	match := matches[0]
	// Unusable identifiers are rejected before any revocation is attempted.
	if strings.TrimSpace(match.id) == "" || match.id != strings.TrimSpace(match.id) {
		return fmt.Sprintf("reconciliation found an entry named %q with an unusable identifier; no key was revoked; %s", keyName, recovery)
	}
	if match.username != config.Username {
		return fmt.Sprintf("reconciliation found a key named %q not owned by %s; no key was revoked; %s", keyName, config.Username, recovery)
	}
	if err := revokeSyntheticKey(t, config, match.id, keyName); err != nil {
		return fmt.Sprintf("reconciliation found the key named %s but could not confirm its revocation; the creation outcome remains unresolved; %s", keyName, recovery)
	}
	// Independent verification: a scoped keys-get readback of the exact
	// identifier must confirm the owner and the revoked state before the
	// recovery is reported as successful.
	fetched, err := runPodmanJSON(t, config, append(append([]string{}, identityArguments...),
		"keys", "get", match.id)...)
	if err != nil {
		return fmt.Sprintf("reconciliation revoked the key named %s but the revocation readback failed; the outcome remains unresolved; %s", keyName, recovery)
	}
	if fetched["id"] != match.id || fetched["username"] != config.Username {
		return fmt.Sprintf("reconciliation revoked the key named %s but the readback did not confirm the expected key and owner; the outcome remains unresolved; %s", keyName, recovery)
	}
	if status, _ := fetched["status"].(string); status != "revoked" {
		return fmt.Sprintf("reconciliation revoked the key named %s but the readback did not confirm the revoked state; the outcome remains unresolved; %s", keyName, recovery)
	}
	return fmt.Sprintf("reconciliation revoked the uniquely matching key named %s owned by %s and independently verified its revoked state", keyName, config.Username)
}

// revokeSyntheticKey revokes the synthetic key and verifies the response
// identifies the expected key and confirms its revoked status, so a revoke
// that exits successfully without confirming revocation is still an error.
func revokeSyntheticKey(t testing.TB, config podmanConfig, keyID, keyName string) error {
	revoked, err := runPodmanJSON(t, config,
		"--json", "--server", config.MaasURL,
		"--username", config.Username, "--groups", strings.Join(config.Groups, ","),
		"keys", "revoke", keyID,
	)
	if err != nil {
		return fmt.Errorf("revoke key %s (%s): %w", keyID, keyName, err)
	}
	if revoked["id"] != keyID {
		return fmt.Errorf("revoke response identifies key %#v, want %q", revoked["id"], keyID)
	}
	if status, _ := revoked["status"].(string); status != "revoked" {
		return fmt.Errorf("revoke response status = %#v, want %q", revoked["status"], "revoked")
	}
	return nil
}

// runPodmanGatewayQualification validates the authenticated gateway
// contracts while the synthetic key is active: the quota session with the
// required management Origin, the private CA trust, and login rejection of
// an unknown key. The key is supplied through the CLI's supported ENMAAS_TOKEN
// environment mechanism on a scrubbed child environment, keeping it out of
// the process argument list.
func runPodmanGatewayQualification(t testing.TB, config podmanConfig, key string, report *podmanGatewayReport) error {
	credentials := map[string]string{"ENMAAS_TOKEN": key}
	// quotaRequest builds a quota me invocation with the given Origin and CA
	// trust, so each control varies exactly one dimension.
	quotaRequest := func(origin, caFile string) []string {
		arguments := []string{"--json", "--server", config.GatewayURL, "--origin", origin}
		if caFile != "" {
			arguments = append(arguments, "--ca-file", caFile)
		}
		return append(arguments, "quota", "me")
	}
	quotaArguments := quotaRequest(config.Origin, config.CAFile)

	// Positive control: with the configured trust and Origin, the request
	// completes TLS and the login, then either reads the quota summary or —
	// on the primary published deployment, whose metering does not register
	// the summary route (source-verified) — receives the documented 404
	// there. TLS, connection, and login failures are not accepted.
	output, err := runPodmanCLIEnv(t, config, credentials, quotaArguments...)
	switch {
	case err == nil:
		var quota map[string]any
		if err := json.Unmarshal(output, &quota); err != nil {
			return fmt.Errorf("quota me output is not structured JSON: %v", err)
		}
		if username, _ := quota["username"].(string); username != config.Username {
			return fmt.Errorf("quota response username = %#v, want the configured caller %q", quota["username"], config.Username)
		}
		// Optional quota fields: a live backend may legitimately return
		// token_limit; when present it must be numeric. Local fixtures cover
		// the omitted and explicit-zero shapes separately.
		if value, present := quota["token_limit"]; present {
			if _, ok := value.(float64); !ok {
				return fmt.Errorf("quota token_limit = %#v, want a number", value)
			}
		}
		if report != nil {
			report.quotaSummaryVerified = true
		}
	case func() bool {
		class := classifyPodmanFailure(err)
		return class.Path == "/api/v1/me/usage/summary" && class.Status == 404
	}():
		// The verified published-line divergence: the summary route is not
		// registered. The session, Origin, and CA controls still assert
		// below; only the summary retrieval is recorded as unsupported.
		if report != nil {
			report.quotaSummaryUnsupported = true
		}
		t.Logf("quota summary is not registered on this deployment (the verified published metering contract); quota me requires the source-build deployment line: %v", err)
	default:
		return fmt.Errorf("quota session over the gateway: %w", err)
	}

	// The verified login contract rejects a missing or incorrect Origin. The
	// rejection must come from /login with the published same-origin
	// diagnostic; a downstream quota rejection cannot satisfy these controls.
	_, err = runPodmanCLIEnv(t, config, credentials, quotaRequest("", config.CAFile)...)
	requirePodmanLoginOriginRejection(t, err, "quota login without an Origin")

	_, err = runPodmanCLIEnv(t, config, credentials, quotaRequest("https://wrong-origin.invalid:8443", config.CAFile)...)
	requirePodmanLoginOriginRejection(t, err, "quota login with an incorrect Origin")

	// The CA negative controls use the same authenticated operation: without
	// the configured trust the request must fail specifically at TLS
	// certificate verification, before any routing or authentication.
	if config.CAFile != "" {
		_, err = runPodmanCLIEnv(t, config, credentials, quotaRequest(config.Origin, "")...)
		requirePodmanTLSFailure(t, err, "quota session without the gateway CA")
	}
	if config.WrongCAFile != "" {
		_, err = runPodmanCLIEnv(t, config, credentials, quotaRequest(config.Origin, config.WrongCAFile)...)
		requirePodmanTLSFailure(t, err, "quota session with an untrusted CA")
	}

	// A rejected API key must not establish a session. The rejection is
	// classified from the credential-safe diagnostics; the raw stderr of a
	// second invocation is then inspected before any harness redaction, so
	// this check also proves the CLI's own redaction: the submitted key must
	// never appear in its error output, and the content is never embedded.
	rejectedKey := "enmaas-podman-harness-rejected-key"
	_, err = runPodmanCLIEnv(t, config, map[string]string{"ENMAAS_TOKEN": rejectedKey}, quotaArguments...)
	if err == nil {
		return fmt.Errorf("login with an unknown key unexpectedly succeeded")
	}
	if !isPodmanLoginRejection(err) {
		return fmt.Errorf("login with an unknown key failed for an unexpected reason (want the verified login rejection contract): %v", err)
	}
	_, stderr, rawErr := runPodmanCLIUnredacted(t, config, map[string]string{"ENMAAS_TOKEN": rejectedKey}, quotaArguments...)
	if rawErr == nil {
		return fmt.Errorf("login with an unknown key unexpectedly succeeded")
	}
	if strings.Contains(stderr, rejectedKey) {
		return fmt.Errorf("the CLI leaked the submitted key in its error output (inspected before harness redaction)")
	}
	return nil
}

// podmanIdentityScenario records the platform's identity requirements using
// read-only key operations: full identity succeeds, username without groups
// is rejected by the strict identity contract, an unfiltered search returns
// the caller's own keys, and a non-admin caller cannot search another
// user's keys.
func podmanIdentityScenario(t *testing.T, config podmanConfig) {
	groups := strings.Join(config.Groups, ",")
	t.Run("full identity succeeds", func(t *testing.T) {
		if _, err := runPodmanCLI(t, config,
			"--json", "--server", config.MaasURL, "--username", config.Username, "--groups", groups,
			"keys", "config",
		); err != nil {
			t.Fatalf("keys config with username and groups failed: %v", err)
		}
	})
	t.Run("username without groups is rejected by the service", func(t *testing.T) {
		_, err := runPodmanCLI(t, config,
			"--json", "--server", config.MaasURL, "--username", config.Username,
			"keys", "config",
		)
		if err == nil {
			t.Log("divergence: keys config succeeded without groups; the deployment does not enforce the strict identity contract")
			return
		}
		requirePodmanIdentityFailure(t, err, "keys config without groups")
	})
	t.Run("unfiltered search returns the caller's own keys", func(t *testing.T) {
		output, err := runPodmanJSON(t, config,
			"--json", "--server", config.MaasURL, "--username", config.Username, "--groups", groups,
			"keys", "list",
		)
		if err != nil {
			t.Fatalf("unfiltered keys list failed: %v", err)
		}
		data, _ := output["data"].([]any)
		for _, item := range data {
			entry, _ := item.(map[string]any)
			if username, _ := entry["username"].(string); username != config.Username {
				t.Errorf("unfiltered search returned a key owned by %q; the verified contract returns only the caller's own keys", username)
			}
		}
	})
	t.Run("search without groups is rejected by the service", func(t *testing.T) {
		_, err := runPodmanCLI(t, config,
			"--json", "--server", config.MaasURL, "--username", config.Username,
			"keys", "list",
		)
		if err == nil {
			t.Log("divergence: keys list succeeded without groups; the deployment does not enforce the strict identity contract on search")
			return
		}
		requirePodmanIdentityFailure(t, err, "keys list without groups")
	})
	t.Run("cross-user search is rejected for a non-admin caller", func(t *testing.T) {
		_, err := runPodmanCLI(t, config,
			"--json", "--server", config.MaasURL, "--username", config.Username, "--groups", groups,
			"keys", "list", "--filter-username", "enmaas-podman-harness-other@example.com",
		)
		requirePodmanEndpointStatus(t, err, 403, "/v1/api-keys/search", "cross-user search")
	})
}

// topLevelContainsID reports whether a search response's data array contains
// the key id, reusing the contract helpers' key layout.
func topLevelContainsID(value map[string]any, id string) bool {
	data, _ := value["data"].([]any)
	for _, item := range data {
		entry, _ := item.(map[string]any)
		if entry["id"] == id {
			return true
		}
	}
	return false
}

// topLevelUsernameForID returns the recorded owner of the identified key in
// a search response.
func topLevelUsernameForID(value map[string]any, id string) string {
	data, _ := value["data"].([]any)
	for _, item := range data {
		entry, _ := item.(map[string]any)
		if entry["id"] == id {
			username, _ := entry["username"].(string)
			return username
		}
	}
	return ""
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func splitComma(value string) []string {
	if value == "" {
		return nil
	}
	var groups []string
	for _, group := range strings.Split(value, ",") {
		if group != "" {
			groups = append(groups, group)
		}
	}
	return groups
}

// writePodmanTempFile writes content to a temporary file and returns its
// path, for CA fixtures in local validation.
func writePodmanTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}
