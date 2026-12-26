---
title: Coverage and CI
description: How the core coverage gate collects fixed decisions, merges six native reports, and wires reusable CI for consumers.
---

## What the gate measures

Core does not accept a rounded coverage percentage. The gate builds a fixed
inventory before tests run and requires every selected statement block and every
decision outcome to be observed at least once.

A decision outcome has a stable identity of the form
`package:file:line:column:edge`. The edge records both sides of a condition,
loop entry and exit, and each switch, type-switch, and select alternative. The
inventory is derived from the production sources selected by the Go build
context, never from hit data. `_test.go` files and test-only helper packages stay
out of the denominator; a package that contains production code is production
even when its directory looks like a test helper. Statement instrumentation uses
the exact selected package import paths, so a module cache inside the checkout
is not mistaken for production source. The collector rejects package paths that
Go would interpret as patterns and fails closed if the comma-separated
`-coverpkg` argument exceeds 16,384 bytes.

Because the denominator is fixed before measurement, changing test order or
adding hits cannot move a target. A newly selected decision, a removed report,
or an unobserved edge fails the gate.

## Local collection

`just coverage` runs the checked-in collector:

```sh
go run ./cmd/covergate collect --out coverage
```

Pass `--timeout <duration>` to change the per-test-binary timeout:

```sh
go run ./cmd/covergate collect --out coverage --timeout 20m
```

