//go:build functional

package tests

import (
	"os"
	"testing"
)

func TestFunctionalOfflineGatewayCatalog(t *testing.T) {
	binary := os.Getenv("ENMAAS_BIN")
	if binary == "" {
		t.Skip("set ENMAAS_BIN to the reviewed compiled CLI to verify the gateway command")
	}
	testGatewayCatalog(t, binary)
}
