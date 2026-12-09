# EnMaaS CLI Testing Guide

The module requires Go 1.23. Hosted CI pins Go 1.26.11 for its Go jobs.
Use that version to reproduce CI, or the local Go toolchain for routine
offline checks.

## Offline developer checks

The shared command-test helpers are in `internal/clitest`. Use a local
`httptest.Server`, synthetic credentials and temporary files to verify
wire behavior and CLI output. See [AGENTS.md](../AGENTS.md) for change and CI
requirements.

| Check | Command |
|---|---|
| Unit and service clients | `make test-unit` |
| Help and snapshots | `make test-help test-golden` |
| Compiled CLI | `make test-compiled` |
| Default tests, then compiled CLI | `make test-all` |
| API fixture shapes | `go test ./tests -run '^TestContractShapes$' -count=1` |
| Static analysis | `go vet ./...` |

The default suite includes [CLI reference](cli-reference.md) and README
contract checks and local Podman harness tests. The legacy published
PriceTag fixture skips recipient quota summary because its backend lacks the
route. Check the reason for any other skip before counting results.

When help changes intentionally, regenerate snapshots and inspect the diff:

```sh
UPDATE_GOLDEN=1 go test ./internal/cli -run '^TestGoldenHelpSnapshots$'
make test-golden
```

The OpenShift harness helpers have a separate offline selection that uses
synthetic subprocesses and loopback fixtures:

```sh
go test -tags functional ./tests -run '^TestFunctionalOffline' -count=1
```

The Praxis HTTP/2 catalog fixture runs under `TestCompiledCLI` in
`make test-compiled`, `make test-all` and exact-candidate verification. It
uses the executable selected by the compiled test harness. To run the
same fixture with the offline functional selector above, run `make build`
first and set `ENMAAS_BIN="$PWD/dist/enmaas"` for the test command. Both
paths use a loopback TLS listener and synthetic key files.

## Automated CI checks

The [CI workflow](../.github/workflows/ci.yml) runs native Linux AMD64
`Test` on pull requests, pushes to `main` or `candidate-ci/**`, and
manual dispatch. It verifies the native host and Go target, checks module
integrity, runs `go vet ./...` and runs `make test-all`.

| Check | When it runs |
|---|---|
| Offline functional tests | Pull requests and `main` pushes. Builds a local binary and requires all seven named `TestFunctionalOffline` groups to pass. |
| Mocked Kind regression | Pull requests and `main` pushes. Runs the fixtures when a dependency path changed or the comparison cannot prove the paths unchanged. |
| Linux ARM64 compatibility | Pull requests only. Runs internal tests and the compiled suite on the exact checkout-built ARM64 binary. |
| Candidate binaries | Manual dispatch and `candidate-ci/**` pushes. Builds and checksums Linux AMD64 and ARM64, inspects both artifacts and tests the exact AMD64 candidate. |
| Live Kind smoke | Manual dispatch with `integration_smoke` enabled. |
| CLI container publication | `main` pushes only, after `Test`, offline functional and mocked Kind jobs succeed, with GHCR access for the workflow's package-write `GITHUB_TOKEN`. |

Go test jobs use `GOTOOLCHAIN=local` and `GOFLAGS=-mod=readonly` for their
pinned test steps and check that the tracked module files are unchanged.
To reproduce the AMD64 module checks on the same Go version:

```sh
export GOTOOLCHAIN=local GOFLAGS=-mod=readonly
test "$(go env GOVERSION)" = go1.26.11
go mod download
go mod verify
git diff --exit-code HEAD -- go.mod go.sum
```

### Offline functional tests

After `make build`, use the same selector as CI with the exact binary:

```sh
ENMAAS_BIN="$PWD/dist/enmaas" go test -json -tags functional ./tests \
  -run '^TestFunctionalOffline' -count=1
```

The seven required groups cover target binding, credentials, health,
read-only commands, forwarding, lifecycle and authenticated gateway
discovery. CI fails on a missing, skipped or failing required group.
The selector uses synthetic loopback fixtures and excludes the live harness.

### Mocked Kind regression

The dependency paths are `scripts/ci/`, `.github/workflows/`,
`.github/actions/`, `Makefile`, `go.mod` and `go.sum`. The job compares
the tested checkout with the PR base or previous main SHA. Missing objects
and Git failures run the fixtures. For a proven unrelated change, the
job succeeds with the fixture step skipped.

Run the fixtures locally with Python 3, Bash and jq:

```sh
python3 scripts/ci/test-enmaas-kind-smoke.py -v
```

The fixtures use local command doubles without a cluster or credentials.

### Native Linux ARM64

The PR job verifies native `Linux:aarch64`, Go targeting `linux/arm64`,
and the architecture and metadata of `dist/enmaas`. It requires the
compiled suite to exist and binds execution to the built binary:

```sh
ENMAAS_BIN="$PWD/dist/enmaas" go test -tags compiled ./tests \
  -run '^TestCompiledCLI$' -count=1 -v
```

On AMD64 CI, the versioned ARM64 candidate is cross-built and inspected.
Execute that exact versioned artifact separately on an ARM64 host when
qualifying it.

## Verify an exact candidate executable

