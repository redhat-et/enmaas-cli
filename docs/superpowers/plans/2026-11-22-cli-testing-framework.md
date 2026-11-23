# CLI Testing Framework Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Provide a repeatable CLI testing framework, comprehensive command documentation, and meaningful help for every command.

**Architecture:** Add a small black-box test harness that executes Cobra commands with captured output and deterministic HTTP servers. Layer command-level tests, help-contract tests, golden snapshots, and compiled-binary smoke tests. Keep behavior-specific tests in their existing command packages and shared assertions in `internal/clitest`.

**Tech Stack:** Go `testing`, `net/http/httptest`, Cobra, `encoding/json`, `os/exec`.

**Spec:** User request approved on 2026-11-22.

## Global Constraints

- Do not add a third-party assertion library.
- Unit tests must not require a live cluster.
- Generated secrets and bearer tokens must never appear in test output.
- Every visible command must support both `-h` and `--help`.
- Every visible command must have a meaningful short description; leaf commands must have a long description and example.

---

### Task 1: CLI Test Harness

**Files:**
- Create: `internal/clitest/clitest.go`
- Create: `internal/clitest/clitest_test.go`

**Interfaces:**
- Produces:
  - `type Result struct { Stdout, Stderr string; Err error }`
  - `func Run(t testing.TB, arguments ...string) Result`
  - `func (r Result) Success(t testing.TB) Result`
  - `func (r Result) Failure(t testing.TB) Result`
  - `func (r Result) Contains(t testing.TB, values ...string) Result`
  - `func (r Result) JSON(t testing.TB, target any) Result`
  - `func NewServer(t testing.TB, handler http.Handler) *httptest.Server`

- [ ] Write tests that execute a successful command, a failing command, JSON decoding, substring assertions, and HTTP server cleanup.
- [ ] Run `go test ./internal/clitest` and verify the package is undefined.
- [ ] Implement the harness with environment isolation and captured stdout/stderr.
- [ ] Run `go test ./internal/clitest` and verify all tests pass.

### Task 2: Help Contract

**Files:**
- Create: `internal/cli/help_test.go`
- Modify: command constructors in `internal/cli`

**Interfaces:**
- Consumes: `clitest.Run`.
- Produces: table-driven help coverage for the complete command tree.

- [ ] Write a test that walks the root command and verifies every visible command has a short description, leaf commands have long descriptions and examples, and `-h` equals `--help`.
- [ ] Run the test and verify it fails for commands missing metadata.
- [ ] Add meaningful `Long` and `Example` metadata to every command.
- [ ] Run `go test ./internal/cli` and verify the help contract passes.

### Task 3: Golden Help Snapshots

**Files:**
- Create: `internal/cli/golden_test.go`
- Create: `internal/cli/testdata/help/*.txt`

**Interfaces:**
- Consumes: `clitest.Run`.
- Produces: stable help snapshots with `UPDATE_GOLDEN=1` support.

- [ ] Write a golden test for every visible command.
- [ ] Run it once to verify it fails because snapshots do not exist.
- [ ] Generate snapshots with `UPDATE_GOLDEN=1`.
- [ ] Run `go test ./internal/cli` and verify snapshots are stable.

### Task 4: Compiled Binary Smoke Tests

**Files:**
- Create: `tests/compiled_test.go`
- Modify: `Makefile`

**Interfaces:**
- Consumes: `ENMAAS_BIN` or builds a temporary binary.
- Produces: `test-compiled` and `test-all` Make targets.

- [ ] Write compiled-binary tests for `--version`, `-h`, and `--help`.
- [ ] Run the test and verify it fails before the Make target exists.
- [ ] Add Make targets and ensure the binary is built first.
- [ ] Run `make test-compiled` and verify it passes.

### Task 5: Documentation

**Files:**
- Create: `docs/cli-reference.md`
- Create: `docs/testing.md`
- Modify: `README.md`

**Interfaces:**
- Consumes: final command tree and test framework.
- Produces: complete user and maintainer documentation.

- [ ] Document every command, flag, environment variable, authentication mode, and JSON output.
- [ ] Document the testing framework, test layers, golden updates, and Make targets.
- [ ] Link both documents from the README.
- [ ] Run `go test ./...`, `go vet ./...`, and `make test-all`.
