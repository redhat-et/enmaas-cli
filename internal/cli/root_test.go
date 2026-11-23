package cli_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/rcook/enmaas-cli/internal/cli"
)

func TestRootHelpHasExpectedCommandGroups(t *testing.T) {
	var stdout, stderr bytes.Buffer

	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--help"})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	output := stdout.String()
	for _, expected := range []string{"health", "keys", "models", "policy", "quota", "usage", "users", "--json", "--color"} {
		if !strings.Contains(output, expected) {
			t.Errorf("help output does not contain %q\n%s", expected, output)
		}
	}
}

func TestRootOptionsResolveDefaultsAndEnvironment(t *testing.T) {
	t.Setenv("ENMAAS_SERVER", "https://env.example")
	t.Setenv("ENMAAS_TOKEN", "env-token")
	t.Setenv("ENMAAS_USERNAME", "env-user")
	t.Setenv("ENMAAS_GROUPS", "GE,platform")
	t.Setenv("ENMAAS_TENANT", "env-tenant")

	options := cli.NewRootOptions()
	options.LoadEnvironment()

	if options.Server != "https://env.example" {
		t.Errorf("Server = %q, want environment server", options.Server)
	}
	if options.Token != "env-token" {
		t.Errorf("Token = %q, want environment token", options.Token)
	}
	if options.Username != "env-user" {
		t.Errorf("Username = %q, want environment username", options.Username)
	}
	if strings.Join(options.Groups, ",") != "GE,platform" {
		t.Errorf("Groups = %v, want environment groups", options.Groups)
	}
	if options.Tenant != "env-tenant" {
		t.Errorf("Tenant = %q, want environment tenant", options.Tenant)
	}
	if options.Timeout != 30*time.Second {
		t.Errorf("Timeout = %s, want 30s", options.Timeout)
	}
}

func TestRootCommandAppliesFlagsAndJSONMode(t *testing.T) {
	var stdout, stderr bytes.Buffer

	command := cli.NewRootCommand(&stdout, &stderr)
	command.SetArgs([]string{"--server", "https://flag.example", "--token", "flag-token", "--username", "flag-user", "--groups", "GE,platform", "--tenant", "flag-tenant", "--timeout", "5s", "--json", "--color", "never", "health"})
	if err := command.Execute(); err == nil {
		t.Fatal("Execute() error = nil, want unimplemented health command error")
	}
	options := cli.RootOptionsFromCommand(command)

	if options.Server != "https://flag.example" {
		t.Errorf("Server = %q, want flag server", options.Server)
	}
	if options.Token != "flag-token" {
		t.Errorf("Token = %q, want flag token", options.Token)
	}
	if options.Username != "flag-user" {
		t.Errorf("Username = %q, want flag username", options.Username)
	}
	if strings.Join(options.Groups, ",") != "GE,platform" {
		t.Errorf("Groups = %v, want flag groups", options.Groups)
	}
	if options.Tenant != "flag-tenant" {
		t.Errorf("Tenant = %q, want flag tenant", options.Tenant)
	}
	if options.Timeout != 5*time.Second {
		t.Errorf("Timeout = %s, want 5s", options.Timeout)
	}
	if !options.JSON {
		t.Error("JSON = false, want true")
	}
	if options.Color != "never" {
		t.Errorf("Color = %q, want never", options.Color)
	}
}
