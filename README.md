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

## Commands

See the [complete CLI reference](docs/cli-reference.md) for every command and flag.

```text
enmaas health
enmaas ready
enmaas keys create|list|get|revoke|validate
enmaas usage user|report
enmaas models list
enmaas policy decide
enmaas users create|list|bulk-create|provision|deactivate|reactivate
enmaas quota get|set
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

`users bulk-create --create-keys` creates users and 30-day API keys. Use `keys create` when a different key lifetime is required.
```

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

## Disposable OpenShift environment

The deployment is isolated to namespace `enmaas-cli-dev` and uses locally cloned `enmaas-api`, `pricetag-metering`, `pricetag`, and `praxis-ai` repositories. It intentionally does not use `enmaas-mini`.

Prerequisites:

- `oc` logged in to the intended OpenShift cluster
- `kubectl`
- `yq`
- `envsubst`
- `openssl`
- the source repositories listed above as siblings in this repository

Deploy after reviewing the target cluster:

```sh
CONFIRM_ENMAAS_DEPLOYMENT=true ./scripts/deploy.sh
```

Reuse previously built images without starting new OpenShift builds:

```sh
CONFIRM_ENMAAS_DEPLOYMENT=true SKIP_IMAGE_BUILDS=true ./scripts/deploy.sh
```

The deployment:

- creates build-scoped egress and DNS network policies
- builds internal-registry images from source
- pins every workload image by immutable digest
- installs CNPG and creates a single PostgreSQL instance
- generates database and API secrets
- server-dry-runs rendered manifests before applying them
- waits for `maas-api`, `metering-service`, and `praxis` rollouts

The script refuses to deploy without `CONFIRM_ENMAAS_DEPLOYMENT=true`, verifies the API server URL, and confines resources to `enmaas-cli-dev`.
