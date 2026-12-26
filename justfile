# Independent consumer acceptance fixture quality gates.
# Recipes use only `go` commands so they behave on Windows.

core_ref := env("CORE_COVERGATE_REF", "v0.1.2")

lint:
    go vet ./...
    go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 run

coverage:
    go run "github.com/outelier/core/cmd/covergate@{{core_ref}}" collect --out coverage

check: lint coverage
