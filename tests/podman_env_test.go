//go:build !podman && !functional && !compiled

package tests

// TestMain isolates the local harness tests from any ENMAAS_PODMAN_* or
// ENMAAS_BIN variables in the developer's shell, so local validation and
// configuration-safeguard results depend only on the configuration each test
// constructs. The functional and compiled builds are excluded because their
// tests receive ENMAAS_BIN from their Make targets, and the podman build is
// excluded because the live entry point is configured precisely through
// these variables.
import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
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
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}
