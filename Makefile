BINARY := dist/enmaas

.PHONY: build test test-unit test-help test-golden test-compiled test-all functional upgrade-regression clean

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

functional: build
	ENMAAS_BIN=$(CURDIR)/$(BINARY) go test -tags functional ./tests -run '^TestFunctionalCLI$$' -v

upgrade-regression: build
	ENMAAS_BIN=$(CURDIR)/$(BINARY) go test -tags functional ./tests -run '^TestFunctionalCLI$$|^TestContractShapes$$' -v

clean:
	rm -rf dist
