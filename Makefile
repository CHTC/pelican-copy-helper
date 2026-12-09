BINARY := pelican-copy-helper

.PHONY: all build test integration-test lint fmt clean

all: build

build:
	go build -o $(BINARY) .

test:
	go test ./...

# End-to-end test against a Pelican federation and HTCondor pool in Docker
# Compose (see integration/). Requires Docker with Compose v2.
integration-test:
	go test -tags integration -count=1 -v -timeout 20m ./integration/

lint:
	golangci-lint run

fmt:
	gofmt -w .

clean:
	rm -f $(BINARY) integration/bin/pelican-copy-helper
