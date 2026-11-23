# EnMaaS CLI Testing Guide

The CLI uses a layered testing framework built on Go's standard `testing` package, Cobra, and `net/http/httptest`.

## Test framework

The shared harness lives in `internal/clitest`.

The framework follows three established CLI-testing practices:

- Go's standard `testing` package favors table-driven subtests, deterministic cleanup, and black-box `_test` packages.
- Cobra defines the help contract through `Short`, `Long`, `Example`, organized subcommands, and automatic `-h`/`--help` support.
- `net/http/httptest` supplies deterministic HTTP servers so unit tests do not depend on a live cluster.

| Function or method | Purpose |
|---|---|
| `Run(t, args...)` | Execute the CLI with captured stdout, stderr, and isolated environment variables. |
| `Result.Success(t)` | Assert that a command exited successfully. |
| `Result.Failure(t)` | Assert that a command failed. |
| `Result.Contains(t, values...)` | Assert that output or the returned error contains each value. |
| `Result.JSON(t, target)` | Decode stdout as stable JSON. |
| `NewServer(t, handler)` | Start an `httptest.Server` and close it with the test. |
| `AssertGolden(t, name, data)` | Compare output with a golden file. |

## Test layers

| Layer | Location | Command |
|---|---|---|
| Unit | `internal/...` | `make test-unit` |
| Help contract | `internal/cli/help_test.go` | `make test-help` |
| Golden help snapshots | `internal/cli/golden_test.go` | `make test-golden` |
| Compiled binary | `tests/compiled_test.go` | `make test-compiled` |
| All local layers | multiple | `make test-all` |
| Functional | `tests/functional_test.go` | `make functional` |
| Contract shapes | `tests/contract_test.go` | `go test -tags functional ./tests -run '^TestContractShapes$'` |
| Upgrade regression | functional plus contracts | `make upgrade-regression` |

## Updating golden files

When help text intentionally changes, regenerate the snapshots:

```sh
UPDATE_GOLDEN=1 go test ./internal/cli -run '^TestGoldenHelpSnapshots$'
```

Then inspect the diff and run:

```sh
make test-golden
```

## Writing a command test

Use `clitest.Run` for command-level tests:

```go
func TestExampleCommand(t *testing.T) {
    server := clitest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        _, _ = w.Write([]byte(`{"status":"ok"}`))
    }))

    var value struct {
        Status string `json:"status"`
    }
    clitest.Run(t, "--json", "--server", server.URL, "health").
        Success(t).
        JSON(t, &value)
}
```

## Best practices

- Use table-driven subtests for command matrices.
- Use `httptest.Server` instead of a live cluster in unit tests.
- Assert stable JSON rather than formatted text when possible.
- Use golden files only for help text and other intentionally stable output.
- Run compiled-binary smoke tests for real process behavior.
- Keep secrets out of test names, output, and error messages.
- Run `make test-all` before merging local changes.
