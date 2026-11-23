package cli

import (
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/rcook/enmaas-cli/internal/metering"
)

func newQuotaCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "quota",
		Short: "Manage monthly user quotas",
		Long:  "Read and update the global monthly user quota policy.",
	}
	command.AddCommand(newQuotaGetCommand(), newQuotaSetCommand())
	return command
}

func newQuotaGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "get",
		Short:   "Read the global monthly quota policy",
		Long:    "Read the global monthly dollar and token quota policy.",
		Example: "  enmaas quota get --json",
		RunE: func(command *cobra.Command, args []string) error {
			client, err := quotaClient(command)
			if err != nil {
				return err
			}
			policy, err := client.GetQuotaPolicy(command.Context())
			if err != nil {
				return err
			}
			return renderQuotaPolicy(command, policy)
		},
	}
}

func newQuotaSetCommand() *cobra.Command {
	var monthlyUSD float64
	var monthlyTokens int64

	command := &cobra.Command{
		Use:     "set",
		Short:   "Update the global monthly quota policy",
		Long:    "Update the global monthly dollar and optional token quota policy.",
		Example: "  enmaas quota set --monthly-usd 100",
		RunE: func(command *cobra.Command, args []string) error {
			if monthlyUSD <= 0 {
				return fmt.Errorf("--monthly-usd must be greater than zero")
			}
			client, err := quotaClient(command)
			if err != nil {
				return err
			}
			update := metering.QuotaPolicyUpdate{DefaultMonthlyUSD: &monthlyUSD}
			if command.Flags().Changed("monthly-tokens") {
				if monthlyTokens < 0 {
					return fmt.Errorf("--monthly-tokens must be greater than or equal to zero")
				}
				update.DefaultMonthlyTokens = &monthlyTokens
			}
			policy, err := client.SetQuotaPolicy(command.Context(), update)
			if err != nil {
				return err
			}
			return renderQuotaPolicy(command, policy)
		},
	}

	command.Flags().Float64Var(&monthlyUSD, "monthly-usd", 0, "default monthly dollar quota per user")
	command.Flags().Int64Var(&monthlyTokens, "monthly-tokens", 0, "default monthly token quota per user")
	return command
}

func quotaClient(command *cobra.Command) (*metering.Client, error) {
	options := RootOptionsFromCommand(command)
	if options.Token == "" {
		return nil, fmt.Errorf("--token or ENMAAS_TOKEN is required for quota administration")
	}
	client := meteringClient(command)
	if err := client.LoginWithAPIKey(command.Context(), options.Token); err != nil {
		return nil, err
	}
	return client, nil
}

func renderQuotaPolicy(command *cobra.Command, policy metering.QuotaPolicy) error {
	if RootOptionsFromCommand(command).JSON {
		return writeJSON(command, policy)
	}
	writeLines(command,
		fmt.Sprintf("Monthly USD quota: %.2f", policy.DefaultMonthlyUSD),
		fmt.Sprintf("Monthly token quota: %d", policy.DefaultMonthlyTokens),
		fmt.Sprintf("Enforced: %s", strconv.FormatBool(policy.Enforced)),
	)
	return nil
}
