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
| `--json` | none | Emit structured JSON instead of text. Key creation output includes the one-time secret. |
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
| `models public` | Gateway or dedicated inventory origin configured for anonymous discovery. The CLI sends no credential. |
| `models gateway` | Explicit HTTPS Praxis gateway origin. The CLI sends only the recipient inference key supplied through `--key-file`. |
| `models register/registered/unregister` | Standalone registry origin and root operator bearer via `--token` or `ENMAAS_TOKEN`, separate from ordinary inference keys. Use an SSH tunnel to `https://127.0.0.1:18088`. |
| `policy decide` | PriceTag internal policy bearer. The decision may write an audit record. |
| `users create/list/bulk-create/deactivate/reactivate` | PriceTag partner user-management bearer. |
| `users provision` | PriceTag management operator bearer. Route registration and access depend on the deployment. |
| `quota me/get/set` | Approved HTTPS management origin, through the gateway where configured. The CLI submits the complete API key in the login form, then uses the session cookie. |

Use trusted MaaS identity headers through an approved private interface.
The CLI requires both `--username` and `--groups` for creation, and a
username for list, get and revoke. The backend can require extra identity
headers. For example, the qualified single-server contracts require groups
for authenticated key operations, including config.

Load credentials into the intended invocation's `ENMAAS_TOKEN` environment
when possible. Keep credential-bearing stdout, including direct key creation,
out of logs. CLI diagnostics redact known submitted credentials on the
relevant error paths. Go HTTP/2 diagnostic tracing can write request headers
outside this redaction path. Keep it disabled for credentialed commands.

Use certificate-verified HTTPS for connections carrying credentials over
the network. For a backend that only listens locally over HTTP, use an
approved encrypted local forward. For a private CA, pass a PEM bundle
of trusted public certificates through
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

