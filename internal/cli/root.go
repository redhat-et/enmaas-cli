package cli

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const defaultTimeout = 30 * time.Second

type RootOptions struct {
	Server   string
	Token    string
	Username string
	Groups   []string
	Tenant   string
	Timeout  time.Duration
	JSON     bool
	Color    string
}

func NewRootOptions() *RootOptions {
	return &RootOptions{
		Server:  "http://localhost:8080",
		Timeout: defaultTimeout,
		Color:   "auto",
	}
}

func (options *RootOptions) LoadEnvironment() {
	if value := strings.TrimSpace(os.Getenv("ENMAAS_SERVER")); value != "" {
		options.Server = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_TOKEN")); value != "" {
		options.Token = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_USERNAME")); value != "" {
		options.Username = value
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_GROUPS")); value != "" {
		options.Groups = strings.Split(value, ",")
	}
	if value := strings.TrimSpace(os.Getenv("ENMAAS_TENANT")); value != "" {
		options.Tenant = value
	}
}

func NewRootCommand(stdout, stderr io.Writer) *cobra.Command {
	options := NewRootOptions()
	options.LoadEnvironment()

	command := &cobra.Command{
		Use:   "enmaas",
		Short: "Manage EnMaaS API resources",
		Long: "enmaas is a command-line client for EnMaaS API keys and PriceTag metering.\n" +
			"Use the focused command groups to manage keys, usage, models, and policy.",
		Example: "  enmaas --server https://dashboard.example.com health\n" +
			"  enmaas --server https://dashboard.example.com --json models list",
		Version:       "0.1.0",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			resolved := RootOptionsFromCommand(cmd)
			if resolved.Server == "" {
				return errors.New("--server or ENMAAS_SERVER is required")
			}
			parsed, err := url.Parse(resolved.Server)
			if err != nil || parsed.Scheme == "" || parsed.Host == "" {
				return fmt.Errorf("invalid server URL %q", resolved.Server)
			}
			if resolved.Timeout <= 0 {
				return errors.New("--timeout must be greater than zero")
			}
			switch resolved.Color {
			case "auto", "always", "never":
			default:
				return fmt.Errorf("invalid --color value %q: use auto, always, or never", resolved.Color)
			}
			return nil
		},
	}

	flags := command.PersistentFlags()
	flags.StringVar(&options.Server, "server", options.Server, "EnMaaS API server URL")
	flags.StringVar(&options.Token, "token", options.Token, "EnMaaS API bearer token")
	flags.StringVar(&options.Username, "username", options.Username, "trusted caller identity sent as X-MaaS-Username")
	flags.StringSliceVar(&options.Groups, "groups", options.Groups, "caller groups sent as X-MaaS-Group")
	flags.StringVar(&options.Tenant, "tenant", options.Tenant, "tenant sent as X-MaaS-Tenant")
	flags.DurationVar(&options.Timeout, "timeout", options.Timeout, "API request timeout")
	flags.BoolVar(&options.JSON, "json", false, "output stable JSON")
	flags.StringVar(&options.Color, "color", options.Color, "when to emit ANSI color: auto, always, or never")

	command.SetOut(stdout)
	command.SetErr(stderr)
	command.AddCommand(
		newHealthCommand(),
		newReadyCommand(),
		newKeysCommand(),
		newUsageCommand(),
		newModelsCommand(),
		newPolicyCommand(),
		newUsersCommand(),
		newQuotaCommand(),
	)
	return command
}

func RootOptionsFromCommand(command *cobra.Command) *RootOptions {
	options := NewRootOptions()
	options.LoadEnvironment()

	flags := command.Flags()
	if flags.Changed("server") {
		options.Server, _ = flags.GetString("server")
	}
	if flags.Changed("token") {
		options.Token, _ = flags.GetString("token")
	}
	if flags.Changed("username") {
		options.Username, _ = flags.GetString("username")
	}
	if flags.Changed("groups") {
		options.Groups, _ = flags.GetStringSlice("groups")
	}
	if flags.Changed("tenant") {
		options.Tenant, _ = flags.GetString("tenant")
	}
	if flags.Changed("timeout") {
		options.Timeout, _ = flags.GetDuration("timeout")
	}
	if flags.Changed("json") {
		options.JSON, _ = flags.GetBool("json")
	}
	if flags.Changed("color") {
		options.Color, _ = flags.GetString("color")
	}
	return options
}
