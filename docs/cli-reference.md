# EnMaaS CLI Reference

`enmaas` is a Go command-line client for EnMaaS API keys and PriceTag metering.

## Global options

| Flag | Environment variable | Description |
|---|---|---|
| `--server` | `ENMAAS_SERVER` | API server URL. Defaults to `http://localhost:8080`. |
| `--token` | `ENMAAS_TOKEN` | Bearer token or complete API key, depending on the command. |
| `--username` | `ENMAAS_USERNAME` | Trusted caller identity sent as `X-MaaS-Username`. |
| `--groups` | `ENMAAS_GROUPS` | Comma-separated caller groups sent as `X-MaaS-Group`. |
| `--tenant` | `ENMAAS_TENANT` | Tenant sent as `X-MaaS-Tenant`. |
| `--timeout` | none | API request timeout. Defaults to `30s`. |
| `--json` | none | Emit stable JSON. |
| `--color` | none | ANSI color mode: `auto`, `always`, or `never`. |
| `-h`, `--help` | none | Show help for a command. |
| `-v`, `--version` | none | Show the CLI version. |

## Authentication and servers

- `health` and `ready` require no authentication.
- `keys` commands use trusted identity headers and point `--server` at the MaaS API.
- `quota me` uses `--token` as the caller's complete API key, establishes a dashboard session, and can read only that caller's effective quota.
- `quota get` and `quota set` use `--token` as a complete API key, establish a dashboard session, and require an account authorized to administer the global quota policy.
- `usage`, `models`, and `policy` commands use service bearer tokens and point `--server` at the metering service.
- `users` commands use the user-management bearer token and point `--server` at the metering service.
- `users bulk-create --create-keys` uses the same user-management bearer token to mint keys through `/api/v1/users/{user_id}/keys`. The server selects the created user's identity, groups and expiry, and tracks the keys for deactivation. No direct MaaS access is required.

## Command reference

### enmaas

The root command manages EnMaaS API keys and PriceTag metering.

```sh
enmaas --server https://dashboard.example.com health
enmaas --server https://dashboard.example.com --json models list
```

### enmaas health

Check whether the metering service is responding.

```sh
enmaas health
```

### enmaas ready

Check whether the metering service is ready to serve requests.

```sh
enmaas ready
```

### enmaas keys

Create, inspect, revoke, and validate EnMaaS API keys.

### enmaas keys create

Create a named or ephemeral API key.

| Flag | Description |
|---|---|
| `--name` | Key name. Required unless `--ephemeral` is set. |
| `--description` | Optional key description. |
| `--subscription` | Optional subscription stored verbatim. |
| `--expires-in` | Duration such as `30d`, `6h`, or `90m`. |
| `--ephemeral` | Create an ephemeral key. |
| `--label` | Repeatable `key=value` label. |

```sh
enmaas keys create --name ci-key --expires-in 1h
enmaas keys create --ephemeral
```

### enmaas keys list

List API keys owned by a caller.

| Flag | Description |
|---|---|
| `--status` | Repeatable status filter. |
| `--username` | Username filter. |
| `--subscription` | Subscription filter. |
| `--include-ephemeral` | Include ephemeral keys. |
| `--sort-by` | Sort field. Defaults to `created_at`. |
| `--sort-order` | Sort direction. Defaults to `desc`. |
| `--limit` | Page size. Defaults to `50`. |
| `--offset` | Page offset. |

```sh
enmaas keys list --status active --limit 20
```

### enmaas keys config

Read key expiration limits from the API key service.

```sh
enmaas keys config --json
```

### enmaas keys get ID

Read one API key's metadata by ID.

```sh
enmaas keys get 00000000-0000-0000-0000-000000000000
```

### enmaas keys revoke ID

Revoke one API key by ID.

```sh
enmaas keys revoke 00000000-0000-0000-0000-000000000000
```

### enmaas keys validate

Validate a complete API key value.

| Flag | Description |
|---|---|
| `--key` | Complete API key. |
| `--key-file` | File containing the complete API key. |

```sh
enmaas keys validate --key sk-example
enmaas keys validate --key-file /path/to/key
```

### enmaas usage

Read per-user and batch usage reports.

### enmaas usage user USERNAME

Read one user's current-month usage.

```sh
enmaas usage user user@example.com
```

### enmaas usage report

Read a time-bounded usage report for one or more partner users.

| Flag | Description |
|---|---|
| `--user-id` | Repeatable partner user UUID. |
| `--from` | Inclusive RFC3339 start. |
| `--to` | Exclusive RFC3339 end. |

```sh
enmaas usage report \
  --user-id 00000000-0000-0000-0000-000000000000 \
  --from 2026-01-01T00:00:00Z \
  --to 2026-02-01T00:00:00Z
```

### enmaas models

Inspect the EnMaaS model catalog.

