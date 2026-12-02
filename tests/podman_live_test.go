//go:build podman

package tests

// Live Podman integration entry point. This file compiles only with the
// "podman" build tag, so it never runs in ordinary `go test ./...`,
// `make test-all`, or CI. Every scenario is driven exclusively by
// ENMAAS_PODMAN_* configuration; there is no OpenShift discovery, no
// fallback, and no implicit use of shell credentials.
//
// See docs/testing.md for the required configuration and the scenario list.

import (
	"testing"
)

func TestPodmanIntegration(t *testing.T) {
	if !podmanConfigured() {
		t.Skip("podman integration is not configured: set the ENMAAS_PODMAN_* variables documented in docs/testing.md and run with -tags podman")
	}

	config := loadPodmanConfig()
	if err := validatePodmanConfig(config); err != nil {
		t.Fatalf("invalid podman integration configuration: %v", err)
	}

	for _, scenario := range podmanScenarioPlan(config) {
		scenario := scenario
		if !scenario.enabled {
			t.Run(scenario.name, func(t *testing.T) {
				t.Skip(scenario.reason)
			})
			continue
		}
		t.Run(scenario.name, func(t *testing.T) {
			scenario.run(t, config)
		})
	}
}
