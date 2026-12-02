# enmaas CLI

`enmaas` is a Go command-line client for EnMaaS API key management and PriceTag metering APIs. It provides focused noun-command groups, human output by default, and stable JSON output for automation.

## Install

Go 1.23 or newer is required.

```sh
make build
./dist/enmaas --help
```

To install a binary into `GOPATH/bin`:

```sh
go install ./cmd/enmaas
```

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

## Commands

Point `--server` at the approved endpoint for the command. For example,
`health` checks the metering service and `models public` reads the gateway's
configured public catalog.

```sh
enmaas --server "$METERING_URL" health --json
enmaas --server "$GATEWAY_ORIGIN" models public --json
```

See the [complete CLI reference](docs/cli-reference.md) for every command and flag.

```text
enmaas health
enmaas ready
enmaas keys create|list|get|revoke|validate
enmaas usage user|report
enmaas models list
enmaas policy decide
enmaas users create|list|bulk-create|provision|deactivate|reactivate
enmaas quota me|get|set
```

Use `enmaas <command> --help` for flags. `--json` emits one stable JSON document; `--color auto|always|never` controls ANSI color in human output.

`policy decide --subject-id` accepts the internal policy subject UUID returned by the policy administration API, not the partner user UUID.

Examples:

```sh
enmaas --server https://dashboard.example.com --token "$ENMAAS_TOKEN" \
  models list --json

enmaas --server http://127.0.0.1:18080 \
  --username admin@example.com --groups GE \
  keys create --name ci-key --expires-in 1h --json

enmaas --server http://127.0.0.1:18080 \
  usage user --user-id 00000000-0000-0000-0000-000000000000

enmaas --server http://127.0.0.1:18081 --token "$USER_MANAGEMENT_TOKEN" \
  users provision --subject admin --name 'Platform Admin' \
  --role super_admin --active

enmaas --server http://127.0.0.1:18081 --token "$ENMAAS_API_KEY" \
  quota get --json
```

Users can inspect only their own effective quota:

```sh
enmaas --server http://127.0.0.1:18081 --token "$ENMAAS_API_KEY" \
  quota me --json
```

`users bulk-create --create-keys` creates users and 30-day API keys. Use `keys create` when a different key lifetime is required.

## Container image

Every successful build of `main` publishes a multi-platform Linux container image containing the static `enmaas` binary:

```sh
docker run --rm ghcr.io/redhat-et/enmaas-cli:main --help
```

The image is also tagged with `latest` and `sha-<commit>`. Package visibility is controlled by GitHub Packages settings.

## Configuration

Persistent flags can also be supplied through environment variables:

- `ENMAAS_SERVER`
- `ENMAAS_TOKEN`
- `ENMAAS_USERNAME`
- `ENMAAS_GROUPS` (comma-separated)
- `ENMAAS_TENANT`
- `ENMAAS_TIMEOUT`

Explicit flags take precedence over environment variables. The CLI never prints bearer tokens, generated key values, or database credentials.

## Tests

See the [testing guide](docs/testing.md) for the framework and all test layers.

Run unit and client-contract tests:

```sh
make test
```

Run contract-shape compatibility tests:

```sh
go test -tags functional ./tests -run '^TestContractShapes$'
```

Build and run the live functional suite against the current `enmaas-cli-dev` deployment:

```sh
make functional
```

Run both live functional tests and retained contract-shape tests for upgrade regression:

```sh
make upgrade-regression
```

The functional harness obtains required secrets from OpenShift, starts a temporary `maas-api` port-forward, exercises API key lifecycle and metering/policy endpoints, and redacts generated key values from test failure output.
