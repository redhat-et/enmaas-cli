# EnMaaS CLI Reference

`enmaas` is a Go command-line client for EnMaaS API keys and PriceTag metering.

## Global options

| Flag | Environment variable | Description |
|---|---|---|
| `--server` | `ENMAAS_SERVER` | HTTP or HTTPS service base URL. Base paths are supported. User information, query strings, and fragments are rejected. Defaults to `http://localhost:8080`. |
| `--token` | `ENMAAS_TOKEN` | Bearer token or complete API key, depending on the command. |
| `--username` | `ENMAAS_USERNAME` | Trusted caller identity sent as `X-MaaS-Username`. |
| `--groups` | `ENMAAS_GROUPS` | Comma-separated caller groups sent as `X-MaaS-Group`. |
| `--tenant` | `ENMAAS_TENANT` | Tenant sent as `X-MaaS-Tenant`. |
| `--origin` | `ENMAAS_ORIGIN` | Public management origin sent as the `Origin` header on session-authenticated requests. Optional; see below. |
| `--ca-file` | `ENMAAS_CA_FILE` | PEM file of certificate authorities that supplement system trust for HTTPS requests. Optional; see below. |
| `--timeout` | `ENMAAS_TIMEOUT` | API request timeout. Defaults to `30s`. Invalid, zero, or negative environment durations are rejected before any request; an explicit flag overrides the environment value. |
| `--json` | none | Emit stable JSON. |
| `--color` | none | Color mode: `auto`, `always`, or `never`. Accepted and validated; color output is not yet implemented. |
| `-h`, `--help` | none | Show help for a command. |
| `-v`, `--version` | none | Show the CLI version. |

## Authentication and servers

Explicit flags override environment variables. Choose the approved service
endpoint and the credential for the operation.

| Commands | Server and credential |
|---|---|
| `health`, `ready` | PriceTag metering endpoint. The CLI sends no bearer. |
| `keys create/list/get/revoke/config` | Approved MaaS endpoint. The CLI sends configured trusted caller headers and omits bearer credentials. |
| `keys validate` | Internal MaaS endpoint. Supply a complete key through `--key-file` or `--key`. The key is sent in the request body. Prefer a restricted file. |
| `usage user/report` | PriceTag usage-report bearer. |
| `models list` | PriceTag model-catalog bearer. |
| `models public` | Standalone gateway origin exposing the public catalog. The CLI sends no credential. |
| `models gateway` | Explicit HTTPS Praxis gateway origin. The CLI sends only the recipient inference key supplied through `--key-file`. |
| `policy decide` | PriceTag internal policy bearer. The decision may write an audit record. |
| `users create/list/bulk-create/deactivate/reactivate` | PriceTag partner user-management bearer. |
| `users provision` | PriceTag management operator bearer. Route registration and access depend on the deployment. |
| `quota me/get/set` | PriceTag management endpoint. Submit the caller's complete API key once in the login form. The CLI uses the returned session cookie for subsequent requests. |

Use trusted MaaS identity headers through an approved private interface.
The CLI requires both `--username` and `--groups` for creation, and a
username for list, get and revoke. The backend can require extra identity
headers. For example, the qualified single-server contracts require groups
for authenticated key operations, including config. For optional synthetic
key creation, `users bulk-create --create-keys` uses the partner user-management
bearer at `/api/v1/users/{user_id}/keys`. The server selects ownership, groups
and expiry and tracks keys for deactivation. Legacy `--maas-*` flags are
deprecated and ignored.

Load credentials into the intended invocation's `ENMAAS_TOKEN` environment
when possible. Keep credential-bearing stdout, including direct key creation,
out of logs. CLI diagnostics redact known submitted credentials on the
relevant error paths. Go HTTP/2 diagnostic tracing can write request headers
outside this redaction path. Keep it disabled for credentialed commands.

For a private CA, pass a PEM bundle of trusted public certificates through
`--ca-file` or `ENMAAS_CA_FILE`. The bundle supplements system trust.
Invalid CA files fail before requests. HTTPS verifies certificate trust,
hostnames and expiry, including partner-user key creation.

