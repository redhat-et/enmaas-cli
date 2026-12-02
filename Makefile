BINARY := dist/enmaas

.PHONY: build test test-unit test-help test-golden test-compiled test-all functional podman-integration upgrade-regression clean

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

clean:
	rm -rf dist
