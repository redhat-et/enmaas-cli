# EnMaaS CLI

`enmaas` is a Go command-line client for MaaS API keys and PriceTag account,
usage, policy and quota APIs. It reads anonymous model catalogs on supported
standalone gateways and authenticated model catalogs on Praxis gateways. The
CLI covers API management across supported Podman and OpenShift profiles. Use
the platform's deployment tooling for service installation and lifecycle
operations.

## Install

Build from the repository with Go 1.23 or newer. See the [testing guide](docs/testing.md)
for qualification toolchains.

```sh
make build
./dist/enmaas --help
```

`go install ./cmd/enmaas` installs the CLI in `GOBIN` or the Go workspace's
`bin` directory.

### Local versioned candidates

The candidate targets create and verify local Linux AMD64 and ARM64 binaries.
Run the build from the exact source revision you intend to verify.

```sh
make candidates VERSION=0.1.0-dev
make verify-candidates VERSION=0.1.0-dev
```

The outputs in `dist/` are
`enmaas_0.1.0-dev_linux_amd64`, `enmaas_0.1.0-dev_linux_arm64` and
`SHA256SUMS`. Verification checks the existing files without rebuilding.
Use the binary matching the target architecture. For example, on Linux AMD64,
install it into a user-owned directory on your `PATH`:

```sh
mkdir -p "$HOME/.local/bin"
install -m 755 dist/enmaas_0.1.0-dev_linux_amd64 "$HOME/.local/bin/enmaas"
enmaas --version
```

For macOS, use the native source build. The Linux candidates are engineering
artifacts. Release owners determine approved platforms, signing, provenance
and publication. The [CI workflow](.github/workflows/ci.yml) separately configures
container image publication on successful `main` pushes.

## Use

Point `--server` at the approved endpoint for the command. For example,
`health` checks the metering service and `models public` reads the gateway's
configured public catalog.

```sh
enmaas --server "$METERING_URL" health --json
enmaas --server "$GATEWAY_ORIGIN" models public --json
```

`users bulk-create --create-keys` mints each key through the partner user API,
which selects its owner, groups and expiry and records it for revocation when
the user is deactivated. Configure `PARTNER_USER_KEY_GROUP` and the MaaS
connection on the metering service. Bulk creation needs only the metering
`--server` and user-management `--token`; legacy `--maas-*` flags are accepted
but deprecated and ignored. Use `keys create` for a separately managed key
with an explicit lifetime.

Use [models gateway](docs/cli-reference.md#enmaas-models-gateway) with an
approved HTTPS origin and a recipient key file to read the authenticated
Praxis catalog.

Use [models register, registered and unregister](docs/cli-reference.md#enmaas-models-register)
for standalone model registration. Load the separate root operator bearer into
`ENMAAS_TOKEN` and forward the registry's loopback port over SSH. Ordinary
inference keys do not grant registry access. For example, with the tunnel open:

```sh
enmaas --server http://127.0.0.1:18088 --timeout 3m models register local/qwen3.8-27b-int4 \
  --upstream-model qwen3.8-27b-int4 --endpoint http://10.0.0.4:8000 \
  --credential qwen --input-usd-per-million 0.10 --output-usd-per-million 0.30
enmaas --server http://127.0.0.1:18088 models registered --json
```

`--credential` names a preconfigured server-side alias. The current registry
accepts allowlisted private IPv4 backend origins over HTTP. Both prices are
required, allow zero, and have a maximum of 999999.9999 with four decimal
places; the input rate includes cached input. The repaired RHEL evaluation
candidate at Mini `fad55f5` passed the CLI/UI registration lifecycle, gateway
inference and usage checks, ledger/quota agreement, restart persistence and
activation rollback checks. These results cover the tested evaluation profile;
they do not establish production readiness or OpenShift qualification. See the
[capability matrix](docs/capability-matrix.md#standalone-registry-qualification)
for the verified scope.

Use the [CLI reference](docs/cli-reference.md) for all 26 commands, credential
selection, flags, environment variables and custom CA setup. See the
[onboarding runbook](docs/onboarding.md) for managed user provisioning,
credential delivery and recovery.

## Qualification and development

The [capability matrix](docs/capability-matrix.md) records which operations
were verified on each profile and which release decisions are open. Engineering
acceptance applies to the demonstrated scope. Dev Preview and Technology
Preview delivery require approval of the exact release artifacts and deployment
profiles.

Run `make test-all` and `go vet ./...` for local verification. See the
[testing guide](docs/testing.md) for exact-binary checks and live-test boundaries.
