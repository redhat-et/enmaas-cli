package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeploymentRequiresExplicitConfirmation(t *testing.T) {
	command := exec.Command("./scripts/deploy.sh")
	command.Dir = ".."
	command.Env = append(os.Environ(), "CONFIRM_ENMAAS_DEPLOYMENT=")
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("deploy script ran without confirmation")
	}
	if exitError, ok := err.(*exec.ExitError); !ok || exitError.ExitCode() != 1 {
		t.Fatalf("deploy script error = %v", err)
	}
	if !strings.Contains(string(output), "set CONFIRM_ENMAAS_DEPLOYMENT=true") {
		t.Fatalf("deploy output did not explain confirmation: %s", output)
	}
}

func TestDeploymentScriptContainsSafetyInvariants(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "scripts", "deploy.sh"))
	if err != nil {
		t.Fatalf("read deploy script: %v", err)
	}
	text := string(script)
	for _, required := range []string{
		`NAMESPACE=enmaas-cli-dev`,
		`EXPECTED_SERVER="https://api.claws.bxz4.p1.openshiftapps.com:6443"`,
		`oc apply -f "$ROOT/deploy/build-egress.yaml"`,
		`oc apply --dry-run=server -f "$render_dir/final.yaml"`,
		`grep -v '@sha256:'`,
	} {
		if !strings.Contains(text, required) {
			t.Errorf("deploy script is missing safety invariant %q", required)
		}
	}
}