### enmaas models list

List every available model.

```sh
enmaas models list --json
```

### enmaas policy

Evaluate model access policy decisions.

### enmaas policy decide

Evaluate whether a partner user may invoke or list a model.

| Flag | Description |
|---|---|
| `--subject-id` | Policy subject UUID. |
| `--model` | Model ID. Required for `invoke`. |
| `--action` | `invoke` or `list`. Defaults to `invoke`. |
| `--tenant` | Tenant UUID or `default`. |

```sh
enmaas policy decide \
  --subject-id 00000000-0000-0000-0000-000000000000 \
  --model gpt-4o
```

### enmaas users

Create, list, provision, deactivate, and reactivate partner users.

### enmaas users create

Create one partner user from a stable UUID and tag set.

| Flag | Description |
|---|---|
| `--user-id` | Partner user UUID. Generated when omitted. |
| `--email` | User email. Required. |
| `--first-name` | First name. |
| `--last-name` | Last name. |

```sh
enmaas users create \
  --email user@example.com \
  --first-name Given \
  --last-name Family
```

### enmaas users bulk-create

Create multiple partner users and optionally one API key per user.

| Flag | Description |
|---|---|
| `--count` | Number of users to create. |
| `--email-prefix` | Generated email prefix. |
| `--key-name-prefix` | Generated key-name prefix. |
| `--create-keys` | Create one API key per user. |
| `--maas-server` | Deprecated; accepted but ignored. Key creation uses the partner user API. |
| `--maas-username` | Deprecated; accepted but ignored. The server selects the key owner. |
| `--maas-groups` | Deprecated; accepted but ignored. The server selects key groups. |

```sh
enmaas --server http://127.0.0.1:18081 --token "$USER_MANAGEMENT_TOKEN" \
  users bulk-create --count 10 --create-keys
```

Bulk keys follow the server's expiry policy; the CLI no longer imposes a 30-day
lifetime. The metering service must provide the per-user key endpoint and have
its MaaS connection and `PARTNER_USER_KEY_GROUP` configured. Unavailable key
minting fails the command; there is no fallback that mints as an administrator.
A failure can leave already-created users or earlier keys in place. Reconcile
those accounts before retrying; the command does not roll back a partial batch.
Counts are printed only after the complete batch succeeds. Legacy flag warnings
are written to stderr, leaving `--json` stdout as one JSON document.

### enmaas users provision

Provision or update a standalone management login and its role.

| Flag | Description |
|---|---|
| `--subject` | Management login subject. |
| `--name` | Display name. |
| `--role` | `user`, `admin`, or `super_admin`. |
| `--active` | Explicitly set the account active state. |

```sh
enmaas users provision \
  --subject admin \
  --name 'Platform Admin' \
  --role super_admin \
  --active
```

### enmaas users list

List partner users with pagination and optional inactive-user inclusion.

| Flag | Description |
|---|---|
| `--limit` | Page size. Defaults to `50`. |
| `--offset` | Page offset. |
| `--include-inactive` | Include inactive users. |

```sh
enmaas users list --limit 50 --offset 100 --include-inactive
```

### enmaas users deactivate ID

Deactivate one partner user by UUID.

```sh
enmaas users deactivate 00000000-0000-0000-0000-000000000000
```

### enmaas users reactivate ID

Reactivate one previously deactivated partner user by UUID.

```sh
enmaas users reactivate 00000000-0000-0000-0000-000000000000
```

### enmaas quota

Read your effective quota and manage the global monthly user quota policy.

### enmaas quota me

Read the authenticated caller's effective monthly quota. The server identifies the caller from the API key; the CLI provides no way to select another user.

```sh
enmaas quota me --token $ENMAAS_TOKEN
```

### enmaas quota get

Read the global monthly dollar and token quota policy.

```sh
enmaas quota get --json
```

### enmaas quota set

Update the global monthly quota policy.

| Flag | Description |
|---|---|
| `--monthly-usd` | Default monthly dollar quota. Required. |
| `--monthly-tokens` | Optional default monthly token quota. |

```sh
enmaas quota set --monthly-usd 100
```

### enmaas completion

Generate a shell completion script.

```sh
enmaas completion bash
```

### enmaas completion bash

Generate a Bash completion script.

```sh
enmaas completion bash > ~/.enmaas-completion.bash
```

### enmaas completion zsh

Generate a Zsh completion script.

```sh
enmaas completion zsh > ~/.enmaas-completion.zsh
```

### enmaas completion fish

Generate a Fish completion script.

```sh
enmaas completion fish > ~/.config/fish/completions/enmaas.fish
```

### enmaas completion powershell

Generate a PowerShell completion script.

```powershell
enmaas completion powershell | Out-String | Invoke-Expression
```

### enmaas help

Show help for any command.

```sh
enmaas help keys create
```
