package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/rcook/enmaas-cli/internal/apikeys"
	"github.com/rcook/enmaas-cli/internal/httpapi"
	"github.com/rcook/enmaas-cli/internal/metering"
)

func newUsersCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "users",
		Short: "Manage partner users",
		Long:  "Create, list, provision, deactivate, and reactivate partner users.",
	}
	command.AddCommand(
		newUsersCreateCommand(),
		newUsersBulkCreateCommand(),
		newUsersProvisionCommand(),
		newUsersListCommand(),
		newUsersDeactivateCommand(),
		newUsersReactivateCommand(),
	)
	return command
}

func newUsersCreateCommand() *cobra.Command {
	var userID, email, firstName, lastName string

	command := &cobra.Command{
		Use:     "create",
		Short:   "Create one partner user",
		Long:    "Create one partner user from a stable UUID and tag set.",
		Example: "  enmaas users create --email user@example.com --first-name Given --last-name Family",
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, args []string) error {
			if strings.TrimSpace(email) == "" {
				return fmt.Errorf("--email is required")
			}
			if userID == "" {
				userID = uuid.NewString()
			}
			user, err := meteringClient(command).CreatePartnerUser(command.Context(), metering.CreatePartnerUserRequest{
				UserID: userID,
				Tags:   partnerUserTags(email, firstName, lastName),
			}, os.Getenv("ENMAAS_TOKEN"))
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, user)
			}
			writeLines(command,
				"Partner user created",
				fmt.Sprintf("  ID: %s", user.UserID),
				fmt.Sprintf("  Email: %s", email),
				fmt.Sprintf("  Active: %s", strconv.FormatBool(user.Active)),
			)
			return nil
		},
	}

	command.Flags().StringVar(&userID, "user-id", "", "partner user UUID; generated when omitted")
	command.Flags().StringVar(&email, "email", "", "user email")
	command.Flags().StringVar(&firstName, "first-name", "", "user first name")
	command.Flags().StringVar(&lastName, "last-name", "", "user last name")
	return command
}

func newUsersBulkCreateCommand() *cobra.Command {
	var count int
	var emailPrefix, keyNamePrefix string
	var createKeys bool
	var maasServer, maasUsername string
	var maasGroups []string

	command := &cobra.Command{
		Use:   "bulk-create",
		Short: "Create partner users and optionally create API keys",
		Long: "Create multiple partner users and optionally create one API key per user. " +
			"Keys are created under the MaaS operator identity given by --maas-username: they are not " +
			"associated with the created users, are not revoked when those users are deactivated, expire " +
			"after 30 days, and their one-time secret values are discarded. This command is intended for " +
			"synthetic test-data generation, not credential delivery.",
		Example: "  enmaas users bulk-create --count 10 --create-keys --maas-server http://127.0.0.1:18080 --maas-username admin --maas-groups GE",
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, args []string) error {
			if count <= 0 {
				return fmt.Errorf("--count must be greater than zero")
			}
			if createKeys && (maasServer == "" || maasUsername == "" || len(maasGroups) == 0) {
				return fmt.Errorf("--maas-server, --maas-username, and --maas-groups are required with --create-keys")
			}

			users := meteringClient(command)
			configuredBearer := os.Getenv("ENMAAS_TOKEN")
			var keys *apikeys.Client
			if createKeys {
				if err := validateServiceURL(maasServer); err != nil {
					return fmt.Errorf("--maas-server: %w", err)
				}
				keys = apikeys.New(httpapi.NewWithCACertPool(maasServer, "", RootOptionsFromCommand(command).Timeout, caCertPool(command)), apikeys.Identity{
					Username: maasUsername,
					Groups:   maasGroups,
				})
			}

			createdUsers, createdKeys := 0, 0
			withProgress := func(err error) error {
				return fmt.Errorf("bulk creation stopped (created_users=%d created_keys=%d): %w", createdUsers, createdKeys, err)
			}
			for index := 1; index <= count; index++ {
				random := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
				email := fmt.Sprintf("%s-%s@example.com", emailPrefix, random)
				userID := uuid.NewString()
				_, err := users.CreatePartnerUser(command.Context(), metering.CreatePartnerUserRequest{
					UserID: userID,
					Tags:   partnerUserTags(email, "Bulk", strconv.Itoa(index)),
				}, configuredBearer)
				if err != nil {
					return withProgress(err)
				}
				createdUsers++
				if keys == nil {
					continue
				}
				keyName := fmt.Sprintf("%s-%s", keyNamePrefix, random)
				key, err := keys.Create(command.Context(), apikeys.CreateRequest{
					Name:      keyName,
					ExpiresIn: "30d",
					Labels:    map[string]string{"source": "enmaas-cli"},
				})
				if err != nil {
					return withProgress(err)
				}
				if key.ID == "" || key.Name != keyName {
					return withProgress(fmt.Errorf("key service returned an incomplete response"))
				}
				createdKeys++
			}

			result := struct {
				CreatedUsers int `json:"created_users"`
				CreatedKeys  int `json:"created_keys"`
			}{CreatedUsers: createdUsers, CreatedKeys: createdKeys}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, result)
			}
			writeLines(command,
				fmt.Sprintf("created_users=%d", result.CreatedUsers),
				fmt.Sprintf("created_keys=%d", result.CreatedKeys),
			)
			return nil
		},
	}

	command.Flags().IntVar(&count, "count", 1, "number of users to create")
	command.Flags().StringVar(&emailPrefix, "email-prefix", "enmaas-cli-user", "generated email prefix")
	command.Flags().StringVar(&keyNamePrefix, "key-name-prefix", "enmaas-cli", "generated API key name prefix")
	command.Flags().BoolVar(&createKeys, "create-keys", false, "create one API key per user")
	command.Flags().StringVar(&maasServer, "maas-server", "", "EnMaaS API server used to create keys")
	command.Flags().StringVar(&maasUsername, "maas-username", "", "trusted key-service caller username")
	command.Flags().StringSliceVar(&maasGroups, "maas-groups", nil, "trusted key-service caller groups")
	return command
}

