BINARY := dist/enmaas

# Local versioned binary candidates. VERSION is validated before use and
# passed to recipes through the environment so its value is never expanded
# into shell command text. GOTOOLCHAIN=local disables Go's automatic
# toolchain substitution during candidate builds so the toolchain in PATH
# is used; it does not by itself pin an exact toolchain version — the
# selected toolchain is printed by the candidates recipe, and formal
# toolchain pinning is a separate release decision.
VERSION ?= 0.1.0-dev
export VERSION
GOTOOLCHAIN ?= local
SHA256SUM := $(shell command -v sha256sum 2>/dev/null || echo 'shasum -a 256')

.PHONY: build test test-unit test-help test-golden test-compiled test-all functional podman-integration upgrade-regression clean candidates verify-candidates

build:
	mkdir -p dist
	go build -trimpath -o $(BINARY) ./cmd/enmaas

test:
	go test ./...

test-unit:
	go test ./internal/...

test-help:
	go test ./internal/cli -run '^TestHelpContractCoversEveryCommand$$|^TestCommandMetadataIsMeaningful$$' -v

test-golden:
	go test ./internal/cli -run '^TestGoldenHelpSnapshots$$' -v

test-compiled: build
	go test -tags compiled ./tests -run '^TestCompiledCLI$$' -v

test-all: build
	go test ./...
	go test -tags compiled ./tests -run '^TestCompiledCLI$$' -v

# Live targets disable Go's test-result caching (-count=1): a live result
# must reflect the current environment, not a previously cached run. Direct
# go test invocations of these suites should also include -count=1.
functional: build
	ENMAAS_BIN=$(CURDIR)/$(BINARY) go test -tags functional ./tests -run '^TestFunctionalCLI$$' -count=1 -v

# Live Podman integration: opt-in only. The podman build tag keeps this out
# of ordinary go test ./..., make test-all, and CI. Every scenario is driven
# exclusively by ENMAAS_PODMAN_* variables; see docs/testing.md.
podman-integration: build
	ENMAAS_BIN=$(CURDIR)/$(BINARY) go test -tags podman ./tests -run '^TestPodmanIntegration$$' -count=1 -v

upgrade-regression: build
	ENMAAS_BIN=$(CURDIR)/$(BINARY) go test -tags functional ./tests -run '^TestFunctionalCLI$$|^TestContractShapes$$' -count=1 -v

dist:
	mkdir -p dist

# candidates builds the local versioned Linux AMD64 and ARM64 binaries and
# their SHA-256 manifest. The version is validated inside the recipe from
# the shell environment, so an unsafe value can never be expanded into
# shell command text or make target names, and a failed build cannot leave
# a stale binary or checksum manifest behind. Local engineering
# preparation only: not an official release, and nothing is published.
candidates: | dist
	@case "$$VERSION" in \
	    ''|*[!A-Za-z0-9._-]*) \
	      printf 'ERROR: VERSION must be non-empty and limited to letters, digits, dots, underscores and hyphens; got "%s"\n' "$$VERSION" >&2; \
	      exit 1 ;; \
	  esac
	@rm -f dist/SHA256SUMS dist/enmaas_"$$VERSION"_linux_amd64 dist/enmaas_"$$VERSION"_linux_arm64
	GOTOOLCHAIN=$(GOTOOLCHAIN) CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
	  go build -trimpath -buildvcs=true \
	  -ldflags "-X github.com/rcook/enmaas-cli/internal/cli.cliVersion=$$VERSION" \
	  -o dist/enmaas_"$$VERSION"_linux_amd64 ./cmd/enmaas
	GOTOOLCHAIN=$(GOTOOLCHAIN) CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
	  go build -trimpath -buildvcs=true \
	  -ldflags "-X github.com/rcook/enmaas-cli/internal/cli.cliVersion=$$VERSION" \
	  -o dist/enmaas_"$$VERSION"_linux_arm64 ./cmd/enmaas
	@cd dist && $(SHA256SUM) enmaas_"$$VERSION"_linux_amd64 enmaas_"$$VERSION"_linux_arm64 > SHA256SUMS.tmp
	@mv dist/SHA256SUMS.tmp dist/SHA256SUMS
	@printf 'Toolchain used by this build: '
	@GOTOOLCHAIN=$(GOTOOLCHAIN) go version
	@printf 'Confirmed by binary metadata: '
	@go version -m dist/enmaas_"$$VERSION"_linux_amd64 | sed -n '1s/.*: /built by /p'
	@printf 'Candidates for version %s:\n' "$$VERSION"
	@ls -l dist/enmaas_"$$VERSION"_linux_*
	@printf 'Manifest: dist/SHA256SUMS\n'

# verify-candidates verifies the EXISTING candidate artifacts and checksum
# manifest without rebuilding, modifying or replacing anything. It fails
# closed on a missing or modified binary, a missing manifest, or a manifest
# that is incomplete, contains duplicate or unexpected entries, or belongs
# to a different candidate version.
verify-candidates:
	@case "$$VERSION" in \
	    ''|*[!A-Za-z0-9._-]*) \
	      printf 'ERROR: VERSION must be non-empty and limited to letters, digits, dots, underscores and hyphens; got "%s"\n' "$$VERSION" >&2; \
	      exit 1 ;; \
	  esac
	@test -f dist/enmaas_"$$VERSION"_linux_amd64 || \
	  { printf 'ERROR: missing candidate dist/enmaas_%s_linux_amd64\n' "$$VERSION" >&2; exit 1; }
	@test -f dist/enmaas_"$$VERSION"_linux_arm64 || \
	  { printf 'ERROR: missing candidate dist/enmaas_%s_linux_arm64\n' "$$VERSION" >&2; exit 1; }
	@test -f dist/SHA256SUMS || \
	  { printf 'ERROR: missing checksum manifest dist/SHA256SUMS\n' >&2; exit 1; }
	@awk -F '  ' \
	  -v amd64="enmaas_$$VERSION""_linux_amd64" \
	  -v arm64="enmaas_$$VERSION""_linux_arm64" \
	  'BEGIN { n_amd64 = 0; n_arm64 = 0; bad = 0 } \
	   NF != 2 { printf "ERROR: manifest entry %d is malformed\n", NR > "/dev/stderr"; bad = 1; next } \
	   length($$1) != 64 || $$1 ~ /[^0-9A-Fa-f]/ \
	     { printf "ERROR: manifest entry %d has a malformed digest\n", NR > "/dev/stderr"; bad = 1; next } \
	   $$2 == amd64 { n_amd64++ } \
	   $$2 == arm64 { n_arm64++ } \
	   $$2 != amd64 && $$2 != arm64 \
	     { printf "ERROR: unexpected or wrong-version manifest entry %s\n", $$2 > "/dev/stderr"; bad = 1 } \
	   END { \
	     if (n_amd64 != 1) { printf "ERROR: expected exactly one entry for %s, found %d\n", amd64, n_amd64 > "/dev/stderr"; bad = 1 } \
	     if (n_arm64 != 1) { printf "ERROR: expected exactly one entry for %s, found %d\n", arm64, n_arm64 > "/dev/stderr"; bad = 1 } \
	     exit bad \
	   }' dist/SHA256SUMS
	@cd dist && $(SHA256SUM) --check SHA256SUMS
	@printf 'Checksum verification passed.\n'

clean:
	rm -rf dist