Set `--origin` for deployments that enforce a management Origin on session
requests. Supply the approved HTTP(S) origin without a path, query, fragment
or user information. It can differ from `--server` when using a tunnel.
The CLI sends an explicit Origin verbatim on session login and quota mutation.
With neither `--origin` nor `ENMAAS_ORIGIN` set, quota login and subsequent
session requests use the server's scheme and host as Origin and send
`Sec-Fetch-Site: same-origin`. An explicitly empty flag or environment value
suppresses both automatic headers.

Redirects, where allowed, stay within the original scheme, host and port.
Exact-key get, creation, validation and revocation, quota sessions and the
partner and management user changes reject redirects. See the
[capability matrix](capability-matrix.md) for profile-specific limitations.

### Standalone Mini profile

Mini's published single-server profile exposes the gateway on `:8443` but binds
the MaaS key service and PriceTag metering to loopback. Forward both internal
ports and use each service's own scheme, CA and identity context:

| Service | Example origin | Notes |
|---|---|---|
| Praxis gateway | `https://gateway.example.com:8443` | `--ca-file` with the deployment CA |
| MaaS key service | `https://127.0.0.1:18086` | HTTPS only; `--ca-file` with the MaaS CA |
| PriceTag metering | `http://127.0.0.1:18087` | `health` and `ready`; no bearer |

For key operations on the validated profile, pass
`--tenant models-as-a-service --groups system:authenticated` together with
`--username`. A plain-HTTP request to the HTTPS MaaS service fails with
`400 Client sent an HTTP request to an HTTPS server`.

