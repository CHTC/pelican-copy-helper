BINARY := pelican-cred-helper

.PHONY: all build test lint fmt clean

all: build

build:
	go build -o $(BINARY) .

test:
	go test ./...

lint:
	golangci-lint run

fmt:
	gofmt -w .

clean:
	rm -f $(BINARY)
