//go:build functional

package tests

import (
	"os"
	"testing"
)

func TestFunctionalOfflineRegistryLifecycle(t *testing.T) {
	binary := os.Getenv("ENMAAS_BIN")
	if binary == "" {
		t.Skip("set ENMAAS_BIN to verify registry lifecycle")
	}
	testRegistryLifecycle(t, binary)
}
