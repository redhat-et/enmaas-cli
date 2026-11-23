# EnMaaS CLI POC Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship a tested Go CLI POC and a disposable EnMaaS environment for live functional validation.

**Architecture:** Cobra wires focused noun commands over small service-specific clients. Deployment assets are reproducible Kustomize overlays and OpenShift BuildConfigs in the same repository. Unit tests validate behavior with local HTTP servers; functional tests validate the deployed environment.

**Tech Stack:** Go 1.23+, Cobra, standard-library HTTP, Kustomize, OpenShift, CNPG.

**Spec:** `docs/superpowers/specs/2026-11-21-enmaas-cli-design.md`

## Global Constraints

- Command name is `enmaas`.
- Never print API tokens, generated key secrets, or database credentials.
- Human output is default; `--json` emits one stable JSON document.
- All API calls honor context cancellation and a client timeout.
- Deployment namespace is `enmaas-cli-dev`.
- Deployment images must resolve to immutable digests before workloads are applied.
- Do not deploy or test against paid providers without explicit approval.

---

### Task 1: Project Scaffold and Shared Runtime

**Files:**
- Create: `go.mod`
- Create: `cmd/enmaas/main.go`
- Create: `internal/cli/root.go`
- Create: `internal/cli/root_test.go`
- Create: `internal/httpapi/client.go`
- Create: `internal/httpapi/client_test.go`

**Interfaces:**
- Produces: `httpapi.Client` with `Do(ctx, httpapi.Request) (httpapi.Response, error)`
- Produces: `cli.RootOptions` and persistent flags `--server`, `--token`, `--timeout`, `--json`, `--color`

- [ ] Write failing root command tests for help structure, flag defaults, environment override precedence, and JSON mode.
- [ ] Write failing HTTP client tests for timeout, cancellation, non-2xx mapping, and response decoding.
- [ ] Implement the minimal module, root command, and shared client.
- [ ] Run `go test ./...`; all tests must pass.

### Task 2: API Key Command Group

**Files:**
- Create: `internal/apikeys/client.go`
- Create: `internal/apikeys/client_test.go`
- Create: `internal/cli/keys.go`
- Create: `internal/cli/keys_test.go`

**Interfaces:**
- Produces: `apikeys.Client.Create`, `Search`, `Get`, `Revoke`, `Validate`
- Produces: commands `keys create`, `keys list`, `keys get`, `keys revoke`, `keys validate`

- [ ] Write client contract tests using the EnMaaS OpenAPI request and response examples.
- [ ] Write command tests for flags, output, sensitive-value handling, and command errors.
- [ ] Implement clients and commands.
- [ ] Run `go test ./...`; all tests must pass.

### Task 3: Health, Usage, Models, and Policy Commands

**Files:**
- Create: `internal/metering/client.go`
- Create: `internal/metering/client_test.go`
- Create: `internal/cli/health.go`
- Create: `internal/cli/usage.go`
- Create: `internal/cli/models.go`
- Create: `internal/cli/policy.go`
- Create: matching command tests

**Interfaces:**
- Produces: `metering.Client.Health`, `Ready`, `UserUsage`, `UsageReport`, `Models`, `PolicyDecide`
- Produces: commands `health`, `ready`, `usage user`, `usage report`, `models list`, `policy decide`

- [ ] Write failing client tests for all supported endpoints and authentication headers.
- [ ] Write failing command tests for parameter validation and output rendering.
- [ ] Implement the commands and clients.
- [ ] Run `go test ./...`; all tests must pass.

### Task 4: Disposable OpenShift Environment

**Files:**
- Create: `deploy/kustomization.yaml`
- Create: `deploy/namespace.yaml`
- Create: `deploy/builds.yaml`
- Create: `deploy/cnpg.yaml`
- Create: `deploy/workloads.yaml`
- Create: `deploy/routes.yaml`
- Create: `scripts/deploy.sh`
- Create: `scripts/deploy_test.sh`

**Interfaces:**
- Produces: idempotent `scripts/deploy.sh`
- Produces: live gateway and dashboard routes for functional tests

- [ ] Add deployment preflight tests that reject the wrong cluster, wrong namespace, mutable image references, and unvalidated manifests.
- [ ] Create a namespaced overlay for `enmaas-cli-dev`.
- [ ] Build `enmaas-api`, `pricetag-metering`, and `praxis-ai` from local sources into immutable internal-registry references.
- [ ] Install CNPG, create generated database/session secrets, render manifests, server-dry-run, review the diff, and deploy.
- [ ] Verify all rollouts, routes, health, and readiness.

### Task 5: Functional and Upgrade Regression Suite

**Files:**
- Create: `tests/functional_test.go`
- Create: `tests/contracts/`
- Create: `Makefile`
- Create: `README.md`

**Interfaces:**
- Produces: `make test` for unit tests
- Produces: `make functional` for live tests
- Produces: `make upgrade-regression` for saved contract compatibility checks

- [ ] Add live tests for health, readiness, key lifecycle, usage, models, and policy.
- [ ] Add JSON schema/shape assertions from retained contract fixtures.
- [ ] Add a tagged test path for comparing a new CLI build against saved server responses.
- [ ] Document build, test, deploy, and live-test commands.
- [ ] Run unit and functional suites; all must pass.