The timeout defaults to `10m` (Go's default `-timeout`), both when the flag is
omitted and when the Go API sets `Options.Timeout` to zero. It is applied to
both the statement and decision `go test` invocations, so it bounds each test
binary rather than the overall coverage job. The CLI accepts any positive Go
duration such as `20m`, `1h`, or `90s`; a missing, malformed, zero, or negative
`--timeout` is a usage error that exits `2` without creating, removing, or
replacing artifacts, even when `--out` is absent or already populated. A
negative `Options.Timeout` in the Go API returns an error before output
preparation touches `--out`. `just coverage` keeps the `10m` default; pass an
explicit `--timeout` in a consumer coverage recipe when a different value is
needed.

The collector writes two files:

| File | Meaning |
| :--- | :--- |
| `coverage/inventory.json` | The fixed platform, source manifest, statements, and decision outcomes |
| `coverage/report.json` | The measured statement and decision hits for that inventory |

A successful run also self-checks the pair before returning. On failure, the
collector removes stale passing files and writes `coverage/failure.json`, so a
previous green artifact cannot be mistaken for the current run. If removing
stale passing files or writing `failure.json` fails, the collector reports both
the collection failure and the cleanup or write failure, exits nonzero, and
fails closed.

`just check` runs `lint` and `coverage` in order; the coverage recipe runs the
full instrumented suite. `just test` remains the separate uninstrumented pass.
The coverage recipe is not optional and the collector really fails when any
selected statement or decision is below 100%; the threshold is not weakened,
skipped, or rounded.

## cgo-free measurement

Measurement uses `CGO_ENABLED=0` so the gate does not require a C compiler.
A second `CGO_ENABLED=1` `go list` probe is detection-only: it parses the source
selection and fails closed if enabling cgo would add CgoFiles or otherwise change
the selected production set. It never compiles or runs cgo code. After measurement,
both selections are checked again so changes during the run fail closed. This
keeps the denominator identical on hosts and CI runners that have different C
toolchains.

The collector also freezes `GOFLAGS`, `GOWORK`, `GO111MODULE`, `GOOS`,
`GOARCH`, experiment/debug overrides, and the coverage hit variables before
selecting sources, so inherited environment settings cannot silently change
the reported set. It drops inherited `PWD` as well. On Unix, `PWD` may spell
the working directory through
a symlink; honoring it would make Go name overlay sources by that alias while
the collector canonicalizes the overlay keys. Each Go subprocess therefore
derives its physical working directory from its configured command directory,
so decision hits are recorded for the expected identities on every platform.

The frozen environment constrains only subprocesses launched by the collector;
it does not constrain the outer `go run` or `go test` invocation. Collector
subprocesses use the installed Go toolchain and never download another. Every
outer Go verification command—including focused tests, package and full suites,
coverage collection, local release checks, native CI, the merge runner, and
independent preflight—must confirm that the same Go binary reports `go1.27.5`
via `go env GOVERSION`, for example:

```sh
go env GOVERSION
```

`GOENV_VERSION` or another version-manager variable is not proof of the
effective toolchain.

## Six-platform CI

`.github/workflows/ci.yml` runs on pull requests, pushes, and manual dispatch.
It fans out the fixed native matrix:

| Runner | Platform |
| :--- | :--- |
| `ubuntu-24.04` | `linux/amd64` |
| `ubuntu-24.04-arm` | `linux/arm64` |
| `macos-15-intel` | `darwin/amd64` |
| `macos-15` | `darwin/arm64` |
| `windows-2025` | `windows/amd64` |
| `windows-11-arm` | `windows/arm64` |

Each job runs `just check` and, only on success, uploads exactly
`coverage/inventory.json` and `coverage/report.json` as
`coverage-<goos>-<goarch>`. The `coverage-merge` job depends on the whole matrix
and runs with `if: ${{ !cancelled() }}` so a failed matrix still reports a
failure instead of silently skipping the gate. Its guard fails closed unless
`needs.coverage.result` is `success` and all six `inventory.json`/`report.json`
pairs are present. It checks out the consumer repository at `${{ github.sha }}`,
downloads the six artifacts under `${{ runner.temp }}/coverage-reports` outside
the clean checkout, and verifies the fixed inventory and every report with the
checked-in gate. Every matrix job and the merge job assert, after `setup-go` and
before running `just check` or the merge, that `go env GOVERSION` equals
`go1.27.5`. There is no `continue-on-error`.

## Merge contract

`go run ./cmd/covergate merge --reports <dir>` accepts exactly six directories,
one for each `coverage-<goos>-<goarch>` pair. It rejects a missing, duplicated,
extra, or mismatched platform, a report that names the wrong platform, and an
unexpected file inside a platform directory.

The merge also rejects:

- a local or dirty checkout, or `GITHUB_SHA` that is not the clean checked-out
  `HEAD`;
- a different module path or Go version from the merge runner;
- altered or non-canonical `inventory.json` or `report.json` bytes;
- an inventory digest that does not match the report;
- a source manifest, decision inventory, or compiler statement witness that
  does not match a fresh `go list` / `go tool cover` / `go tool covdata`
  recomputation from the checkout;
- missing test evidence, untaken statements, or untaken decisions.

The recomputation builds no target binary. It uses compiler metadata only, so a
matching checksum alone is not accepted as proof that the reports describe the
checkout.

## Consumer wiring

A consumer calls the reusable workflow at job level, for example with
`jobs.quality.uses`. The called workflow owns the checkout, matrix, and quality
steps, so the call job declares only `uses` and `with`, with no `steps`,
`runs-on`, or checkout of its own:

```yaml
permissions:
  contents: read

jobs:
  quality:
    uses: outelier/core/.github/workflows/reusable-go-ci.yml@v0
    with:
      go-version: "1.27.5"
      core-ref: v0.1.2
```

`go-version` must be an exact Go toolchain version and `core-ref` must be a
canonical exact SemVer Go module tag (`vMAJOR.MINOR.PATCH`, optionally a valid
prerelease). Build metadata, leading-zero numeric prerelease identifiers, empty
dot members, a workflow major alias such as `v0`, a branch, a commit SHA, or
`latest` is rejected. The caller declares no `secrets:` and uses
`permissions: contents: read` only.

The job ID is arbitrary; `quality` is only an example. Exactly one job may make
this job-level reusable call. Any additional jobs must be ordinary step-based
jobs with `runs-on` and `steps`, read-only permissions, and no secrets. An
additional job-level `uses` or reusable workflow call is rejected, and any
step-level workflow call is rejected.

The checked-in reusable workflow declares exactly those two string inputs and
no secrets. It checks out `${{ github.repository }}` at `${{ github.sha }}`,
never the core repository or core source. It passes inputs through environment
variables, validates the version and tag before use in its coverage and merge
jobs, and runs `just check` literally on each runner with
`CORE_COVERGATE_REF` set to the validated `core-ref`. Its collection and merge
jobs assert that `go env GOVERSION` equals the `go`-prefixed validated
`go-version` input before invoking Go. The checked-in reusable workflow includes
those version assertions and merge-job validation of both inputs. The existing
published `@v0` ref does not include them, although its merge command uses the
caller-supplied `core-ref` and its coverage matrix validates the inputs.

The resolved reusable workflow commit cannot be read with
`github.workflow_sha` inside the called workflow: in a callee that value
identifies the caller workflow. Record the actual `referenced_workflows[].sha`
from the authorized Actions run/attempt metadata at verification and confirm
the pairing; `git ls-remote` alone does not establish which workflow revision a
run used. Keep `permissions: contents: read`; no token permission change is
needed.

## Consumer repository setup

Keep the collector output inside an ignored directory. Add this to the
consumer's `.gitignore`:

```gitignore
/coverage/
```

Add the same LF attribute the core repository uses so source digests match on
Windows and Unix checkouts. Add this to the consumer's `.gitattributes`:

```gitattributes
*.go text eol=lf
```

The collector writes `coverage/inventory.json` and `coverage/report.json` inside
the ignored `coverage/` directory. The merge job downloads the six platform
directories under `${{ runner.temp }}/coverage-reports`, outside the clean
checkout, so downloaded artifacts never dirty the repository.

The consumer's `just check` must run its own coverage collection with a
portable `just` variable that defaults the reference when CI does not set it:

```just
core_ref := env("CORE_COVERGATE_REF", "v0.1.2")

coverage:
    go run "github.com/outelier/core/cmd/covergate@{{core_ref}}" collect --out coverage

check: lint coverage
```

After all six jobs pass, the checked-in reusable workflow's merge job validates
`go-version` and `core-ref` before use, asserts the effective Go version, and
runs the same caller-supplied pinned module tag with its validated environment;
the `@v0` caveat in Consumer wiring still applies:

```sh
go run github.com/outelier/core/cmd/covergate@"$INPUT_CORE_REF" merge --reports "$COVERAGE_REPORTS"
```

Core itself never uses the published module: its `just coverage` always runs
`go run ./cmd/covergate`, so a local gate cannot pass by accidentally testing a
different released version.

## Line endings and origins

The inventory digests source bytes. Core commits `.gitattributes` with
`*.go text eol=lf` so Windows checkouts hash the same as Unix checkouts. Product
repositories that adopt the gate need the same attribute; without it, a checkout
can fail on digest equality even when the source is textually identical.

Reports record the module path and module-relative source paths. The absolute
repository origin, remote URL, and local directory are not part of the contract,
so a report can be verified from any checkout path with the same module and
commit. The merge still requires the triggering commit SHA to be available in
the checkout it inspects.

## Current status

Core v0.1.0 was verified at `2470b78205be3b9ae4245b2310a061d4352de0aa`
with Go 1.27.4. [CI run 47310328846](https://github.com/outelier/core/actions/runs/47310328846)
passed all six native jobs and the coverage merge. The six reports were checked
independently: each Darwin and Linux report covered 4,014 of 4,014 statements
and 3,093 of 3,093 decision outcomes; each Windows report covered 4,029 of
4,029 statements and 3,105 of 3,105 decision outcomes. This is release evidence
for that commit, not a substitute for the matrix on any later revision.

### Core v0.1.2 release evidence

Core `v0.1.2` was released at tag `v0.1.2` (annotated tag object
`a0695db462dff4146f4d78c7c57a5be83b917e7b`, peeled commit
`8039b38a5b5415e041703ccac1eafe6e9d6c390e`) with authenticated module checksum
`h1:QUN2d7FuislW66oOgYrYp2F04hzfZAjGL97QwuTl9Kk=`. Candidate CI
([run 51878582133 attempt 2](https://github.com/outelier/core/actions/runs/51878582133))
passed all six native jobs and the merge, and `check-commits`
([run 51878582156](https://github.com/outelier/core/actions/runs/51878582156))
passed. A Core-owned independent acceptance fixture commit
`20ab4312eefc055350f0804c835adfe41d49b5a2` passed in
[acceptance run 51886032958 attempt 1](https://github.com/outelier/core/actions/runs/51886032958)
on all six platforms and the merge with 100% fixture coverage. The Core
documentation updates are post-tag and were not part of the `v0.1.2` candidate or
tag. Outflow `main` and the updated local Outrelease checkout remain pinned to
Core `v0.1.1`; published Outrelease `main` remains on Core `v0.1.0` with Go
1.27.4. No product was repinned by this release.

### Reproduce locally

Use an exact Go 1.27.5 toolchain. Confirm that the same Go binary reports
`go1.27.5`; `GOENV_VERSION` is not proof of the effective toolchain:

```sh
go env GOVERSION
```

Run the outer verification commands; the guards fail closed before anything
runs if `coverage-local` or `coverage` already exists, leaving existing
artifacts untouched:

```sh
test ! -e coverage-local || exit 1
test ! -e coverage || exit 1
go test ./... -count=1
go vet ./...
go run ./cmd/covergate collect --out coverage-local
just check
```

Run each collection into an absent fresh output directory such as
`coverage-local` so stale passing files cannot mask a failure. A successful
collection writes `inventory.json` and `report.json`; a red run leaves
`failure.json` in the output directory after removing stale passing files. Read
that file for the exact missing statement or decision identity.

`just check` runs `lint` and `coverage` in that order. Its `coverage` recipe
runs `go run ./cmd/covergate collect --out coverage`, so `just check` writes the
default `coverage/` directory and is safe only when `coverage/` is absent. Do
not delete or move existing artifacts to make room. If `coverage/` already
exists, use the documented equivalent steps with a fresh absent `coverage-local`
path; its guard fails closed without touching existing artifacts:

```sh
test ! -e coverage-local || exit 1
just lint
go run ./cmd/covergate collect --out coverage-local
just audit
```

`just lint` runs `go vet ./...` and `golangci-lint`; `just audit` runs
`go mod verify` and `govulncheck` and is separate from `just check` (only
`just release-check` combines `check` and `audit`).

For the public documentation site, CI runs frozen install and
`pnpm exec nuxt generate` in the `documentation` repository, separately from
the Go gate. Artifact upload and protected deployment run only on default-branch
pushes. A one-time reviewer inspects the generated output locally: pages,
links, navigation, search, canonical and Open Graph URLs at the
`https://outelier.dev` root `/`, and the natively generated `/robots.txt` and
`/sitemap.xml`. These checks do not validate Core maintainer pages and do not
authorize deployment.

See [the Core release procedure](releasing-core.md) for the next verification steps.