The [tested published Mini profile](capability-matrix.md#published-mini-live-profile-2026-12-08)
serves Praxis on port 8443 and keeps MaaS and PriceTag on loopback. Use
approved local forwards for the internal services.

| Service | Example origin | Setup |
|---|---|---|
| Praxis and session quota | `https://gateway.example.com:8443` | Use the deployment CA if it is private. This gateway forwards management login and quota session requests. |
| MaaS key service | `https://127.0.0.1:18086` | Use the MaaS CA. The URL host must match a certificate SAN, including when forwarding. Use a SAN-matching hostname if the certificate lacks the loopback IP. |
| Private PriceTag metering | `http://127.0.0.1:18087` | Use an approved encrypted local forward for probes and for scoped bearer APIs if enabled. The public gateway does not relay those bearers. |

The validated MaaS profile used `--username` with
`--tenant models-as-a-service --groups system:authenticated`. Use the
identity and group values authorized by your deployment. Plain HTTP to the
HTTPS MaaS listener fails. A partner-route HTTP 503 with authentication
unconfigured calls for operator configuration before retrying.

## Command reference

### enmaas

The root command manages EnMaaS API keys and PriceTag metering.

```sh
enmaas --server https://dashboard.example.com health
enmaas --server https://dashboard.example.com ready --json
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
Even a received HTTP 400, such as an expiry above the server maximum, can
produce the unconfirmed diagnostic.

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
enmaas --username "$MAAS_USERNAME" --groups "$MAAS_GROUPS" \
  keys create --name ci-key --expires-in 1h
enmaas --username "$MAAS_USERNAME" --groups "$MAAS_GROUPS" keys create --ephemeral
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
| `--key-file` | File containing the complete API key. Takes precedence over `--key`. |

A successfully decoded `valid: false` is a result. Check the value when
automating validity or revocation checks.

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

Read a time-bounded usage report for one or more partner users. Supply at
least one `--user-id` and both timestamps, with `--from` before `--to`.
Use JSON for per-user totals and the returned missing-user IDs.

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

Read PriceTag's credential-protected catalog (`GET /api/v1/models`) using its
scoped catalog bearer. The deployment must enable and provision that endpoint.

```sh
enmaas models list --json
```

### enmaas models public

Read anonymous inventory from `GET /v1/models` on an origin configured for
public discovery. Point `--server` at that origin. The CLI sends no
credential, even if a global token is configured. Use `models gateway` for
the authenticated Praxis catalog.

The text table escapes non-graphic characters in model IDs and owners.
JSON retains the values returned by the service.

```sh
enmaas --server https://gateway.example.com:8443 models public --json
```

### enmaas models gateway

List models advertised by an authenticated Praxis gateway using its OpenAI-format `GET /v1/models` endpoint. Use the approved HTTPS gateway origin as an explicit `--server`, with no base path. Supply one bare recipient inference key in a regular file through `--key-file`. The file limit is 16 KiB.

Use an owner-only file, for example mode `0600` on Linux or macOS, in a
directory that only trusted users can modify. If using a symlink, trust its
target and every directory used to resolve it. Linux and macOS check file
identity when opening it. Keep the file and its containing directories
stable during execution.

```sh
enmaas models gateway --server https://gateway.example.com --key-file recipient.key --json
```

Use `--ca-file` to supplement system trust when the gateway uses a private CA. The command verifies the server certificate and hostname and refuses redirects. It rejects `--token`, ignores `ENMAAS_TOKEN`, and sends the recipient key as the only credential. It rejects Go HTTP/2 debug tracing before processing the key file. It reports HTTP status when available and bounds response reads to 1 MiB.

A valid catalog can be empty. Catalog visibility establishes advertised
inventory. Inference authorization and any recipient-specific filtering
require separate verification. See the [capability matrix](capability-matrix.md)
for live qualification.

On the [Mini registry revision `893ab56`](https://github.com/redhat-et/single-server-ai-gw/tree/893ab56c3481a34c483dae8ad79846704df943d2), the public `/v1/models` route returns a static, deployment-wide catalog without validating the recipient key. Sending a key with `models gateway` does not make that endpoint principal-aware. The root operator's `models registered` inventory is also separate from recipient entitlements. Principal-aware catalog filtering requires separate implementation and qualification; independently verify recipient-specific inference policy on the server.

### enmaas models register

Register an upstream model through the standalone registry with authenticated `POST /api/v1/models`. Load the root operator bearer into `ENMAAS_TOKEN` through your approved credential tooling, or supply the existing global `--token` option. This credential is separate from an ordinary inference key. Only root operators may manage registrations; ordinary keys do not grant registry access.

The registry listens on loopback port 18088. Before opening the tunnel or retrieving its certificate, verify the gateway SSH host-key fingerprint through a trusted console or administrator; a key merely saved on first contact is insufficient. Forward it over that verified SSH connection, then select the local tunnel with `--server`. For example, in a separate terminal:

```sh
ssh -N -o ExitOnForwardFailure=yes -o StrictHostKeyChecking=yes \
  -L 127.0.0.1:18088:127.0.0.1:18088 operator@registry.example.com
```

Register with a three-minute timeout for backend probing and gateway activation:

```sh
enmaas --server https://127.0.0.1:18088 --ca-file registry.pem --timeout 3m models register local/qwen3.8-27b-int4 \
  --upstream-model qwen3.8-27b-int4 --endpoint http://10.0.0.4:8000 \
  --credential qwen --input-usd-per-million 0.10 --output-usd-per-million 0.30 --json
```

| Flag | Meaning |
|---|---|
| `--upstream-model` | Required upstream model name, with the same syntax and 200-character limit as the public model ID. |
| `--endpoint` | Required upstream origin. The current registry accepts only HTTP origins at allowlisted RFC1918 IPv4 addresses and ports, without credentials, paths, queries or fragments. TLS and DNS backend origins are unsupported in this version. |
| `--context` | Context tokens, default 32768, at most 262144 and strictly greater than output. |
| `--output` | Positive output tokens, default 8192, strictly less than context. |
| `--credential` | Required preconfigured server-side alias matching `^[a-z][a-z0-9_-]{0,31}$`, for example `qwen`. Never supply a key value or file path. |
| `--input-usd-per-million` | Required flat USD input rate per million tokens, including cached input. Finite, 0 through 999999.9999 inclusive, at most four decimal places; explicit zero allowed. |
| `--output-usd-per-million` | Required USD output rate per million tokens. Same bounds and precision as the input rate; explicit zero allowed. |

Public IDs and upstream model names match `^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`; slashes and colons are supported. Definitions contain exactly eight fields: `id`, `model`, `endpoint`, `context`, `output`, `credential`, `input_usd_per_million`, and `output_usd_per_million`. No upstream secret material or cache-specific price fields are sent by the CLI. The server resolves the credential alias and applies its pricing configuration.

Successful JSON output is `{"status":"registered","model":<definition>}`. The CLI requires the receipt to match the entire submitted definition. The server probes the backend and activates the gateway configuration. The CLI contacts only the registry; endpoint validation in the CLI accepts ordinary HTTP(S) origins, while the server enforces the stricter backend policy above.

Registry server URLs must be origins without user info, paths, queries or fragments. All plaintext registry server URLs are rejected, including loopback: an SSH tunnel authenticates the remote host, not the local HTTP service. Obtain the installation-specific public `registry/tls.pem` through trusted SSH and use it as `--ca-file registry.pem`. The updated registry serves HTTPS through the loopback tunnel; do not bypass certificate verification or copy its private TLS key. The global default server remains `http://localhost:8080`, so select the registry explicitly with `--server` or `ENMAAS_SERVER`.

The coordinated server source is Mini `893ab56`, merged through [Mini #88](https://github.com/redhat-et/single-server-ai-gw/pull/88). Follow [docs #2](https://github.com/redhat-et/enmaas-docs/pull/2) for interactive sudo certificate staging and SCP. Before certificate expiry, use the server's [explicit TLS renewal procedure](https://github.com/redhat-et/single-server-ai-gw/blob/893ab56c3481a34c483dae8ad79846704df943d2/docs/development/model-registry-security-audit.md#renew-the-registry-tls-identity). During renewal, `--ca-file` can contain both the old and new public certificates; retain both until verified activation or rollback completes. Reinstallation preserves the server identity.

All registry commands refuse redirects, reject Go HTTP/2 debug tracing, bound responses to 1 MiB, and suppress untrusted error payloads. Mutations are not retried. Missing or malformed confirmation is reported as an unconfirmed mutation: reconcile with `models registered` before retrying. See the [capability matrix](capability-matrix.md#standalone-registry-qualification) for the live evidence scope.

The repaired RHEL evaluation candidate at Mini `fad55f5` passed the CLI/UI model lifecycle, all 20 gateway checks, ledger/quota agreement, restart persistence, unserved-model rejection without changes, and activation rollback restoring files, permissions and the previous price without pending transactions. This is evidence for the tested evaluation candidate, not production readiness or OpenShift qualification. The example uses the tested upstream name and public ID with illustrative private addressing and rates; replace them with your approved backend origin and prices.

### enmaas models registered

Read complete standalone registry definitions with authenticated `GET /api/v1/models`. Requires the root operator bearer and registry URL rules above. JSON output is `{"models":[<definition>,...]}`; an empty array is valid. Text output includes all eight definition fields, including the credential alias.

```sh
enmaas --server https://127.0.0.1:18088 --ca-file registry.pem models registered --json
```

### enmaas models unregister

Remove a standalone registration with authenticated `DELETE /api/v1/models/{escaped-id}`. Requires the root operator bearer and registry URL rules above. The CLI escapes the ID as one path segment and requires a matching `{"status":"removed","id":"..."}` receipt before success output. Use a three-minute timeout for configuration changes, and reconcile with `models registered` if confirmation fails.

```sh
enmaas --server https://127.0.0.1:18088 --ca-file registry.pem --timeout 3m models unregister local/qwen3.8-27b-int4 --json
```

### enmaas policy

Evaluate model access policy decisions.

### enmaas policy decide

Evaluate whether a partner user may invoke or list a model. A returned
decision of allow or deny can exit successfully. Read the decision field
with `--json` when automating the check.

| Flag | Description |
|---|---|
| `--subject-id` | Required internal policy subject UUID from the policy administration API. A partner user UUID is a separate identifier. |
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
ENMAAS_TOKEN="$USER_MANAGEMENT_TOKEN" enmaas --server "$METERING_URL" \
  users bulk-create --count 10 --create-keys
```

Bulk keys follow the server's expiry policy; the CLI no longer imposes a 30-day
lifetime. PriceTag must provide `POST /api/v1/users/{user_id}/keys` and have its
MaaS connection and `PARTNER_USER_KEY_GROUP` configured. Unavailable key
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
| `--subject` | Management login subject. Required. |
| `--name` | Display name. Required. |
| `--role` | `user`, `admin`, or `super_admin`. |
| `--active` | Explicitly set the account active state, including `--active=false` to suspend the login. Omit the flag to leave the active state unspecified in the request. |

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
ENMAAS_TOKEN="$RECIPIENT_API_KEY" enmaas --server "$MANAGEMENT_ORIGIN" quota me --json
```

### enmaas quota get

Read the global monthly dollar and optional token quota policy through an
authorized administrator session. Required response fields must be present
and correctly typed. Explicit zero and false are preserved.

```sh
enmaas --server "$MANAGEMENT_ORIGIN" quota get --json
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
| `--monthly-usd` | Default monthly dollar quota. A positive finite amount is required. |
| `--monthly-tokens` | Optional non-negative monthly token quota. The command fails when the backend cannot confirm this field. |

```sh
enmaas --server "$MANAGEMENT_ORIGIN" quota set --monthly-usd 100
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
