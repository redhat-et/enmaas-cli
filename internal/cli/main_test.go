package cli_test

import (
	"os"
	"testing"
)

// TestMain clears the EnMaaS environment variables so this package's tests
// are deterministic regardless of the developer's shell. Many tests execute
// commands through NewRootCommand directly and assume a clean environment:
// a configured ENMAAS_TIMEOUT changes the default timeout assertion, and a
// configured ENMAAS_CA_FILE or malformed ENMAAS_ORIGIN would fail
// PersistentPreRunE for every command-executing test. Tests that
// deliberately exercise environment behaviour set variables with t.Setenv,
// which restores the cleared state afterwards.
func TestMain(m *testing.M) {
	for _, name := range []string{
		"ENMAAS_SERVER",
		"ENMAAS_TOKEN",
		"ENMAAS_USERNAME",
		"ENMAAS_GROUPS",
		"ENMAAS_TENANT",
		"ENMAAS_ORIGIN",
		"ENMAAS_CA_FILE",
		"ENMAAS_TIMEOUT",
	} {
		os.Unsetenv(name)
	}
	os.Exit(m.Run())
}
