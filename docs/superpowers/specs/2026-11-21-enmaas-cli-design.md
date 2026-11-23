# EnMaaS CLI Design

## Goal

Build a Go binary, `enmaas`, that manages the live EnMaaS API and PriceTag metering APIs with an OpenCodeReview-style command hierarchy and reliable machine-readable output.

## Scope

The first production-ready POC covers:

- Health and readiness checks
- API key create, list, get, revoke, and validate
- User usage, batch usage reports, model catalog, and policy decisions
- Human and JSON output
- Server/token configuration from flags and environment variables
- Unit tests for every command and client contract
- Functional tests against a disposable OpenShift deployment
- Upgrade regression tests that exercise old and new API contracts

The CLI deliberately does not manage Kubernetes, secrets, providers, or deployment lifecycle in the first release. Those operations remain in the deployment tooling until the API surface is stable.

## Architecture

The CLI uses Cobra for command structure and standard-library `net/http` for API calls. Client packages are separated by service boundary:

- `internal/apikeys`: EnMaaS key service contract
- `internal/metering`: PriceTag metering and policy contracts
- `internal/cli`: command wiring, configuration, rendering, and error handling

All commands resolve a shared `Config` and `Client` from persistent flags and environment variables. Commands return typed errors and never log credentials. Output is human-readable by default and stable JSON with `--json`.

## Deployment

The disposable environment runs in `enmaas-cli-dev` on the provided OpenShift cluster. It deploys EnMaaS API, PriceTag metering, Praxis, and CNPG. Images are built from the cloned repository sources into the target namespace's internal registry and referenced by digest. The deployment remains namespaced and avoids production provider credentials; external model providers remain disabled or use safe placeholders.

## Testing

Unit tests cover configuration precedence, request/response encoding, status-code mapping, command behavior, and output rendering. Functional tests run against the live environment and cover health, key lifecycle, usage, model catalog, and policy. Contract fixtures are retained so upgrade tests can compare response compatibility across CLI and server versions.

