.PHONY: build test lint

build:
	go build -o bin/thema .

test:
	go test ./...

lint:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
	golangci-lint run
