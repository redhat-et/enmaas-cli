package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rcook/enmaas-cli/internal/apikeys"
	"github.com/rcook/enmaas-cli/internal/httpapi"
)

func apiKeyClient(command *cobra.Command) *apikeys.Client {
	options := RootOptionsFromCommand(command)
	// The key service authenticates with trusted identity headers on both
	// deployment targets, and the single-server fork rejects API-key bearer
	// headers on key creation, so the transport is built without a bearer
	// token even when one is configured.
	return apikeys.New(
		httpapi.NewWithCACertPool(options.Server, "", options.Timeout, caCertPool(command)),
		apikeys.Identity{Username: options.Username, Groups: options.Groups, Tenant: options.Tenant},
	)
}

func newKeysCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "keys",
		Short: "Manage EnMaaS API keys",
		Long:  "Create, inspect, revoke, and validate EnMaaS API keys.",
	}
	command.AddCommand(
		newKeysCreateCommand(),
		newKeysListCommand(),
		newKeysConfigCommand(),
		newKeysGetCommand(),
		newKeysRevokeCommand(),
		newKeysValidateCommand(),
	)
	return command
}

func newKeysCreateCommand() *cobra.Command {
	var request apikeys.CreateRequest
	var labels []string
	var expiresIn string

	command := &cobra.Command{
		Use:   "create",
		Short: "Create an API key",
		Long:  "Create a named or ephemeral EnMaaS API key for a trusted caller.",
		Example: "  enmaas keys create --name ci-key --expires-in 1h\n" +
			"  enmaas keys create --ephemeral",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, args []string) error {
			options := RootOptionsFromCommand(command)
			if !request.Ephemeral && strings.TrimSpace(request.Name) == "" {
				return fmt.Errorf("--name is required unless --ephemeral is set")
			}
			if options.Username == "" || len(options.Groups) == 0 {
				return fmt.Errorf("--username and --groups are required to create keys")
			}
			request.Labels = parseLabels(labels)
			if expiresIn != "" {
				request.ExpiresIn = expiresIn
			}
			// The key transport deliberately sends no bearer. Both the
			// effective token and the ambient environment value are configured
			// credentials and must stay out of diagnostics, including when an
			// explicit flag overrides or empties the effective value.
			client := apiKeyClient(command)
			diagnosticBearers := []string{options.Token, os.Getenv("ENMAAS_TOKEN")}
			response, err := client.Create(command.Context(), request, diagnosticBearers...)
			if err != nil {
				return err
			}
			if options.JSON {
				err = writeJSON(command, response)
			} else {
				err = writeLines(command,
					"API key created",
					fmt.Sprintf("  ID: %s", response.ID),
					fmt.Sprintf("  Name: %s", response.Name),
					fmt.Sprintf("  Key: %s", response.Key),
					fmt.Sprintf("  Prefix: %s", response.KeyPrefix),
					fmt.Sprintf("  Created: %s", response.CreatedAt),
				)
			}
			if err != nil {
				// The destination error and returned identifier can contain key
				// material or a configured credential. Guard both ID
				// representations against the configured credentials and the
				// newly issued key; print the exact ID only when safe.
				guarded := append(append([]string{}, diagnosticBearers...), strings.TrimSpace(response.Key))
				quotedID := strconv.Quote(response.ID)
				safeID := !client.CredentialsOverlapIdentifier(response.ID, guarded...) &&
					!client.CredentialsOverlapIdentifier(quotedID, guarded...)
				target := "the caller's recent keys, including ephemeral keys,"
				if safeID {
					target = "key ID " + quotedID
				}
				return fmt.Errorf("API key creation was confirmed, but credential delivery failed. Reconcile %s before retrying.", target)
			}
			return nil
		},
	}

	command.Flags().StringVar(&request.Name, "name", "", "key name")
	command.Flags().StringVar(&request.Description, "description", "", "key description")
	command.Flags().StringVar(&request.Subscription, "subscription", "", "subscription stored verbatim")
	command.Flags().StringVar(&expiresIn, "expires-in", "", "duration such as 30d, 6h, or 90m")
	command.Flags().BoolVar(&request.Ephemeral, "ephemeral", false, "create an ephemeral key")
	command.Flags().StringArrayVar(&labels, "label", nil, "label key=value; repeatable")
	return command
}

func newKeysListCommand() *cobra.Command {
	var statuses []string
	var filterUsername, subscription, sortBy, sortOrder string
	var includeEphemeral bool
	var limit, offset int

	command := &cobra.Command{
		Use:   "list",
		Short: "List API keys",
		Long: "List API keys, with optional status, username, and pagination filters. The caller identity " +
			"comes from --username or ENMAAS_USERNAME; --filter-username searches a different user's keys " +
			"and the server decides whether the caller is authorized to see them.",
		Example: "  enmaas keys list --status active --limit 20\n" +
			"  enmaas --username admin@example.com keys list --filter-username user@example.com",
		RunE: func(command *cobra.Command, args []string) error {
			options := RootOptionsFromCommand(command)
			if options.Username == "" {
				return fmt.Errorf("--username is required to list keys")
			}
			request := apikeys.SearchRequest{
				Filters: &apikeys.SearchFilters{
					Username: filterUsername, Status: statuses, Subscription: subscription, IncludeEphemeral: includeEphemeral,
				},
				Sort:       &apikeys.SortParams{By: sortBy, Order: sortOrder},
				Pagination: &apikeys.PaginationParams{Limit: limit, Offset: offset},
			}
			response, err := apiKeyClient(command).Search(command.Context(), request)
			if err != nil {
				return err
			}
			if options.JSON {
				return writeJSON(command, response)
			}
			writeLines(command, "ID  NAME  USERNAME  STATUS  CREATED")
			for _, key := range response.Data {
				writeLines(command, fmt.Sprintf("%s  %s  %s  %s  %s", key.ID, key.Name, key.Username, key.Status, key.CreationDate))
			}
			return nil
		},
	}

	command.Flags().StringArrayVar(&statuses, "status", nil, "status filter; repeatable")
	command.Flags().StringVar(&filterUsername, "filter-username", "", "username search filter, independent of the caller identity")
	command.Flags().StringVar(&subscription, "subscription", "", "subscription filter")
	command.Flags().BoolVar(&includeEphemeral, "include-ephemeral", false, "include ephemeral keys")
	command.Flags().StringVar(&sortBy, "sort-by", "created_at", "sort field")
	command.Flags().StringVar(&sortOrder, "sort-order", "desc", "sort direction")
	command.Flags().IntVar(&limit, "limit", 50, "page size")
	command.Flags().IntVar(&offset, "offset", 0, "page offset")
	return command
}

func newKeysConfigCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "config",
		Short:   "Read API key configuration",
		Long:    "Read key expiration limits from the EnMaaS API key service.",
		Example: "  enmaas keys config --json",
		RunE: func(command *cobra.Command, args []string) error {
			config, err := apiKeyClient(command).Config(command.Context())
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, config)
			}
			writeLines(command,
				fmt.Sprintf("Maximum expiration days: %d", config.MaxExpirationDays),
				fmt.Sprintf("Ephemeral maximum expiration: %s", config.EphemeralMaxExpiration),
			)
			return nil
		},
	}
}

func newKeysGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "get ID",
		Short:   "Get API key metadata",
		Long:    "Read one API key's metadata by its ID.",
		Example: "  enmaas keys get 00000000-0000-0000-0000-000000000000",
		Args:    validateExactKeyArgs,
		RunE: func(command *cobra.Command, args []string) error {
			if RootOptionsFromCommand(command).Username == "" {
				return fmt.Errorf("--username is required to get keys")
			}
			key, err := apiKeyClient(command).Get(command.Context(), args[0])
			if err != nil {
				return err
			}
			return renderAPIKey(command, key)
		},
	}
}

func newKeysRevokeCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "revoke ID",
		Short:   "Revoke an API key",
		Long:    "Revoke one API key by its ID.",
		Example: "  enmaas keys revoke 00000000-0000-0000-0000-000000000000",
		Args:    validateExactKeyArgs,
		RunE: func(command *cobra.Command, args []string) error {
			if RootOptionsFromCommand(command).Username == "" {
				return fmt.Errorf("--username is required to revoke keys")
			}
			key, err := apiKeyClient(command).Revoke(command.Context(), args[0])
			if err != nil {
				return err
			}
			return renderAPIKey(command, key)
		},
	}
}

func validateExactKeyArgs(command *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(command, args); err != nil {
		return err
	}
	id := args[0]
	configuredToken := RootOptionsFromCommand(command).Token
	// An explicit flag takes precedence for authentication. The environment
	// value is still a credential even when the flag overrides it.
	environmentToken := strings.TrimSpace(os.Getenv("ENMAAS_TOKEN"))
	if id != "" && (id == configuredToken || id == environmentToken) {
		return fmt.Errorf("expected a key identifier, not an authentication credential")
	}
	return nil
}

func newKeysValidateCommand() *cobra.Command {
	var key, keyFile string
	command := &cobra.Command{
		Use:   "validate",
		Short: "Validate a complete API key",
		Long:  "Validate a complete API key value and inspect its resolved identity.",
		Example: "  enmaas keys validate --key sk-example\n" +
			"  enmaas keys validate --key-file /path/to/key",
		RunE: func(command *cobra.Command, args []string) error {
			if keyFile != "" {
				content, err := os.ReadFile(keyFile)
				if err != nil {
					return fmt.Errorf("read key file: %w", err)
				}
				key = strings.TrimSpace(string(content))
			}
			if key == "" {
				return fmt.Errorf("set --key or --key-file")
			}
			result, err := apiKeyClient(command).Validate(command.Context(), key)
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, result)
			}
			writeLines(command,
				fmt.Sprintf("Valid: %s", strconv.FormatBool(result.Valid)),
				fmt.Sprintf("Key ID: %s", result.KeyID),
				fmt.Sprintf("Username: %s", result.Username),
				fmt.Sprintf("Reason: %s", result.Reason),
			)
			return nil
		},
	}
	command.Flags().StringVar(&key, "key", "", "complete API key")
	command.Flags().StringVar(&keyFile, "key-file", "", "file containing the complete API key")
	return command
}

func renderAPIKey(command *cobra.Command, key apikeys.APIKey) error {
	if RootOptionsFromCommand(command).JSON {
		return writeJSON(command, key)
	}
	writeLines(command,
		fmt.Sprintf("ID: %s", key.ID),
		fmt.Sprintf("Name: %s", key.Name),
		fmt.Sprintf("Username: %s", key.Username),
		fmt.Sprintf("Status: %s", key.Status),
		fmt.Sprintf("Created: %s", key.CreationDate),
		fmt.Sprintf("Expires: %s", key.ExpirationDate),
		fmt.Sprintf("Ephemeral: %s", strconv.FormatBool(key.Ephemeral)),
	)
	return nil
}

func parseLabels(values []string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	labels := make(map[string]string, len(values))
	for _, value := range values {
		if key, labelValue, found := strings.Cut(value, "="); found && key != "" {
			labels[key] = labelValue
		}
	}
	return labels
}
