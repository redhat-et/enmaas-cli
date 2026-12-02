package cli

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/rcook/enmaas-cli/internal/httpapi"
	"github.com/rcook/enmaas-cli/internal/metering"
	"github.com/spf13/cobra"
)

func newQuotaCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "quota",
		Short: "Manage monthly user quotas",
		Long:  "Read and update the global monthly user quota policy.",
	}
	command.AddCommand(newQuotaMeCommand(), newQuotaGetCommand(), newQuotaSetCommand())
	return command
}

func newQuotaMeCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "me",
		Short:   "Read your monthly quota",
		Long:    "Read the authenticated caller's monthly dollar and token quota. The server determines the caller from the API key and ignores any other user selection.",
		Example: "  enmaas quota me --token $ENMAAS_TOKEN",
		RunE: func(command *cobra.Command, args []string) error {
			client, err := quotaClient(command)
			if err != nil {
				return err
			}
			quota, err := client.UserQuota(command.Context())
			if err != nil {
				return err
			}
			return renderUserQuota(command, quota)
		},
	}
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
	// Quota sessions authenticate with the API key in the login form and the
	// session cookie afterwards; both platform contracts ignore bearer
	// headers on these routes, so the transport is built without one to keep
	// the API key out of every post-login request.
	client := metering.New(httpapi.NewWithCACertPool(options.Server, "", options.Timeout, caCertPool(command)))
	// An explicit empty Origin keeps the opt-out from automatic session
	// headers, including when an empty flag overrides the environment.
	if _, configured := os.LookupEnv("ENMAAS_ORIGIN"); configured || command.Flags().Changed("origin") {
		client.SetOrigin(options.Origin)
	}
	if err := client.LoginWithAPIKey(command.Context(), options.Token); err != nil {
		return nil, err
	}
	return client, nil
}

func renderUserQuota(command *cobra.Command, quota metering.UserQuota) error {
	if RootOptionsFromCommand(command).JSON {
		return writeJSON(command, quota)
	}
	remaining := quota.LimitUSD - quota.SpentUSD
	if remaining < 0 {
		remaining = 0
	}
	writeLines(command,
		fmt.Sprintf("Username: %s", quota.Username),
		fmt.Sprintf("Month: %s", quota.Month),
		fmt.Sprintf("Monthly USD quota: $%.2f", quota.LimitUSD),
		fmt.Sprintf("Monthly USD spent: $%.2f", quota.SpentUSD),
		fmt.Sprintf("Monthly USD remaining: $%.2f", remaining),
		fmt.Sprintf("Monthly token limit: %d", quota.TokenLimit),
		fmt.Sprintf("Enforced: %s", strconv.FormatBool(quota.Enforced)),
		fmt.Sprintf("Resets: %s", quota.MonthEnds.Format(time.RFC3339)),
		fmt.Sprintf("Denials this month: %d", quota.DenialsThisMonth),
	)
	return nil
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
