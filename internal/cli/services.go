package cli

import (
	"fmt"
	"strconv"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/rcook/enmaas-cli/internal/httpapi"
	"github.com/rcook/enmaas-cli/internal/metering"
)

func meteringClient(command *cobra.Command) *metering.Client {
	options := RootOptionsFromCommand(command)
	return metering.New(httpapi.NewWithCACertPool(options.Server, options.Token, options.Timeout, caCertPool(command)))
}

// healthClient builds a token-free metering client for the CLI's
// unauthenticated endpoints — health, readiness, and the standalone
// gateway's public model catalog: the transport carries no bearer, so a
// configured token is never transmitted to endpoints that require no
// credentials. Server, timeout, and private-CA trust follow the global
// configuration.
func healthClient(command *cobra.Command) *metering.Client {
	options := RootOptionsFromCommand(command)
	return metering.New(httpapi.NewWithCACertPool(options.Server, "", options.Timeout, caCertPool(command)))
}

func newHealthCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "Check service health",
		Long:  "Check whether the EnMaaS metering service is responding.",
		Example: "  enmaas health\n" +
			"  enmaas --json health",
		RunE: func(command *cobra.Command, args []string) error {
			health, err := healthClient(command).Health(command.Context())
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, health)
			}
			status := health.Status
			if status == "" {
				status = "ok"
			}
			writeLines(command, "Status: "+status)
			return nil
		},
	}
}

func newReadyCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "ready",
		Short:   "Check service readiness",
		Long:    "Check whether the EnMaaS metering service is ready to serve requests.",
		Example: "  enmaas ready",
		RunE: func(command *cobra.Command, args []string) error {
			health, err := healthClient(command).Ready(command.Context())
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, health)
			}
			status := health.Status
			if status == "" {
				status = "ok"
			}
			writeLines(command, "Status: "+status)
			return nil
		},
	}
}

func newUsageCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "usage",
		Short: "Read usage reports",
		Long:  "Read per-user and batch usage reports from PriceTag metering.",
	}
	command.AddCommand(newUsageUserCommand(), newUsageReportCommand())
	return command
}

func newUsageUserCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "user USERNAME",
		Short:   "Read one user's month-to-date usage",
		Long:    "Read one user's usage totals for the current month.",
		Example: "  enmaas usage user user@example.com",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			report, err := meteringClient(command).UserUsage(command.Context(), args[0])
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, report)
			}
			writeLines(command,
				fmt.Sprintf("Username: %s", report.Username),
				fmt.Sprintf("Month: %s", report.Month),
				fmt.Sprintf("As of: %s", report.AsOf.Format(time.RFC3339)),
				fmt.Sprintf("Requests: %d", report.Totals.Requests),
				fmt.Sprintf("Total tokens: %d", report.Totals.TotalTokens),
				fmt.Sprintf("Estimated cost USD: %.4f", report.Totals.EstimatedCostUSD),
			)
			for _, model := range report.Models {
				writeLines(command, fmt.Sprintf("  %s/%s: %d requests, %d tokens", model.Provider, model.Model, model.Requests, model.TotalTokens))
			}
			return nil
		},
	}
}

func newUsageReportCommand() *cobra.Command {
	var userIDs []string
	var from, to string

	command := &cobra.Command{
		Use:     "report",
		Short:   "Read usage for one or more partner users",
		Long:    "Read a time-bounded usage report for one or more partner users.",
		Example: "  enmaas usage report --user-id 00000000-0000-0000-0000-000000000000 --from 2026-01-01T00:00:00Z --to 2026-02-01T00:00:00Z",
		RunE: func(command *cobra.Command, args []string) error {
			if len(userIDs) == 0 {
				return fmt.Errorf("at least one --user-id is required")
			}
			fromTime, err := time.Parse(time.RFC3339, from)
			if err != nil {
				return fmt.Errorf("--from must be an RFC3339 timestamp")
			}
			toTime, err := time.Parse(time.RFC3339, to)
			if err != nil {
				return fmt.Errorf("--to must be an RFC3339 timestamp")
			}
			if !fromTime.Before(toTime) {
				return fmt.Errorf("--from must be before --to")
			}
			report, err := meteringClient(command).UsageReport(command.Context(), metering.UsageReportRequest{UserIDs: userIDs, From: from, To: to})
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, report)
			}
			writeLines(command,
				fmt.Sprintf("From: %s", report.From.Format(time.RFC3339)),
				fmt.Sprintf("To: %s", report.To.Format(time.RFC3339)),
				fmt.Sprintf("As of: %s", report.AsOf.Format(time.RFC3339)),
				fmt.Sprintf("Users: %d", len(report.Users)),
				fmt.Sprintf("Missing users: %d", len(report.MissingUserIDs)),
			)
			for _, user := range report.Users {
				writeLines(command, fmt.Sprintf("  %s: %d requests, %d tokens, $%.4f", user.UserID, user.Totals.Requests, user.Totals.TotalTokens, user.Totals.EstimatedCostUSD))
			}
			return nil
		},
	}

	command.Flags().StringArrayVar(&userIDs, "user-id", nil, "partner user UUID; repeatable")
	command.Flags().StringVar(&from, "from", "", "RFC3339 inclusive start")
	command.Flags().StringVar(&to, "to", "", "RFC3339 exclusive end")
	return command
}

func newModelsCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "models",
		Short: "Inspect the model catalog",
		Long:  "Inspect the EnMaaS model catalog.",
	}
	command.AddCommand(&cobra.Command{
		Use:     "list",
		Short:   "List available models",
		Long:    "List every model currently available through EnMaaS.",
		Example: "  enmaas models list --json",
		RunE: func(command *cobra.Command, args []string) error {
			models, err := meteringClient(command).Models(command.Context())
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, models)
			}
			if err := writeLines(command, "ID  OWNER"); err != nil {
				return err
			}
			for _, model := range models.Data {
				if err := writeLines(command, fmt.Sprintf("%s  %s", model.ID, model.OwnedBy)); err != nil {
					return err
				}
			}
			return nil
		},
	})
	command.AddCommand(newModelsPublicCommand(), newModelsGatewayCommand(), newModelsRegisterCommand(), newModelsRegisteredCommand(), newModelsUnregisterCommand())
	return command
}

func newModelsPublicCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "public",
		Short: "List the standalone gateway's public model catalog",
		Long: "List the public model catalog served by a standalone EnMaaS gateway (GET /v1/models). " +
			"The endpoint is unauthenticated: no credential is sent, and a configured token is never forwarded to the gateway. " +
			"Point --server at the gateway origin. The catalog lists the models the deployment is configured to route; " +
			"it is not proof of any recipient's model entitlement. Use models list for the metering service's " +
			"credential-protected catalog.",
		Example: "  enmaas --server https://gateway.example.com:8443 models public --json",
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, args []string) error {
			catalog, err := healthClient(command).PublicModels(command.Context())
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, catalog)
			}
			if err := writeLines(command, "ID  OWNER"); err != nil {
				return err
			}
			for _, model := range catalog.Data {
				if err := writeLines(command, publicCatalogCell(model.ID)+"  "+publicCatalogCell(model.OwnedBy)); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func publicCatalogCell(value string) string {
	for _, character := range value {
		if !unicode.IsGraphic(character) {
			return strconv.QuoteToGraphic(value)
		}
	}
	return value
}

func newPolicyCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "policy",
		Short: "Evaluate model access policy",
		Long:  "Evaluate model access policy decisions.",
	}
	command.AddCommand(newPolicyDecideCommand())
	return command
}

func newPolicyDecideCommand() *cobra.Command {
	var subjectID, modelID, action, policyTenant string

	command := &cobra.Command{
		Use:   "decide",
		Short: "Evaluate one model access decision",
		Long:  "Evaluate whether a partner user may invoke or list a model.",
		Example: "  enmaas policy decide --subject-id 00000000-0000-0000-0000-000000000000 --model gpt-4o\n" +
			"  enmaas policy decide --subject-id 00000000-0000-0000-0000-000000000000 --model gpt-4o --policy-tenant default",
		RunE: func(command *cobra.Command, args []string) error {
			// The policy context tenant was previously accepted through a
			// local --tenant flag that shadowed the root flag. Reject an
			// explicit --tenant here rather than silently accepting it as
			// caller tenant identity, which has no effect on policy
			// requests.
			if command.Flags().Changed("tenant") {
				return fmt.Errorf("--tenant is not accepted by policy decide: use --policy-tenant for the policy context tenant")
			}
			if subjectID == "" {
				return fmt.Errorf("--subject-id is required")
			}
			if action != "invoke" && action != "list" {
				return fmt.Errorf("--action must be invoke or list")
			}
			if action == "invoke" && modelID == "" {
				return fmt.Errorf("--model is required when --action is invoke")
			}
			decision, err := meteringClient(command).PolicyDecide(command.Context(), metering.PolicyDecisionRequest{
				Subject:  metering.PolicySubject{Type: "partner_user", ID: subjectID},
				Resource: metering.PolicyResource{Type: "model", ID: modelID},
				Action:   metering.PolicyAction{Name: action},
				Context:  metering.PolicyContext{Tenant: policyTenant},
			})
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, decision)
			}
			writeLines(command,
				fmt.Sprintf("Decision: %s", decision.Decision),
				fmt.Sprintf("Reason: %s", decision.Reason),
				fmt.Sprintf("Action: %s", decision.Action),
				fmt.Sprintf("Model: %s", decision.ModelID),
				fmt.Sprintf("Subject: %s", decision.SubjectID),
				fmt.Sprintf("Tenant: %s", decision.TenantID),
				fmt.Sprintf("Policy version: %s", strconv.FormatInt(decision.PolicyVersion, 10)),
			)
			return nil
		},
	}

	command.Flags().StringVar(&subjectID, "subject-id", "", "policy subject UUID")
	command.Flags().StringVar(&modelID, "model", "", "model ID")
	command.Flags().StringVar(&action, "action", "invoke", "policy action: invoke or list")
	command.Flags().StringVar(&policyTenant, "policy-tenant", "default", "tenant in the policy decision context")
	return command
}
