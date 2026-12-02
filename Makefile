# dlma-api — build helpers
#
# The sandbox cannot write to the default Go caches (~/go/pkg/mod,
# ~/Library/Caches/go-build), so every target pins the module cache, GOPATH and
# build cache into ./.gocache. Nothing outside the workspace is required to
# build or test.

BINARY := bin/dlma-api
PKG    := ./...

export GOMODCACHE := $(CURDIR)/.gocache/mod
export GOPATH     := $(CURDIR)/.gocache/path
export GOCACHE    := $(CURDIR)/.gocache/build
export GOFLAGS    := -mod=mod
export CGO_ENABLED := 0

.PHONY: all build test vet check run clean tidy

all: check build

build:
	go build -trimpath -o $(BINARY) ./cmd/dlma-api

test:
	go test $(PKG)

vet:
	go vet $(PKG)

check: vet test

run:
	go run ./cmd/dlma-api

tidy:
	go mod tidy

clean:
	rm -rf bin