Build and check the checksum manifest using the
[local candidate targets](../README.md#local-versioned-candidates). Run the
compiled selector on a host that can execute the candidate's platform and
architecture. The CI candidate path executes the Linux AMD64 binary on an AMD64
runner. For an existing local AMD64 candidate on such a runner:

```sh
ENMAAS_BIN="$PWD/dist/enmaas_0.1.0-dev_linux_amd64" \
  ENMAAS_EXPECTED_VERSION=0.1.0-dev \
  go test -tags compiled ./tests -run '^TestCompiledCLI$' -count=1
make verify-candidates VERSION=0.1.0-dev
```

When a binary is supplied, `TestMain` executes that path. A requested
version requires an explicit executable and exact version output. Missing
binaries and wrong versions fail before tests run. The selector builds a
temporary binary only when neither input is set. Record the candidate SHA,
toolchain, test counts and explicit skips separately.

## Opt-in EnMaaS Kind smoke

Dispatch **CI** with `integration_smoke` enabled to test the exact Linux
AMD64 candidate against a temporary Kind deployment. The job verifies the
candidate and image pins, runs the Helm connection test, and checks CLI
`health` and `ready` through a loopback forward. It verifies the private
fixture egress block before adding synthetic provider settings.

The final step removes the owned cluster, Docker network and private
workspace. Require the cleanup receipt in the GitHub Actions job summary.
A forcibly terminated runner can leave cleanup unverified. The input
defaults to false. OpenShift release qualification uses its own approved
target and test profile.

## Live verification boundaries

Use live tests only for an approved target and approved synthetic identities.
Record the exact profile and selected scenarios in the evidence. A local
fixture pass establishes the behavior of the CLI or harness. Live claims
belong to the profiles in the [capability matrix](capability-matrix.md).

### OpenShift

`make functional` runs the OpenShift harness. `make upgrade-regression`
uses the same live harness plus contract checks. Both targets are bound to
the development cluster, namespace and admitted dashboard Route enforced
by the harness. The lifecycle forward uses loopback HTTP for MaaS. Use
the separately approved qualification procedure for a different project
or to test certificate-verified MaaS HTTPS.

For the supported development target, set
`ENMAAS_FUNCTIONAL_CONTEXT`, `ENMAAS_FUNCTIONAL_NAMESPACE` and
`ENMAAS_FUNCTIONAL_DASHBOARD` to the approved context, namespace and admitted
HTTPS dashboard origin. The harness checks these against its supported
target, verifies the MaaS service and then uses IPv4 loopback forwarding
for private access. A supplied legacy `ENMAAS_FUNCTIONAL_SERVER` must match
the dashboard exactly. See the [target checks](../tests/functional_test.go)
for the enforced bindings.

Set `ENMAAS_FUNCTIONAL_USAGE_USER` or `ENMAAS_FUNCTIONAL_POLICY_SUBJECT`
only to the approved existing synthetic ID for each selected scenario.
`ENMAAS_FUNCTIONAL_ALLOW_MUTATIONS=1` enables policy and key lifecycle
scenarios after operator authorization. A policy decision can write audit
records. Key cleanup reconciles an exact owned key, verifies revocation and
requires explicit invalidity when it has the credential.

### Podman on RHEL

`make podman-integration` runs the live single-server harness under the
`podman` build tag. The local fixture suite runs in default tests and
models the public HTTPS gateway, private metering and MaaS listeners, and
key ownership and cleanup behavior.

| Variable | Purpose |
|---|---|
| `ENMAAS_PODMAN_GATEWAY_URL` | Approved HTTPS gateway for login and quota session checks. |
| `ENMAAS_PODMAN_METERING_URL` | Approved private metering listener for health and readiness. |
| `ENMAAS_PODMAN_MAAS_URL` | Approved private endpoint for the MaaS lifecycle and identity checks. |
| `ENMAAS_PODMAN_ORIGIN` | Management origin for session requests. |
| `ENMAAS_PODMAN_CA_FILE` | Trusted PEM CA bundle for the gateway. |
| `ENMAAS_PODMAN_WRONG_CA_FILE` | Optional CA bundle for the negative TLS check. |
| `ENMAAS_PODMAN_USERNAME`, `ENMAAS_PODMAN_GROUPS` | Approved synthetic caller and groups. |
| `ENMAAS_PODMAN_ALLOW_MUTATIONS` | Set to `1` only after authorizing the selected mutation scenarios. |

Use approved private access such as SSH-local forwarding for HTTP listeners.
The harness validates URLs before requests. An unconfigured run reports
skips. The lifecycle uses a short-lived synthetic key and tests identity,
caller-scoped search, explicit validity, session and Origin controls, CA
trust, quota where supported, and verified revocation. Missing prerequisites
and unsupported quota routes yield explicit skips. The negative controls
require the expected rejection class. Audit or readback discrepancies leave
cleanup unresolved and require operator reconciliation.

### Credentials and cleanup

Both harnesses scope child-process credentials and supply key validation
through a mode-`0600` temporary file. The Podman harness strips inherited
`ENMAAS_*` settings before adding the case's credentials. The OpenShift
harness clears inherited authentication and identity and retains approved
Origin, CA and timeout settings. Scoped environments keep values out of
arguments. Privileged or same-user process inspection can still read them.

Keep fixture keys synthetic and omit credentials and potentially secret
stdout from failure diagnostics. For live runs, authorize the exact target
and ownership, verify cleanup independently, and report unresolved state
without printing a credential. The [onboarding runbook](onboarding.md#failure-recovery)
describes recovery after uncertain key or account changes.
