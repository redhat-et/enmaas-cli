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

func TestMainBuildPublishesContainerPackage(t *testing.T) {
	workflow, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatalf("read workflow: %v", err)
	}
	text := string(workflow)
	for _, expected := range []string{"packages: write", "ghcr.io/redhat-et/enmaas-cli", "docker/build-push-action"} {
		if !strings.Contains(text, expected) {
			t.Errorf("workflow is missing %q", expected)
		}
	}
	if _, err := os.Stat("../Dockerfile"); err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
}
