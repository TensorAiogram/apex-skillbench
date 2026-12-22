.PHONY: all build test vet fmt-check go-test py-test lint clean

BINARY := bin/apex
PKG := ./...

all: build

build:
	go build -o $(BINARY) ./cmd/apex

test: go-test py-test

go-test:
	go test $(PKG)

vet:
	go vet $(PKG)

fmt-check:
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:" && gofmt -l . && exit 1)

py-test:
	python3 -m pytest

lint:
	ruff check python

clean:
	rm -rf bin dist reports .pytest_cache .ruff_cache