Not every route is enabled on every profile. On the validated standalone
profile, `users`, `usage user`, `usage report` and `models list` return
`503 partner API authentication is not configured`, and `policy decide`
returns `401 unauthorized` without a policy-service bearer. Treat these as
configuration-dependent, not transient. See the
[capability matrix](capability-matrix.md#published-mini-live-profile-2026-12-08).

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

Create a named or ephemeral key through direct MaaS administration. Save the
one-time value through a restricted delivery path. Direct keys bypass
PriceTag's managed tracking and require explicit offboarding. Use the
[onboarding runbook](onboarding.md) for recipient-owned managed issuance.

A missing key ID, missing one-time value or failed request leaves creation
unconfirmed. Reconcile the requested name or, for a nameless ephemeral key,
the caller's recent keys before retrying. When available, the diagnostic
retains the HTTP status without including response bodies or key values.

A deterministic `400` can still produce the "could not be confirmed" wording,
including an expiry above the backend maximum. Listing the caller's keys before
retrying remains correct: in the validated standalone profile, the rejected
write had not created a key.

If creation is confirmed and a write fails, the CLI reports failed delivery.
Some text or JSON may already have been written. Check the confirmed ID or
list recent caller-owned keys with `keys list --include-ephemeral` before
retrying. If the secret was lost, reconcile and revoke the exact key before
creating a replacement. The command performs no automatic retry or revocation.
If a closed pipe terminates the process before the error can be printed,
reconcile the key state before retrying.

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

List API keys. The caller identity comes from the global `--username` flag or `ENMAAS_USERNAME`; `--filter-username` searches a specific user's keys, and the server decides whether the caller is authorized to see them — non-administrators cannot search another user's keys. Without `--filter-username` no username filter is sent: non-administrators receive their own keys, and administrators may receive every key they are authorized to access.

To explicitly filter results to the caller, pass the same value as both caller and filter:

```sh
enmaas --username admin keys list --filter-username admin
```

| Flag | Description |
|---|---|
| `--status` | Repeatable status filter. |
| `--filter-username` | Username search filter, independent of the caller identity. |
| `--subscription` | Subscription filter. |
| `--include-ephemeral` | Include ephemeral keys. |
| `--sort-by` | Sort field. Defaults to `created_at`. |
| `--sort-order` | Sort direction. Defaults to `desc`. |
| `--limit` | Page size. Defaults to `50`. |
| `--offset` | Page offset. |

```sh
enmaas keys list --status active --limit 20

enmaas --username admin@example.com keys list --filter-username user@example.com
```

### enmaas keys config

Read key expiration limits from the API key service.

```sh
enmaas keys config --json
```

### enmaas keys get ID

Read one API key's metadata by ID. The service must return HTTP 200 and
metadata for the requested ID. The identifier must be a single non-empty
path segment. Separators, whitespace and encoded characters are rejected
before any request.

`keys get` and `keys revoke` reject redirects so metadata verification and revocation stay bound to the exact key endpoint.
Both commands reject a matching configured bearer in the ID position before
contacting MaaS.

```sh
enmaas keys get 00000000-0000-0000-0000-000000000000
```

### enmaas keys revoke ID

Revoke one API key by ID. The service must return HTTP 200 with the requested
ID and explicit revoked status. If revocation cannot be confirmed, use
`keys get` for that ID on the same MaaS endpoint with the same authorized
identity and tenant before retrying. Only the matching ID with explicit
revoked status confirms revocation on readback. The CLI sends no automatic
retry or readback.

```sh
enmaas keys revoke 00000000-0000-0000-0000-000000000000
```

### enmaas keys validate

Validate a complete API key value. The service must return an explicit boolean validity result. Missing, null, or malformed validity fails the command.

| Flag | Description |
|---|---|
| `--key` | Complete API key. |
| `--key-file` | File containing the complete API key. |

```sh
enmaas keys validate --key-file "$KEY_FILE"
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

List every available model from the metering service's credential-protected catalog. Requires the model-catalog bearer token; unavailable on deployments without the catalog API.

```sh
enmaas models list --json
```

### enmaas models public

List the public model catalog served by a standalone EnMaaS gateway (`GET /v1/models`). Point `--server` at the gateway origin. The CLI sends no credential. The response lists the deployment's configured models. Recipient entitlement requires its own policy and inference checks.

The text table escapes non-graphic characters in model IDs and owners.
JSON retains the values returned by the service.

```sh
enmaas --server https://gateway.example.com:8443 models public --json
```

### enmaas models gateway

List models advertised by an authenticated Praxis gateway using its OpenAI-format `GET /v1/models` endpoint. Use the approved HTTPS gateway origin as an explicit `--server`, with no base path. Supply one bare recipient inference key in a regular file through `--key-file`. The file limit is 16 KiB.

Use a directory whose entries only trusted users can modify, and restrict the key file to its owner, for example with mode `0600` on Linux or macOS. Stable symlinks are supported when their targets and the directories used to resolve them are trusted. On Linux and macOS the CLI compares the file identity from its initial inspection with the opened descriptor. This detects a different file at open and cannot protect against every filesystem race, including changes before the initial inspection or concurrent writes to the same file.

Linux and macOS use a nonblocking open to avoid hanging if a FIFO replaces the path during open. Other Unix builds use the same open flags. Non-Unix builds use an ordinary open. On Windows, Go can look up the initial file identity by path at comparison time. Builds outside Linux and macOS have no established equivalent protection against concurrent file replacement.

```sh
enmaas models gateway --server https://gateway.example.com --key-file recipient.key --json
```

Use `--ca-file` to supplement system trust when the gateway uses a private CA. The command verifies the server certificate and hostname and refuses redirects. It rejects `--token`, ignores `ENMAAS_TOKEN`, and sends the recipient key as the only credential. It rejects Go HTTP/2 debug tracing before processing the key file. It reports HTTP status when available and bounds response reads to 1 MiB.

A catalog can be empty. The list shows advertised models, and actual inference authorization depends on the gateway's policy and quota. Use `models public` for an anonymous Mini catalog and `models list` for the PriceTag catalog. This command has offline fixture coverage. See the [capability matrix](capability-matrix.md) for release-profile verification.

### enmaas policy

Evaluate model access policy decisions.

### enmaas policy decide

Evaluate whether a partner user may invoke or list a model.

| Flag | Description |
|---|---|
| `--subject-id` | Internal policy subject UUID from the policy administration API. A partner user UUID is a separate identifier. |
| `--model` | Model ID. Required for `invoke`. |
| `--action` | `invoke` or `list`. Defaults to `invoke`. |
| `--policy-tenant` | Tenant in the policy decision context. Defaults to `default`. This is the policy request's context tenant, not the caller's MaaS tenant: the root `--tenant` flag and `ENMAAS_TENANT` do not affect policy requests. Supplying `--tenant` to this command is rejected with a migration error. |

```sh
enmaas policy decide \
  --subject-id 00000000-0000-0000-0000-000000000000 \
  --model gpt-4o
```

### enmaas users

Create, list, provision, deactivate, and reactivate partner users.

### enmaas users create

Create one partner user from a stable UUID and tag set. Success requires
HTTP 201 with the requested UUID and explicit `active: true`. If creation
cannot be confirmed, reconcile the requested account before retrying.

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

Generate synthetic test accounts. Optional keys belong to each created user,
use server-selected expiry and groups, and are tracked for revocation when
the user is deactivated. One-time key values are discarded. For credential
delivery use the [managed onboarding workflow](onboarding.md).
The command stops on the first failure and reports the counts of confirmed
accounts and keys in the error. An unconfirmed account is excluded from
the count and does not proceed to key creation.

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
Aggregate success output is printed only after the complete batch succeeds.
Errors include confirmed progress counts. Legacy flag warnings are written to
stderr, leaving `--json` stdout as one JSON document.

### enmaas users provision

Provision or update a standalone management login. Use the separate
[management credential](#authentication-and-servers). Some source builds
enable the route only in standalone-management mode. The verified published
revision registers it unconditionally and still requires configured access.

The response must contain a user ID, a non-blank role and an explicit active
state. The CLI checks any requested role or active value. If confirmation
fails, reconcile the requested subject before retrying. The error preserves
the HTTP status when available and omits backend response content.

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
| `--limit` | Page size, `1` or greater. Defaults to `50`. Non-positive values are rejected before any request. Larger values are forwarded as requested: the service enforces a revision-specific maximum page size and rejects oversized limits with an error (`100` on the published single-server revision, `500` on the source-build and main lines). |
| `--offset` | Page offset, zero or greater. Negative values are rejected before any request. |
| `--include-inactive` | Include inactive users. |

```sh
enmaas users list --limit 50 --offset 100 --include-inactive
```

### enmaas users deactivate ID

Deactivate one partner user by UUID. Success requires HTTP 200 with the
matching account ID, explicit `active: false` and no pending revocation.
When the service reports it, the number of revoked keys is included.
If the change cannot be confirmed, read back the account and its tracked-key
state before retrying. The CLI sends no automatic retry or readback.

```sh
enmaas users deactivate 00000000-0000-0000-0000-000000000000
```

### enmaas users reactivate ID

Reactivate one previously deactivated partner user by UUID. Success requires
HTTP 200 with the matching account ID, explicit `active: true` and no pending
revocation. If the change cannot be confirmed, read back the account and its
tracked-key state before retrying. The CLI sends no automatic retry or
readback.

```sh
enmaas users reactivate 00000000-0000-0000-0000-000000000000
```

### enmaas quota

Read your effective quota and manage the global monthly user quota policy.

### enmaas quota me

Read the authenticated caller's effective monthly quota. The API key
identifies the caller. The command fails if required fields are missing or
malformed and preserves explicit zero and false values. Optional token-quota
fields remain absent when the service omits them.

```sh
ENMAAS_TOKEN="$RECIPIENT_API_KEY" enmaas quota me --json
```

### enmaas quota get

Read the global monthly dollar and optional token quota policy through an
authorized administrator session. Required response fields must be present
and correctly typed. Explicit zero and false are preserved.

```sh
enmaas quota get --json
```

### enmaas quota set

Update the default policy for all users through an authorized administrator
session. The command confirms the requested
values from the server's response. For USD, it compares the amount at the
reference backend's cent precision, with half-cent ties rounded away from
zero. An explicitly requested token limit must match exactly.

If the command cannot confirm the update, run `enmaas quota get` against
the same server before retrying. The backend can commit a change before
returning a readback error.

| Flag | Description |
|---|---|
| `--monthly-usd` | Default monthly dollar quota. Required. |
| `--monthly-tokens` | Optional default monthly token quota. The command fails when the backend cannot confirm this field. |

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
