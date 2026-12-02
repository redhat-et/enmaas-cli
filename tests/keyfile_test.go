package tests

// Shared credential-file support for the integration harnesses. Complete
// API keys travel to `keys validate` through a mode-0600 temporary file
// (`--key-file`) instead of process arguments, so they never appear in a
// local process list. The helpers are untagged and used by both the Podman
// harness and the OpenShift functional tests.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// functionalChildEnv keeps operator TLS, Origin, and timeout settings and
// supplies authentication only for the specific invocation that needs it.
func functionalChildEnv(credentials map[string]string) []string {
	environment := make([]string, 0, len(os.Environ())+len(credentials))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "ENMAAS_") || name == "ENMAAS_ORIGIN" ||
			name == "ENMAAS_CA_FILE" || name == "ENMAAS_TIMEOUT" {
			environment = append(environment, entry)
		}
	}
	for name, value := range credentials {
		environment = append(environment, name+"="+value)
	}
	return environment
}

// writeKeyCredentialFile writes the complete API key to a mode-0600 file
// inside the test's temporary directory (itself mode-0700, removed with the
// test) and returns the path for `keys validate --key-file`.
func writeKeyCredentialFile(t testing.TB, key string) string {
	t.Helper()
	path, err := storeKeyCredentialFile(t.TempDir(), key)
	if err != nil {
		t.Fatalf("write key credential file: %v", err)
	}
	return path
}

func storeKeyCredentialFile(directory, key string) (string, error) {
	path := filepath.Join(directory, "api-key")
	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// keyValidateArguments builds the `keys validate` invocation for a key
// credential file, so the complete API key stays out of the process
// argument list.
func keyValidateArguments(server, keyFile string) []string {
	return []string{"--json", "--server", server, "keys", "validate", "--key-file", keyFile}
}

// quotaMeArguments builds the quota me invocation whose credential travels
// through the ENMAAS_TOKEN subprocess environment rather than a process
// argument.
func quotaMeArguments(server string) []string {
	return []string{"--json", "--server", server, "quota", "me"}
}

// TestQuotaMeArgumentsCarryNoToken proves the quota invocation carries no
// credential in the process argument list; the key travels through the
// scrubbed ENMAAS_TOKEN subprocess environment instead.
func TestQuotaMeArgumentsCarryNoToken(t *testing.T) {
	arguments := quotaMeArguments("http://127.0.0.1:1")
	joined := strings.Join(arguments, " ")
	if strings.Contains(joined, "--token") {
		t.Errorf("quota me arguments carry --token: %v", arguments)
	}
	if !strings.Contains(joined, "quota me") {
		t.Errorf("quota me arguments = %v, want the quota me invocation", arguments)
	}
	if !strings.Contains(joined, "--server") {
		t.Errorf("quota me arguments = %v, want an explicit server", arguments)
	}
}

// TestKeyCredentialFile proves the credential file is created with
// restrictive permissions, holds exactly the submitted key, and is removed
// with its test. The file's own mode is the security boundary.
func TestKeyCredentialFile(t *testing.T) {
	key := "sk-credential-file-test-value"
	var created string

	t.Run("permissions and content", func(t *testing.T) {
		path := writeKeyCredentialFile(t, key)
		created = path

		information, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat key credential file: %v", err)
		}
		if permissions := information.Mode().Perm(); permissions != 0o600 {
			t.Errorf("key credential file mode = %o, want 0600", permissions)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read key credential file: %v", err)
		}
		if string(content) != key {
			t.Errorf("key credential file content = %q, want the submitted key", content)
		}
	})

	// The subtest has ended, so its temporary directory — and the credential
	// file inside it — must already be gone.
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Errorf("key credential file survived its test: %v", err)
	}
}

