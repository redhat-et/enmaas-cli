package tests

import (
	"os"
	"strings"
	"testing"
)

func TestMakefileExposesTestingTargets(t *testing.T) {
	content, err := os.ReadFile("../Makefile")
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	for _, target := range []string{"test-unit:", "test-help:", "test-golden:", "test-compiled:", "test-all:"} {
		if !strings.Contains(string(content), target) {
			t.Errorf("Makefile does not define %s", target)
		}
	}
}
