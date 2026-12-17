# EnMaaS CLI

`enmaas` manages MaaS API keys and reads or manages PriceTag accounts, usage,
policy and quotas. It reads the scoped PriceTag catalog, the authenticated
Praxis catalog and, where configured, anonymous model inventory. Use the
platform's deployment tools to install services and the gateway's inference
API to invoke models.

## Install

Build from the repository with Go 1.23 or newer. The
[testing guide](docs/testing.md) lists the toolchain pinned in CI.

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
and publication.

## Quick start

Use the approved service URL for each command. For HTTPS endpoints with a
private CA, add `--ca-file` with the trusted CA bundle. Keep the recipient
inference key in a file readable only by its owner.

```sh
enmaas --server "$METERING_URL" health --json
enmaas --server "$GATEWAY_ORIGIN" models gateway --key-file "$KEY_FILE" --json
```

Use `models public` only with an origin that the deployment operator has
configured for anonymous inventory.

Use [models register, registered and unregister](docs/cli-reference.md#enmaas-models-register)
for standalone model registration. Load the separate root operator bearer into
`ENMAAS_TOKEN` and forward the registry's loopback port over SSH. Ordinary
inference keys do not grant registry access. Retrieve the registry public certificate through trusted SSH and save it as `registry.pem`; verified HTTPS is required even inside the tunnel. For example, with the tunnel open:

```sh
enmaas --server https://127.0.0.1:18088 --ca-file registry.pem --timeout 3m models register local/qwen3.8-27b-int4 \
  --upstream-model qwen3.8-27b-int4 --endpoint http://10.0.0.4:8000 \
  --credential qwen --input-usd-per-million 0.10 --output-usd-per-million 0.30
enmaas --server https://127.0.0.1:18088 --ca-file registry.pem models registered --json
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

The historical live registry evaluation predates the HTTPS remediation; current TLS behavior is covered by the updated client and compiled fixtures.

- [CLI reference](docs/cli-reference.md) for command syntax, endpoints, and credential scopes.
- [Capability matrix](docs/capability-matrix.md) for deployment prerequisites and verified profiles.
- [Onboarding runbook](docs/onboarding.md) for issuance, credential delivery, and offboarding.
- [Testing guide](docs/testing.md) for test commands, CI, and live-test boundaries.

Run `make test-all` and `go vet ./...` for local verification.