// TestFunctionalChildEnv proves the functional-test environment preserves
// supported operator settings, lets the intended credential override any
// inherited authentication exactly once, and appends credentials that were
// not inherited at all.
func TestFunctionalChildEnv(t *testing.T) {
	t.Setenv("ENMAAS_ORIGIN", "https://functional-origin.example.com:8443")
	t.Setenv("ENMAAS_CA_FILE", "/tmp/functional-ca.pem")
	t.Setenv("ENMAAS_TIMEOUT", "12s")
	t.Setenv("ENMAAS_TOKEN", "sk-inherited-shell-credential")

	environment := functionalChildEnv(map[string]string{"ENMAAS_TOKEN": "sk-intended-credential"})
	count, value := 0, ""
	for _, entry := range environment {
		if name, content, found := strings.Cut(entry, "="); found && name == "ENMAAS_TOKEN" {
			count++
			value = content
		}
	}
	if count != 1 || value != "sk-intended-credential" {
		t.Errorf("ENMAAS_TOKEN entries = %d (%q), want exactly the intended credential", count, value)
	}
	for _, want := range []string{
		"ENMAAS_ORIGIN=https://functional-origin.example.com:8443",
		"ENMAAS_CA_FILE=/tmp/functional-ca.pem",
		"ENMAAS_TIMEOUT=12s",
	} {
		if !contains(environment, want) {
			t.Errorf("functional environment lost supported setting %q", want)
		}
	}

	for _, entry := range functionalChildEnv(nil) {
		if strings.HasPrefix(entry, "ENMAAS_TOKEN=") {
			t.Error("an unauthenticated subprocess inherited a token")
		}
	}

	// A credential that was not inherited is still supplied.
	environment = functionalChildEnv(map[string]string{"ENMAAS_M2M_TOKEN": "sk-appended-credential"})
	if !contains(environment, "ENMAAS_M2M_TOKEN=sk-appended-credential") {
		t.Error("functional environment lost a non-inherited credential")
	}
	if contains(environment, "ENMAAS_TOKEN=sk-intended-credential") {
		t.Error("functional environment leaked a credential from an earlier call")
	}
}

// TestRedactedStderrDetail proves the shared diagnostic-redaction mechanism
// used by every harness runner: file-based keys are redacted, unreadable
// key files and generated-credential commands withhold stderr entirely,
// argument credentials are redacted, and empty stderr adds nothing.
func TestRedactedStderrDetail(t *testing.T) {
	t.Run("file-based key is redacted", func(t *testing.T) {
		key := "sk-stderr-detail-secret"
		keyFile := writeKeyCredentialFile(t, key)
		detail := redactedStderrDetail("leaked: "+key, []string{"--json", "keys", "validate", "--key-file", keyFile}, nil)
		if strings.Contains(detail, key) {
			t.Error("stderr detail leaked the file-based API key")
		}
		if !strings.Contains(detail, "[redacted]") {
			t.Error("stderr detail does not show the redaction marker")
		}
	})
	t.Run("unreadable key file withholds", func(t *testing.T) {
		detail := redactedStderrDetail("captured-marker", []string{"--json", "keys", "validate", "--key-file", "/nonexistent/api-key"}, nil)
		if strings.Contains(detail, "captured-marker") {
			t.Error("stderr detail embedded output it could not redact")
		}
		if !strings.Contains(detail, "withheld") {
			t.Error("stderr detail does not state the withholding")
		}
	})
	t.Run("generated-credential commands withhold", func(t *testing.T) {
		detail := redactedStderrDetail("captured-marker", []string{"--json", "keys", "create", "--name", "x"}, nil)
		if strings.Contains(detail, "captured-marker") {
			t.Error("stderr detail embedded output from a generated-credential command")
		}
	})
	t.Run("argument credentials are redacted", func(t *testing.T) {
		detail := redactedStderrDetail("leaked: sk-argument-secret", []string{"--token", "sk-argument-secret", "quota", "me"}, nil)
		if strings.Contains(detail, "sk-argument-secret") {
			t.Error("stderr detail leaked the argument credential")
		}
	})
	t.Run("empty stderr adds nothing", func(t *testing.T) {
		if detail := redactedStderrDetail("", []string{"health"}, nil); detail != "" {
			t.Errorf("stderr detail = %q, want empty", detail)
		}
	})
}

func contains(entries []string, want string) bool {
	for _, entry := range entries {
		if entry == want {
			return true
		}
	}
	return false
}

// TestKeyValidateArgumentsKeepKeysOutOfProcessArguments proves the validate
// invocation uses --key-file and never carries the complete API key (or the
// raw --key flag) in the process argument list.
func TestKeyValidateArgumentsKeepKeysOutOfProcessArguments(t *testing.T) {
	key := "sk-argv-must-not-contain-this-value"
	path := writeKeyCredentialFile(t, key)

	arguments := keyValidateArguments("http://127.0.0.1:1", path)
	joined := strings.Join(arguments, " ")
	if !strings.Contains(joined, "--key-file") {
		t.Errorf("validate arguments do not use --key-file: %v", arguments)
	}
	if strings.Contains(joined, key) {
		t.Error("validate arguments contain the complete API key")
	}
	if strings.Contains(joined, "--key ") {
		t.Errorf("validate arguments use the raw --key flag: %v", arguments)
	}
}
