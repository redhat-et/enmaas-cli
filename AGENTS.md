# Agent Guidelines for enmaas-cli

This repository contains the Go CLI and its local test, deployment, and contract assets.

## Endpoint Changes

- Verify every endpoint against the relevant service source or OpenAPI specification before implementing it. Do not infer an endpoint from usage examples alone.
- Put API clients in the service-specific package: `internal/apikeys` for `maas-api`, `internal/metering` for PriceTag metering, or a new package for another service.
- Add explicit request and response types. Keep JSON field names aligned with the service contract.
- Add a focused client method and cover it with `httptest.Server` tests, including method, path, query, body, headers, and response decoding.
- Add a focused Cobra command with meaningful `Short`, `Long`, and `Example` text; validate positional arguments and flags before making a request.
- Update `docs/cli-reference.md`, help golden snapshots under `internal/cli/testdata/help/`, contract fixtures, functional tests, and upgrade-regression coverage for every command, flag, and response-shape change.
- Run `make test-all` for normal changes. Run `make functional` only when live OpenShift validation is intended.

## Testing Discipline

- Use test-driven development for behavior changes. Watch the new test fail before implementing the behavior.
- Unit tests must be deterministic and must not require a live OpenShift cluster.
- Use `httptest.Server` and temporary files rather than network services or cluster state.
- Functional tests must invoke the compiled `enmaas` binary through `ENMAAS_BIN` or the Make target.
- Preserve identical, meaningful output for `-h` and `--help`.
- Keep documentation-contract tests synchronized whenever commands or custom flags change.
- Do not weaken a test to make an implementation pass; fix the implementation or revise the contract deliberately.

## OpenShift Safety

- Use `oc` only for infrastructure operations such as routes, secrets, port-forwards, rollouts, and database access.
- Use the `enmaas` binary for every API-facing operation.
- Never print, log, commit, or expose bearer tokens, generated API keys, or database credentials. Functional-test failures must redact secret arguments.
- Never deploy without explicit confirmation, the expected API server check, and the expected namespace check.
- Do not run live OpenShift tests in ordinary pull-request CI. If automated live testing is added, use an explicitly dispatched workflow with a protected environment and no fork-PR secret exposure.

## CI and Pull Request Quality

- Default pull-request CI must run `make test-all` and `go vet ./...`.
- GitHub Actions must use least-privilege permissions, pinned action versions, a timeout, and per-PR concurrency cancellation.
- Use ordinary `pull_request` events for untrusted code. Never execute fork code under `pull_request_target`; if `pull_request_target` is unavoidable, load workflows and composite actions only from a trusted base ref.
- Keep pull requests focused, add tests for behavior changes, update documentation, and self-review the complete diff.
- For requested PR reviews or merge-readiness checks, use the local `pr-contract-review` skill before an external review or fix loop. Keep review work separate from implementation.
