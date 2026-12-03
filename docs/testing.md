# EnMaaS CLI Testing Guide

Run the offline suites on Go **1.25.1** and the CI-pinned **1.26.11** for
hardening qualification.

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

## Opt-in EnMaaS kind smoke

Run the **CI** workflow manually with `integration_smoke` enabled to test
the exact Linux AMD64 candidate against a temporary kind deployment. The
job installs the pinned EnMaaS chart and bundled PostgreSQL, runs the Helm
connection test, and uses a loopback-only forward for CLI `health` and
`ready`. The smoke checks the candidate against the digest from the build
manifest and verifies each running container against its AMD64 image pin.
Before loading the synthetic provider settings, it checks TCP/443 egress
from a disposable pod to a private fixture. The fixture must respond before
filtering, the reject counter for that pod and destination on TCP/443 must
increase during the blocked connection, and the fixture must still respond
from the node.

The final workflow step removes the owned cluster, Docker network and
private workspace, and writes the local GitHub Actions job summary. Hosted
acceptance requires a visible cleanup receipt on the GitHub Actions run
summary. A forcibly terminated runner can prevent that step from running.
Without the visible receipt, treat removal as unverified.

The input defaults to false. Ordinary PR and push checks keep their existing
scope. Use the approved OpenShift runbook for platform qualification.

Run `python3 scripts/ci/test-enmaas-kind-smoke.py` with Bash and jq for the
offline failure checks. These fixtures exercise the script without creating
a cluster. The packet-filter check runs inside the opted-in AMD64 job.

## Live verification boundaries

Use live tests only for an approved target and approved synthetic identities.
Record the exact profile and selected scenarios in the evidence. A local
fixture pass establishes the behavior of the CLI or harness. Live claims
belong to the profiles in the [capability matrix](capability-matrix.md).

### OpenShift

`make functional` runs the OpenShift harness. `make upgrade-regression`
uses the same live harness plus contract checks. Set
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
