---
title: Releasing Core
description: The v0.1.2-specific conditional procedure for verifying and releasing a Core module and readying the reusable workflow refs, with the completed Core v0.1.2 release record.
---

## Post-release status

Core `v0.1.2` was released and independently verified at commit
`8039b38a5b5415e041703ccac1eafe6e9d6c390e` (tag `v0.1.2`, annotated tag object
`a0695db462dff4146f4d78c7c57a5be83b917e7b`) with authenticated module checksum
`h1:QUN2d7FuislW66oOgYrYp2F04hzfZAjGL97QwuTl9Kk=`. Candidate CI
([run 51878582133 attempt 2](https://github.com/outelier/core/actions/runs/51878582133))
passed all six native jobs and the merge, and `check-commits`
([run 51878582156](https://github.com/outelier/core/actions/runs/51878582156))
passed. A Core-owned independent acceptance fixture commit
`20ab4312eefc055350f0804c835adfe41d49b5a2` passed in
[acceptance run 51886032958 attempt 1](https://github.com/outelier/core/actions/runs/51886032958)
on all six platforms and the merge with 100% fixture coverage. Outflow `main` and
the updated local Outrelease checkout remain pinned to Core `v0.1.1`; published
Outrelease `main` (commit `7296c73908a805b47af778e71be451d9f24f70ba`) remains on
Core `v0.1.0` with Go 1.27.4. No product was repinned by this release.
The corresponding public documentation update is an uncommitted working-tree
change and is not published.

The candidate language below describes the pre-tag gates that had to be satisfied
before `v0.1.2` was published; those gates have been met. These instructions are
the `v0.1.2`-specific runbook: a future release must adapt the version-specific
instructions rather than execute them as written.

## Scope

This is a release procedure, not a publishing command. Do not tag, push,
dispatch, or publish while following this page unless the applicable release has
been explicitly approved and every gate below is satisfied. The procedure was
used for the now-released, independently verified Core `v0.1.2` release, which
follows the already-published `v0.1.0` and `v0.1.1` releases.

State at pre-tag preparation (historical for `v0.1.2`):

- Only `v0.1.0` and `v0.1.1` existed as immutable Go module tags, and `v0.1.2`
  was absent locally and remotely. Existing module tags must not be moved,
  recreated, or deleted.
- Since publication, `v0.1.2` is likewise an immutable Go module tag and must
  not be moved, recreated, or deleted.
- `v0` is an existing reusable-workflow major alias. Treat it as strictly
  read-only for this release: do not move, delete, recreate, or force-push it.
  Record its peeled commit and unpeeled remote object ID before tagging and
  verify both are unchanged after tagging.
- Before publication, `v0.1.2` was a candidate, not a release, until the exact
  candidate commit passed the six-platform native CI, the separate
  `check-commits` workflow, and all remaining release gates, and publication was
  explicitly authorized. That gate is now satisfied and `v0.1.2` is released and
  independently verified (see Post-release status); historical `v0.1.0` or
  `v0.1.1` evidence was not treated as evidence for `v0.1.2`.
- Until `v0.1.2` was published and independently verified, public documentation
  and consumer pins were not to claim `v0.1.2` was available. After release
  verification, public availability documentation was updated to describe
  released Core `v0.1.2` while keeping product pins unchanged (Outflow and the
  local Outrelease checkout `v0.1.1`; published Outrelease `main` `v0.1.0`).
- The historical `v0.1.0` release evidence in [Coverage and CI](coverage-and-ci.md)
  remains historical evidence for `v0.1.0`; it was not erased or rewritten while
  preparing `v0.1.2`, and should not be. Any historical `v0.1.1` evidence stays
  separate from the `v0.1.2` evidence and is not supplied by this page.

The release candidate is one exact commit SHA. CI, the `v0.1.2` tag, and module
resolution must identify that candidate. The existing `v0` workflow alias must
keep resolving to its recorded revision. Verify the module checksums
independently. A failed check or an identity mismatch blocks release.

## Approvals and separation of duties

Two separate approvals are required:

1. **Candidate-push approval.** Explicit authorization to push the release
   candidate commits and run candidate CI. Record the approver and time. This
   does not authorize tagging.
2. **Publication approval.** Explicit authorization, with approver and time, to
   create and push the exact `v0.1.2` tag on the recorded candidate. It is
   granted only after every pre-tag gate passes.

Pre-tag gates and post-tag verification are distinct: evidence that can only
exist after the tag is pushed is not a pre-tag gate. Do not substitute another
version or guess a tag. If anything is incomplete or unverified, stop and report
the blocker instead of tagging.

## Prepare and record the clean candidate

Run these git, Go, and `just` examples from the `core/` checkout root unless a
section explicitly says to run them in an independent consumer module or
Core-owned verification fixture outside the Core checkout.

Confirm that the required `v0.1.2` code and documentation changes are complete,
reviewed, and authorized. Confirm that the canonical remote is the approved
`github.com/outelier/core` repository. The release owns no version lookup: the
module version is selected explicitly as `v0.1.2`.

Stage only plan-owned hunks; never use `git add -A` and never absorb unrelated or
pre-existing edits into the candidate. Commit the release documentation,
caller-contract fixtures/tests, and any missing relied-on tests with entirely
lowercase UTF-8 Conventional Commit titles and existing hooks enabled. Confirm
the worktree is clean, then record the exact candidate SHA:

```bash
git status --porcelain
test -z "$(git status --porcelain)" || exit 1
CANDIDATE=$(git rev-parse HEAD)
printf '%s\n' "$CANDIDATE"
```

All subsequent verification uses that recorded SHA. Do not preflight or tag a
dirty tree or a moving SHA. If a preserved pre-existing edit (for example the
existing `docs/coverage-and-ci.md` edit) prevents a clean release checkout
without explicit authorization to include it, stop and report the blocker rather
than absorbing or discarding it.

Before recording the candidate, confirm the relied-on Core contracts are covered:
`dist` strict-reader and checksum tests cover missing required keys, explicit
`null` `os`/`arch` pairs, rejected `artifacts: null`, and checksum records emitted
from `Artifact.Name` when `Name` differs from `Path`; the Core-owned commit-title
check `perl scripts/check-commits-test` passes and its full test count and
branch-coverage evidence are recorded separately from the hosted `check-commits`
result and the Go coverage percentage. The suite must exercise every validator
branch. No Perl branch-coverage tool is checked into Core or assumed available by
this page; do not invent a tool or record an unperformed passing result. Obtain
branch-coverage evidence from an actually available, documented method before
tagging, or stop and report the missing branch-coverage method as a release
blocker. Missing branch-coverage evidence blocks the tag and handoff; do not
proceed until it is obtained or the plan gate is explicitly resolved. Also
confirm configuration-error exit mapping and redaction tests match the selected
rule. If a required test is missing, add it before the candidate; do not change a
relied-on contract to match a test.

## Exact Go toolchain and local verification

Use Go `1.27.5` for all outer Go invocations. Confirm that the same Go binary
reports `go1.27.5`; `GOENV_VERSION` or another version-manager variable is not
proof of the effective toolchain:

```bash
go env GOVERSION
```

The output must be `go1.27.5`. Every outer Go verification command—including
focused and fail-first tests, package and full suites, lint/format checks,
coverage collection, `just release-check`, native CI, the merge runner,
independent preflight, and post-tag resolution—must use that same Go `1.27.5`
binary. The checked-in collector freezes its environment for the subprocesses
it launches; that frozen environment does not constrain the outer `go run` or
`go test` invocation.

Verify the default `coverage/` path is absent before choosing the local gate.
Never delete or move existing coverage artifacts to make room, never run
`just release-check` when `coverage/` already exists, and do not run a redundant
separate collection after `just release-check`.

When `coverage/` is absent, run the full suite and `just release-check` from the
`core/` checkout root. `just release-check` runs `lint`, the coverage collection
into the now-absent `coverage/`, and `audit` (`go mod verify` and `govulncheck`):

```bash
test ! -e coverage || exit 1
go test ./... -count=1
just release-check
```

When `coverage/` already exists, do not overwrite it. Run the defined equivalent
check instead from the `core/` checkout root, using a fresh absent dedicated
output directory such as `coverage-release` for the collector (the unchanged
collector with an explicit `--out`) and `just audit` for the audit checks:

```bash
test -e coverage || exit 1
test ! -e coverage-release || exit 1
go test ./... -count=1
just lint
go run ./cmd/covergate collect --out coverage-release
just audit
```

This covers the full Core suite, lint/format checks, `just release-check` (or its
documented equivalent, including `go mod verify` and `govulncheck`), and the
existing statement-and-decision coverage gate. If any check fails, fix and commit
a new candidate, record its new SHA, and repeat every gate.

## Caller fixture and reusable workflow contract

The reusable workflow remains version-agnostic: the caller supplies exactly two
string inputs, `go-version` and `core-ref`, and no secrets. `core-ref` is the
exact Go module tag consumed by the workflow; the reusable workflow alias in
`uses:` is `@v0`. In the pre-tag `v0.1.2` procedure, `v0.1.2` was the target caller
example; it is now published and independently verified (see Post-release
status):

```yaml
name: Consumer CI
on: [push, pull_request]
permissions:
  contents: read
jobs:
  quality:
    uses: outelier/core/.github/workflows/reusable-go-ci.yml@v0
    with:
      go-version: "1.27.5"
      core-ref: v0.1.2
```

Do not swap the two pins, replace either with a branch, SHA, or alias, or place a
SHA in `core-ref`. For the independent caller probe, keep the fixture's names
and quoting as shown so the contract test can mutate it to exercise invalid
inputs.

The candidate's caller-contract validator and tests must accept that exact
shape and reject:

- swapped values, a SHA, branch, alias, or inexact version in `core-ref`;
- malformed exact tags such as `v0.1.2+build` and `v0.1.2-rc.01` (build
  metadata and leading-zero numeric prerelease identifiers are rejected);
- a SHA, branch, or non-major ref for the workflow reference.

Include a valid prerelease fixture (for example `v0.1.2-rc.1`) that the validator
accepts so the checks do not reject all prereleases. A historical `v0.1.0` or
`v0.1.1` fixture is not evidence for `v0.1.2`.

Verify the caller fixture declares no `secrets:`, uses only
`permissions: contents: read`, and makes exactly one job-level reusable call.
The validator must reject `steps` or `runs-on` on the reusable-call job, write
permissions or `secrets:` on an additional job, step-level workflow calls, and
additional job-level `uses`. Verify the reusable workflow declares exactly the
two string inputs and no secrets; checks out the consumer repository at
`${{ github.sha }}`, never Core; validates both inputs before use in each job;
runs `just check` with `CORE_COVERGATE_REF` set to the validated `core-ref`; uses
current stable Action majors; and has no `continue-on-error`. Verify the merge
job runs `covergate merge` from the **same validated exact `core-ref`** used for
collection, validating the input before use; a green merge job by itself is not
evidence that it used the pinned module. These contract checks apply to the
checked-in candidate workflow; they do not claim what the acceptance run's
published workflow independently asserts. The Consumer wiring section of
[Coverage and CI](coverage-and-ci.md) documents the distinction between the
checked-in and published `@v0` workflows.

Run the caller-contract test from the `core/` checkout root with the independent
consumer fixture path supplied explicitly as an absolute path.
`TestReusableWorkflowCallerContract` is the actual external-fixture target test
and expects `core-ref: v0.1.2`:

```bash
CALLER_FIXTURE=<absolute-path-to-independent-consumer-caller-yaml> \
  go test ./internal/covergate \
  -run '^TestReusableWorkflowCallerContract$'
```

Consumer setup guidance must still require `/coverage/` in `.gitignore`,
`*.go text eol=lf` in `.gitattributes`, and a portable `core_ref` variable using
the exact released Core tag. In the `v0.1.2` procedure, that pin was updated to
`v0.1.2` only after publication and independent verification in the post-tag
step. Fixture validation is
necessary but does not replace the post-tag acceptance run.

## Candidate CI gate

After recording candidate-push approval, push the candidate commits together and
verify their titles are entirely lowercase UTF-8 and were made with existing
hooks enabled. This authorization does not authorize tagging. Before pushing,
confirm from the `core/` checkout root that the recorded candidate is `HEAD`, the
worktree is clean, `v0.1.2` is absent locally and remotely, and the canonical
remote `main` is the candidate:

```bash
CANDIDATE_CHECK="$(git rev-parse HEAD)" || exit 1
test "$CANDIDATE_CHECK" = "$CANDIDATE" || exit 1
STATUS="$(git status --porcelain)" || exit 1
test -z "$STATUS" || exit 1
LOCAL_V012="$(git tag --list v0.1.2)" || exit 1
test -z "$LOCAL_V012" || exit 1
REMOTE_V012="$(git ls-remote --tags origin refs/tags/v0.1.2)" || exit 1
test -z "$REMOTE_V012" || exit 1
REMOTE_MAIN="$(git ls-remote origin refs/heads/main)" || exit 1
test -n "$REMOTE_MAIN" || exit 1
test "${REMOTE_MAIN%%[[:space:]]*}" = "$CANDIDATE" || exit 1
```

Every remote query captures output and checks the `git ls-remote` exit status
before testing emptiness or comparing values, so a network or authentication
failure fails closed instead of looking like an absent tag.

Do not push a dirty tree, a moving SHA, or an unrecorded candidate, and do not
tag under candidate-push approval.

The coverage result at the exact pushed candidate SHA must be exactly seven
successful jobs: six native targets plus `coverage-merge`:

- `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`,
  `windows/amd64`, `windows/arm64`
- `coverage-merge`

The separate `check-commits` workflow must also pass for that candidate commit.
The seven coverage jobs alone do not satisfy the release gate.

Select the coverage run by workflow, event, branch/ref, and commit, and verify
its `headSha` equals the candidate. Confirm `coverage-merge` still enforces the
six-platform matrix, the full 40-character `GITHUB_SHA`, CI provenance, a clean
checkout, module/Go-version agreement, canonical report bytes, the inventory
digest, source/decision/statement witness recomputation, and untaken
statement/decision rejection. Confirm native CI and the merge job asserted
`go env GOVERSION` equal to `go1.27.5`. Record exact run URLs and results for
all seven coverage jobs and the separate `check-commits` workflow. If the
candidate changes, repeat candidate preparation and this gate with a new
recorded SHA.

## Independent preflight before tagging

Use an existing independent consumer or a fresh disposable Core-owned module or
fixture outside the Core checkout; never copy Core, and never remove or overwrite
user artifacts or existing work. A Go alternate-modfile or test fixture is
acceptable when independent. Confirm `go env GOVERSION` reports `go1.27.5`.
For a fresh module, from an absent directory outside Core:

```bash
test ! -e "<new-preflight-dir>" || exit 1
mkdir "<new-preflight-dir>" || exit 1
cd "<new-preflight-dir>" || exit 1
GOWORK_VALUE="$(go env GOWORK)" || exit 1
case "$GOWORK_VALUE" in
  ""|off) ;;
  *) exit 1 ;;
esac
go mod init example.com/core-preflight || exit 1
go get "github.com/outelier/core@<exact-candidate-sha>" || exit 1
go list -m -json "github.com/outelier/core@<exact-candidate-sha>" || exit 1
go mod download -json "github.com/outelier/core@<exact-candidate-sha>" || exit 1
go mod verify || exit 1
```

After `cd` into the independent module, that single fail-closed check requires
`go env GOWORK` to succeed and return empty or `off` so an inherited workspace
cannot silently replace the module. Run the commands and the test below in that
checked shell or context; in a later separate shell, reapply the same fail-closed
check before them.

Confirm the manifest has no unintended `replace`. The explicit
`go list -m -json github.com/outelier/core@<exact-candidate-sha>` output resolves
the candidate pseudo-version with `Origin.Hash` equal to
`<exact-candidate-sha>`; a bare module query without `@version` omits
`Origin.Hash` and cannot prove identity. Read `Origin.Hash` from the explicit
list/download output, and the authenticated checksum (`Sum`) from the explicit
`go mod download -json github.com/outelier/core@<exact-candidate-sha>` output
verified through normal module resolution using the checksum database (do not
disable `GOSUMDB`). Write independently authored tests that compile and exercise
the exported Core APIs and validate an independently authored caller fixture,
then run `go test ./... -count=1 || exit 1` in the same checked shell or
context. Record the exact
candidate SHA, the resolved pseudo-version or version, module checksum, and
fixture provenance. This checks candidate usability without creating a tag.

## Pre-tag documentation readiness

Confirm the following maintainer pages are complete at the recorded candidate:

- `core/docs/coverage-and-ci.md`
- `core/docs/execution-and-git.md`
- `core/docs/releasing-core.md`

For the `v0.1.2` release, review the actual linked `documentation/` change
prepared by the release tasks, covering at least
`documentation/content/4.references/5.cli-contract.md` and the affected product
CLI pages. Confirm labels were appropriate to the pre-release state, links were
correct, and content was ready to publish, and record the reviewed documentation
revision or snapshot alongside the Core candidate and applicable site
verification.

For the `v0.1.2` release, a note or an unstarted handoff was not readiness: the
tag was blocked until both deliverables were ready, runnable examples and
consumer pins waited for independent post-tag verification, and the availability
announcement waited for authorized public documentation publication. Public
documentation publication remains a separate gate; the current documentation
update is an uncommitted working tree and is not published.

## Pre-tag checks and publication approval

After every gate above passes, recheck that:

- the recorded candidate SHA is still `HEAD` and matches the canonical remote
  `main`;
- the worktree is clean;
- the target tag `v0.1.2` is absent locally and remotely;
- existing module tags `v0.1.0` and `v0.1.1` are unchanged;
- the current peeled commit and unpeeled remote object ID of `v0` have been
  recorded.

These identity checks are read-only and run from the `core/` checkout root; do
not run any command that moves, recreates, deletes, or force-pushes `v0` or any
existing module tag. Fill the `RECORDED_*` values from previously recorded
release evidence before running:

```bash
RECORDED_V010_PEELED=<recorded-peeled-v0.1.0-commit-sha>
RECORDED_V010_OBJECT=<recorded-unpeeled-remote-v0.1.0-object-id>
RECORDED_V011_PEELED=<recorded-peeled-v0.1.1-commit-sha>
RECORDED_V011_OBJECT=<recorded-unpeeled-remote-v0.1.1-object-id>
RECORDED_V0_PEELED=<recorded-peeled-v0-commit-sha>
RECORDED_V0_OBJECT=<recorded-unpeeled-remote-v0-object-id>

CANDIDATE_CHECK="$(git rev-parse HEAD)" || exit 1
test "$CANDIDATE_CHECK" = "$CANDIDATE" || exit 1
STATUS="$(git status --porcelain)" || exit 1
test -z "$STATUS" || exit 1
LOCAL_V012="$(git tag --list v0.1.2)" || exit 1
test -z "$LOCAL_V012" || exit 1
# Local absence: the command must print nothing and fail.
git rev-parse -q --verify refs/tags/v0.1.2 && exit 1

REMOTE_MAIN="$(git ls-remote origin refs/heads/main)" || exit 1
test -n "$REMOTE_MAIN" || exit 1
test "${REMOTE_MAIN%%[[:space:]]*}" = "$CANDIDATE" || exit 1

REMOTE_V010_OBJECT="$(git ls-remote origin 'refs/tags/v0.1.0')" || exit 1
REMOTE_V010_PEELED="$(git ls-remote origin 'refs/tags/v0.1.0^{}')" || exit 1
REMOTE_V011_OBJECT="$(git ls-remote origin 'refs/tags/v0.1.1')" || exit 1
REMOTE_V011_PEELED="$(git ls-remote origin 'refs/tags/v0.1.1^{}')" || exit 1
REMOTE_V012_UNPEELED="$(git ls-remote origin 'refs/tags/v0.1.2')" || exit 1
REMOTE_V012="$(git ls-remote origin 'refs/tags/v0.1.2^{}')" || exit 1
REMOTE_V0_PEELED="$(git ls-remote origin 'refs/tags/v0^{}')" || exit 1
REMOTE_V0_OBJECT="$(git ls-remote origin 'refs/tags/v0')" || exit 1

test -n "$REMOTE_V010_OBJECT" && test -n "$REMOTE_V010_PEELED" || exit 1
test -n "$REMOTE_V011_OBJECT" && test -n "$REMOTE_V011_PEELED" || exit 1
test -z "$REMOTE_V012_UNPEELED" || exit 1
test -z "$REMOTE_V012" || exit 1
test -n "$REMOTE_V0_PEELED" && test -n "$REMOTE_V0_OBJECT" || exit 1
test "${REMOTE_V010_OBJECT%%[[:space:]]*}" = "$RECORDED_V010_OBJECT" || exit 1
test "${REMOTE_V010_PEELED%%[[:space:]]*}" = "$RECORDED_V010_PEELED" || exit 1
test "${REMOTE_V011_OBJECT%%[[:space:]]*}" = "$RECORDED_V011_OBJECT" || exit 1
test "${REMOTE_V011_PEELED%%[[:space:]]*}" = "$RECORDED_V011_PEELED" || exit 1
test "${REMOTE_V0_PEELED%%[[:space:]]*}" = "$RECORDED_V0_PEELED" || exit 1
test "${REMOTE_V0_OBJECT%%[[:space:]]*}" = "$RECORDED_V0_OBJECT" || exit 1
```

Every remote query captures output and checks its `git ls-remote` exit status
before testing emptiness or comparing values. Confirm the queries report no
unpeeled `refs/tags/v0.1.2` and no peeled `v0.1.2^{}`; querying both ensures an
existing lightweight tag cannot pass. Record both the peeled SHA and unpeeled
remote object ID for `v0.1.0` and `v0.1.1`, plus the peeled commit and unpeeled
remote object ID of `v0`; each value must equal the recorded value, and any
mismatch blocks release. Comparing both identities ensures a replaced tag object
at the same peeled commit cannot escape detection. These checks must not modify
any ref.

Record explicit publication approval (approver and time) for the recorded
candidate. Confirm every task in the release plan is complete and the evidence
records the seven coverage-job conclusions and URLs, the separate `check-commits`
result and URL, the full `scripts/check-commits-test` pass and test count, and the
branch-coverage evidence from an actually available documented method. If no
branch-coverage method is available, record that as an explicit release blocker;
publication approval cannot be granted and the tag and handoff remain blocked
until it is resolved. Also record the candidate SHA, independent preflight, and
pre-tag documentation readiness.

## Authorized publication

Only after publication approval, create the annotated exact module tag `v0.1.2`
on the recorded candidate and push it from the `core/` checkout root. Do not
move, delete, recreate, or force-push any existing module tag or the `v0` alias.
Do not create the tag while branch-coverage evidence is missing or unresolved:

```bash
CANDIDATE=<exact-40-character-commit-sha>
git tag -a v0.1.2 "$CANDIDATE" -m "core v0.1.2"
git push origin refs/tags/v0.1.2
```

Go module tags are immutable. Never move or recreate an existing module tag to
change its content, and never treat a module proxy or cache retag as a
replacement for checksum verification. If a defect is found after publication,
publish a new module version instead of retagging. The `v0` alias stays
unchanged and strictly read-only; this procedure contains no command to move it.

## Post-tag verification and handoff

After pushing, independently resolve the published module and the existing
workflow reference from outside the Core checkout, using an existing independent
consumer or the fresh-module sequence above adapted to `v0.1.2`. Confirm
`go env GOVERSION` reports `go1.27.5`. For an existing independent consumer
module, `cd` into it and reapply this same fail-closed check before the module
commands; the existing-consumer path must not skip it, and the adapted
fresh-module sequence above performs it after `cd`:

```sh
GOWORK_VALUE="$(go env GOWORK)" || exit 1
case "$GOWORK_VALUE" in
  ""|off) ;;
  *) exit 1 ;;
esac
```

Run the module-resolution and verification commands in that checked shell or
context; in a later separate shell, reapply the same fail-closed check before
continuing:

```bash
go env GOVERSION
go list -m -json github.com/outelier/core@v0.1.2 || exit 1
go mod download -json github.com/outelier/core@v0.1.2 || exit 1

# In an independent consumer module or Core-owned fixture that requires v0.1.2:
go mod verify || exit 1

REMOTE_V010_OBJECT="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0.1.0')" || exit 1
REMOTE_V010_PEELED="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0.1.0^{}')" || exit 1
REMOTE_V011_OBJECT="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0.1.1')" || exit 1
REMOTE_V011_PEELED="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0.1.1^{}')" || exit 1
REMOTE_V012="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0.1.2^{}')" || exit 1
REMOTE_V0_PEELED="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0^{}')" || exit 1
REMOTE_V0_OBJECT="$(git ls-remote https://github.com/outelier/core 'refs/tags/v0')" || exit 1

test -n "$REMOTE_V010_OBJECT" && test -n "$REMOTE_V010_PEELED" || exit 1
test -n "$REMOTE_V011_OBJECT" && test -n "$REMOTE_V011_PEELED" || exit 1
test -n "$REMOTE_V012" || exit 1
test -n "$REMOTE_V0_PEELED" && test -n "$REMOTE_V0_OBJECT" || exit 1

test "${REMOTE_V010_OBJECT%%[[:space:]]*}" = "$RECORDED_V010_OBJECT" || exit 1
test "${REMOTE_V010_PEELED%%[[:space:]]*}" = "$RECORDED_V010_PEELED" || exit 1
test "${REMOTE_V011_OBJECT%%[[:space:]]*}" = "$RECORDED_V011_OBJECT" || exit 1
test "${REMOTE_V011_PEELED%%[[:space:]]*}" = "$RECORDED_V011_PEELED" || exit 1
test "${REMOTE_V012%%[[:space:]]*}" = "$CANDIDATE" || exit 1
test "${REMOTE_V0_PEELED%%[[:space:]]*}" = "$RECORDED_V0_PEELED" || exit 1
test "${REMOTE_V0_OBJECT%%[[:space:]]*}" = "$RECORDED_V0_OBJECT" || exit 1
```

For a Core-owned fixture, repeat the fail-closed fresh-module sequence using
`@v0.1.2`, and confirm the explicit `go list -m -json
"github.com/outelier/core@v0.1.2"` output (or explicit `go mod download -json
"github.com/outelier/core@v0.1.2"`) reports the exact `v0.1.2` version with
`Origin.Hash` equal to the recorded candidate commit and the matching
authenticated checksum. Carry forward
the `RECORDED_*` values captured before tagging. Every remote query captures
output and checks its `git ls-remote` exit status before testing emptiness or
comparing values, so network or authentication errors fail closed.
Record the authenticated module checksum and each resolved ref. Compare the
peeled `v0.1.2` tag (`v0.1.2^{}`) and the independently resolved module against
the recorded candidate commit: both must identify that commit. Compare both the
unpeeled object ID and the peeled SHA of `v0.1.0` and `v0.1.1`, and the unpeeled
object ID and peeled SHA of `v0`, against their pre-tag recorded values: all must
match exactly. Record every comparison; any mismatch stops the handoff.

Use an acceptance workflow fixture already authorized for this release, or
obtain separate explicit authorization before creating, pushing, or dispatching
one; publication approval does not authorize those external actions. Both
acceptance options must be an authorized real workflow run: a Core-owned
acceptance run or an independent consumer fixture (including a Core-owned
independent acceptance fixture) using the final `@v0` workflow and
`core-ref: v0.1.2`, and whose collect and merge succeed. An authorized Core
release verifier with read access to Actions metadata records the run URL,
attempt, and the run's `referenced_workflows[]` entry (path, ref, and sha).
`git ls-remote` alone does not establish which workflow revision the run used.
Require the `outelier/core/.github/workflows/reusable-go-ci.yml@v0` path and
`refs/tags/v0` ref, and compare the reported `sha` with the unpeeled `v0` tag
object ID recorded before tagging. Using read-only Git object inspection,
confirm that object is an annotated tag whose target is the recorded peeled
`v0` commit, and confirm the pre-tag and post-tag tag object ID and peeled
commit are both unchanged. Do not treat these observations as a universal
GitHub API invariant for annotated tags. Any missing or wrong path, ref, tag
type, target, or identity stops the handoff; do not write or substitute the
workflow ref.

To verify the recorded unpeeled `v0` tag object against the recorded peeled
commit (read-only, failing closed on missing objects or any mismatch):

```sh
test -n "$RECORDED_V0_OBJECT" && test -n "$RECORDED_V0_PEELED" || exit 1
git cat-file -e "$RECORDED_V0_OBJECT" || exit 1
test "$(git cat-file -t "$RECORDED_V0_OBJECT")" = "tag" || exit 1
TAG_TARGET="$(git cat-file -p "$RECORDED_V0_OBJECT" | awk '$1 == "object" { print $2; exit }')" || exit 1
test "$TAG_TARGET" = "$RECORDED_V0_PEELED" || exit 1
git cat-file -e "${RECORDED_V0_PEELED}^{commit}" || exit 1
test "$(git rev-parse "${RECORDED_V0_OBJECT}^{commit}")" = "$RECORDED_V0_PEELED" || exit 1
```

For the consumer or Core-owned acceptance fixture used for acceptance, the
effective `github.com/outelier/core` module must be `v0.1.2` with the authenticated
checksum and no unintended `replace`, its CI pin `core-ref: v0.1.2`, and its
local coverage recipe default `v0.1.2` with the `CORE_COVERGATE_REF` override
verified. A recorded override check such as `just --evaluate` only shows the
variable resolved; it is not execution of an alternate collector, and alternate
collector execution is claimed only where actually performed. This distinction
does not weaken future verifier requirements. Never require modifying another
product for acceptance. A Core-owned acceptance fixture may define its own CI
pin, local coverage default, and override; the release verifier checks and
records the actual effective values and behavior. Record the acceptance
consumer/fixture verification and stop the handoff on any mismatch. Block
handoff if the final `@v0`/`core-ref: v0.1.2` pairing is unverified or if
branch-coverage evidence remains missing or unresolved. If any post-tag
verification, identity comparison, consumer/fixture check, or the acceptance run
fails or mismatches, stop the handoff and report the failure; do not move,
delete, or recreate the tag.

## Release evidence

Record:

- the exact tag `v0.1.2`;
- the exact Core commit and candidate SHA;
- the seven coverage-job conclusions and run URLs, and the separate
  `check-commits` result and run URL;
- the `scripts/check-commits-test` result and full test count, plus the
  branch-coverage evidence from an actually available documented method; missing
  or unresolved branch-coverage evidence is an explicit blocker that prevents
  tagging and handoff;
- the independent preflight result, resolved pseudo-version or version and module
  checksum, and fixture provenance;
- the authenticated module checksum;
- each post-push resolved ref, the acceptance run URL and attempt, the run's
  `referenced_workflows[]` path, ref, and `sha`, and the recorded unpeeled tag
  object and peeled `v0` revision;
- the recorded identity comparisons: the peeled `v0.1.2` tag and the independently
  resolved module both identify the recorded candidate commit; both the unpeeled
  object ID and peeled SHA of `v0.1.0` and `v0.1.1`, and both the unpeeled object
  ID and peeled SHA of `v0`, match their pre-tag recorded values; the acceptance
  run's reported `referenced_workflows[].sha` matches the recorded unpeeled `v0`
  tag object, and read-only Git object inspection confirms that object is an
  annotated tag targeting the recorded peeled `v0` commit, with both unchanged;
  and the acceptance consumer or Core-owned acceptance fixture has no
  unintended `replace`, with the actual effective `core-ref: v0.1.2` CI pin,
  local coverage default `v0.1.2`, and `CORE_COVERGATE_REF` override checked and
  recorded by the release verifier;
- before/after proof that both the peeled SHA and unpeeled object ID of the
  existing `v0` ref stayed unchanged;
- the linked, reviewed public `documentation/` change and confirmation that
  neither product's implementation was modified by the Core release plan.

Keep the historical evidence for `v0.1.0` and `v0.1.1` separate from the `v0.1.2`
evidence. Record the optional policy contract (`UsagePolicy`, `JSONStreamPolicy`,
`JSONErrorPolicy`), the collector's frozen subprocess environment contract, the
configurable covergate timeout contract (`DefaultTimeout`, `Options.Timeout`,
`--timeout`), and the linked public documentation change. For the `v0.1.2` release, after
publication and independent verification, Core maintainer release evidence and
affected public availability and pin guidance were updated directly in
`documentation/` as an uncommitted working-tree change. Actual product module
pin updates still belong to the product plans. This procedure does not deploy
the user documentation site, and the availability announcement remains blocked
until the separate public documentation change is published and independent
verification succeeds.
