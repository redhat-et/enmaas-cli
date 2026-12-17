package cli

import (
	"fmt"

	"github.com/rcook/enmaas-cli/internal/modelregistry"
	"github.com/spf13/cobra"
)

func registryTracingGuard() error {
	if gatewayHeaderTracingEnabled {
		return fmt.Errorf("model registry refuses HTTP/2 debug tracing. Disable it in GODEBUG and retry.")
	}
	return nil
}

func registryClient(command *cobra.Command) *modelregistry.Client {
	options := RootOptionsFromCommand(command)
	return modelregistry.New(options.Server, options.Token, options.Timeout, caCertPool(command))
}
func newModelsRegisterCommand() *cobra.Command {
	var d modelregistry.Definition
	command := &cobra.Command{
		Use:     "register ID",
		Short:   "Register a standalone upstream model",
		Long:    "Register a model through the standalone registry using a root operator bearer token. The credential is a preconfigured server-side alias; the CLI never contacts the upstream endpoint. Use --server https://127.0.0.1:18088 --ca-file registry.pem through an SSH tunnel. Obtain the registry certificate through a trusted channel; TLS authenticates the service before the operator bearer is sent.",
		Example: "  enmaas --server https://127.0.0.1:18088 --ca-file registry.pem --timeout 3m models register qwen --upstream-model Qwen/Qwen3 --endpoint http://10.0.0.4:8000 --credential qwen --input-usd-per-million 0 --output-usd-per-million 0",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := registryTracingGuard(); err != nil {
				return err
			}
			if len(args) != 1 {
				return fmt.Errorf("models register requires exactly one model ID")
			}
			d.ID = args[0]
			return modelregistry.ValidateID(d.ID)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, flag := range []string{"upstream-model", "endpoint", "credential", "input-usd-per-million", "output-usd-per-million"} {
				if !cmd.Flags().Changed(flag) {
					return fmt.Errorf("models register requires --%s", flag)
				}
			}
			if err := d.Validate(); err != nil {
				return err
			}
			receipt, err := registryClient(cmd).Register(cmd.Context(), d)
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(cmd).JSON {
				return writeJSON(cmd, receipt)
			}
			return writeLines(cmd, "Registered model: "+receipt.Model.ID)
		},
	}
	flags := command.Flags()
	flags.StringVar(&d.Model, "upstream-model", "", "upstream model name (required)")
	flags.StringVar(&d.Endpoint, "endpoint", "", "upstream origin; registry requires allowlisted private IPv4 over HTTP (required)")
	flags.IntVar(&d.Context, "context", 32768, "context token limit, at most 262144 and greater than output")
	flags.IntVar(&d.Output, "output", 8192, "positive output token limit, less than context")
	flags.StringVar(&d.Credential, "credential", "", "server-side alias matching [a-z][a-z0-9_-]{0,31}, never a key or file path (required)")
	flags.Float64Var(&d.InputUSDPerMillion, "input-usd-per-million", 0, "input price per million tokens, 0..999999.9999, at most 4 decimal places (required)")
	flags.Float64Var(&d.OutputUSDPerMillion, "output-usd-per-million", 0, "output price per million tokens, 0..999999.9999, at most 4 decimal places (required)")
	return command
}
func newModelsRegisteredCommand() *cobra.Command {
	return &cobra.Command{Use: "registered", Short: "List standalone model registrations", Long: "List complete model definitions from the standalone registry using a root operator bearer token. Select the registry with --server; HTTPS with a trusted registry certificate is required even through an SSH tunnel.", Example: "  enmaas --server https://127.0.0.1:18088 --ca-file registry.pem --timeout 3m models registered --json", Args: func(cmd *cobra.Command, args []string) error {
		if err := registryTracingGuard(); err != nil {
			return err
		}
		return cobra.NoArgs(cmd, args)
	},
		RunE: func(cmd *cobra.Command, _ []string) error {
			catalog, err := registryClient(cmd).Models(cmd.Context())
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(cmd).JSON {
				return writeJSON(cmd, catalog)
			}
			if err := writeLines(cmd, "ID  MODEL  ENDPOINT  CONTEXT  OUTPUT  CREDENTIAL  INPUT_USD_PER_MILLION  OUTPUT_USD_PER_MILLION"); err != nil {
				return err
			}
			for _, d := range catalog.Models {
				if err := writeLines(cmd, fmt.Sprintf("%s  %s  %s  %d  %d  %s  %g  %g", d.ID, d.Model, d.Endpoint, d.Context, d.Output, d.Credential, d.InputUSDPerMillion, d.OutputUSDPerMillion)); err != nil {
					return err
				}
			}
			return nil
		}}
}
func newModelsUnregisterCommand() *cobra.Command {
	return &cobra.Command{Use: "unregister ID", Short: "Remove a standalone model registration", Long: "Remove a model from the standalone registry using a root operator bearer token. If confirmation fails, reconcile with models registered before retrying.", Example: "  enmaas --server https://127.0.0.1:18088 --ca-file registry.pem --timeout 3m models unregister org/qwen:mini", Args: func(cmd *cobra.Command, args []string) error {
		if err := registryTracingGuard(); err != nil {
			return err
		}
		if len(args) != 1 {
			return fmt.Errorf("models unregister requires exactly one model ID")
		}
		return modelregistry.ValidateID(args[0])
	},
		RunE: func(cmd *cobra.Command, args []string) error {
			receipt, err := registryClient(cmd).Unregister(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(cmd).JSON {
				return writeJSON(cmd, receipt)
			}
			return writeLines(cmd, "Removed model: "+receipt.ID)
		}}
}
