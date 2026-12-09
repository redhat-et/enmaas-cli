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

- [CLI reference](docs/cli-reference.md) for command syntax, endpoints, and credential scopes.
- [Capability matrix](docs/capability-matrix.md) for deployment prerequisites and verified profiles.
- [Onboarding runbook](docs/onboarding.md) for issuance, credential delivery, and offboarding.
- [Testing guide](docs/testing.md) for test commands, CI, and live-test boundaries.

Run `make test-all` and `go vet ./...` for local verification.
