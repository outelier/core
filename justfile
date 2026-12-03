# Local quality gates for the core module.
# Recipes intentionally use only `go` commands so they behave on Windows.

build:
    go build ./...

test:
    go test ./... -count=1

format:
    gofmt -w .

lint:
    go vet ./...
    go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run

coverage:
    go run ./cmd/covergate collect --out coverage

check: lint test coverage

audit:
    go mod verify
    go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...

release-check: check audit