func newUsersProvisionCommand() *cobra.Command {
	var subject, name, role string
	var active bool

	command := &cobra.Command{
		Use:     "provision",
		Short:   "Provision or update a management login",
		Long:    "Provision or update a standalone management login and its role.",
		Example: "  enmaas users provision --subject admin --name 'Platform Admin' --role super_admin --active",
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, args []string) error {
			if strings.TrimSpace(subject) == "" || strings.TrimSpace(name) == "" {
				return fmt.Errorf("--subject and --name are required")
			}
			if role != "" && role != "user" && role != "admin" && role != "super_admin" {
				return fmt.Errorf("--role must be user, admin, or super_admin")
			}
			request := metering.LoginProvision{Subject: subject, Name: name, Role: role}
			if command.Flags().Changed("active") {
				request.Active = &active
			}
			user, err := meteringClient(command).ProvisionLogin(command.Context(), request)
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, user)
			}
			writeLines(command,
				"Management user provisioned",
				fmt.Sprintf("  ID: %s", user.UserID),
				fmt.Sprintf("  Subject: %s", subject),
				fmt.Sprintf("  Role: %s", user.Role),
				fmt.Sprintf("  Active: %s", strconv.FormatBool(user.Active)),
			)
			return nil
		},
	}

	command.Flags().StringVar(&subject, "subject", "", "management login subject")
	command.Flags().StringVar(&name, "name", "", "display name")
	command.Flags().StringVar(&role, "role", "", "user, admin, or super_admin")
	command.Flags().BoolVar(&active, "active", true, "explicitly set the account active state")
	return command
}

func newUsersListCommand() *cobra.Command {
	var limit, offset int
	var includeInactive bool

	command := &cobra.Command{
		Use:     "list",
		Short:   "List partner users",
		Long:    "List partner users with pagination and optional inactive-user inclusion.",
		Example: "  enmaas users list --limit 50 --offset 100 --include-inactive",
		RunE: func(command *cobra.Command, args []string) error {
			// Every verified PriceTag revision rejects non-positive limits
			// and negative offsets on the partner user listing. Each also
			// enforces a revision-specific maximum page size and rejects
			// oversized limits with HTTP 400 (100 on the published
			// single-server revision, 500 on the source build and the main
			// line), so the CLI validates only what every revision agrees
			// on and forwards any positive limit, letting the service
			// apply its own bound rather than guessing a shared value.
			if limit < 1 {
				return fmt.Errorf("--limit must be greater than or equal to one")
			}
			if offset < 0 {
				return fmt.Errorf("--offset must be greater than or equal to zero")
			}
			page, err := meteringClient(command).ListPartnerUsers(command.Context(), limit, offset, includeInactive)
			if err != nil {
				return err
			}
			if RootOptionsFromCommand(command).JSON {
				return writeJSON(command, page)
			}
			writeLines(command, "ID  EMAIL  ACTIVE")
			for _, user := range page.Users {
				email, _ := user.Tags["email"].(string)
				writeLines(command, fmt.Sprintf("%s  %s  %s", user.UserID, email, strconv.FormatBool(user.Active)))
			}
			return nil
		},
	}

	command.Flags().IntVar(&limit, "limit", 50, "page size")
	command.Flags().IntVar(&offset, "offset", 0, "page offset")
	command.Flags().BoolVar(&includeInactive, "include-inactive", false, "include inactive users")
	return command
}

func newUsersDeactivateCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "deactivate ID",
		Short:   "Deactivate a partner user",
		Long:    "Deactivate one partner user by its UUID.",
		Example: "  enmaas users deactivate 00000000-0000-0000-0000-000000000000",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			user, err := meteringClient(command).DeactivatePartnerUser(command.Context(), args[0])
			if err != nil {
				return err
			}
			return renderPartnerUser(command, user)
		},
	}
}

func newUsersReactivateCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "reactivate ID",
		Short:   "Reactivate a partner user",
		Long:    "Reactivate one previously deactivated partner user by its UUID.",
		Example: "  enmaas users reactivate 00000000-0000-0000-0000-000000000000",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			user, err := meteringClient(command).ReactivatePartnerUser(command.Context(), args[0])
			if err != nil {
				return err
			}
			return renderPartnerUser(command, user)
		},
	}
}

func renderPartnerUser(command *cobra.Command, user metering.PartnerUser) error {
	if RootOptionsFromCommand(command).JSON {
		return writeJSON(command, user)
	}
	lines := []string{
		"Partner user",
		fmt.Sprintf("  ID: %s", user.UserID),
		fmt.Sprintf("  Active: %s", strconv.FormatBool(user.Active)),
	}
	if user.KeysRevoked != nil {
		lines = append(lines, fmt.Sprintf("  Keys revoked: %d", *user.KeysRevoked))
	}
	writeLines(command, lines...)
	return nil
}

func partnerUserTags(email, firstName, lastName string) map[string]any {
	tags := map[string]any{"email": email}
	if firstName != "" {
		tags["first_name"] = firstName
	}
	if lastName != "" {
		tags["last_name"] = lastName
	}
	return tags
}
