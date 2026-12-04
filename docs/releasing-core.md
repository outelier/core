---
title: Releasing Core
description: The conditional procedure for verifying and releasing the shared core module and reusable workflow.
---

## Scope

This is a release procedure, not a publishing command. Do not tag, push,
dispatch, or publish while following this page unless the release has been
explicitly approved and every gate below is satisfied. The procedure applies to
the single foundation release of `outelier/core` after F4 and F5 are complete.

The release candidate is one exact commit SHA. All evidence, including CI,
tags, module resolution, and workflow resolution, must identify that same SHA.
A failed check or an identity mismatch blocks release.

## Before release

Confirm that the F4 and F5 code and documentation changes are complete, reviewed,
and authorized. Confirm that the canonical remote is the approved
`github.com/outelier/core` repository. The release owns no version lookup: the
module version is selected explicitly as `v0.1.0`.

Use Go `1.27.4` in the release and independent-consumer examples:

```yaml
go-version: '1.27.4'
```

Do not infer a version from Git, configuration, or a checkout. Do not use a
moving branch, an unfiltered latest workflow run, or a mutable module reference
as release evidence.

## Candidate CI gate

After an authorized candidate commit exists, record its exact SHA as
`CANDIDATE`. Push and workflow dispatch are conditional release actions; this
page does not perform them. If authorized, dispatch CI with an explicit branch
or ref and verify that the selected run is a `workflow_dispatch` for that ref.

The run must be selected by both workflow and candidate commit, and its
`headSha` must equal `CANDIDATE`. Wait for the run to finish successfully. The
required result is exactly seven successful jobs: six native targets plus
`coverage-merge`.

A representative, conditional command sequence is:

```bash
cd core
CANDIDATE=$(git rev-parse HEAD)
BRANCH=$(git rev-parse --abbrev-ref HEAD)

# Only after explicit release approval:
git remote get-url origin
# abort unless this is the approved canonical github.com/outelier/core remote
git push origin HEAD
gh workflow run ci.yml --ref "$BRANCH"

# Select the dispatched run filtered to this workflow, event, branch, and commit.
RUN_ID=$(gh run list --workflow ci.yml --event workflow_dispatch \
  --branch "$BRANCH" --commit "$CANDIDATE" --limit 1 --json databaseId --jq '.[0].databaseId')
test -n "$RUN_ID" || exit 1
RUN_SHA=$(gh run view "$RUN_ID" --json headSha --jq .headSha)
test "$RUN_SHA" = "$CANDIDATE" || exit 1
gh run watch "$RUN_ID" --exit-status || exit 1
# Confirm seven successful jobs: six native targets plus coverage-merge.
gh run view "$RUN_ID" --json jobs --jq '[.jobs[] | select(.conclusion == "success")] | length'
```

Do not continue if the run is from a different event, ref, workflow, or SHA.
Do not continue with fewer than seven successful jobs, even if every native job
is green.

## Exact release refs

The approved release has two distinct refs with different roles:

| Ref | Role | Required value |
| --- | --- | --- |
| Go module tag | Immutable module version | `v0.1.0` |
| Reusable workflow alias | Initial major workflow alias | `v0` |
| Evidence for both | The verified object they resolve to | `CANDIDATE` |

Create the exact Go module tag `v0.1.0` and the initial workflow alias `v0`
only on the verified candidate SHA. `v0.1.0` is immutable and must not be
moved. `v0` may advance only in a later, explicitly approved compatible
workflow release; it is not a substitute for the exact module version.

The caller must use both pins for their separate purposes:

```yaml
uses: outelier/core/.github/workflows/reusable-go-ci.yml@v0
with:
  go-version: '1.27.4'
  core-ref: v0.1.0
permissions:
  contents: read
```

The `uses:` value is the workflow major alias. `core-ref` is the exact Go
module tag consumed by the workflow. Do not swap them, replace either with a
branch, or claim that the alias itself proves the module revision. Record the
resolved commit SHA as provenance evidence rather than putting a SHA in the
caller ref.

## Independent resolution gate

Resolve the module and workflow from an unrelated temporary directory, not from
local checkout refs. The module must report `v0.1.0`, `go mod verify` must pass,
and the independent caller fixture must accept the major workflow alias plus
separate exact `core-ref`.

```bash
CORE_DIR=$(pwd -P)
TMP_DIR=$(mktemp -d)

(
  cd "$TMP_DIR" &&
  go mod init consumer &&
  go get github.com/outelier/core@v0.1.0 &&
  go list -m -json github.com/outelier/core &&
  go mod verify
)

mkdir -p "$TMP_DIR/.github/workflows"
# Write the independent caller fixture at:
# $TMP_DIR/.github/workflows/ci.yml
# It must use reusable-go-ci.yml@v0, core-ref: v0.1.0,
# Go 1.27.4, no secrets, and permissions: contents: read.
CALLER_FIXTURE="$TMP_DIR/.github/workflows/ci.yml" \
  go -C "$CORE_DIR" test ./internal/covergate \
  -run TestReusableWorkflowCallerContract

git -C "$TMP_DIR" ls-remote \
  https://github.com/outelier/core \
  'refs/tags/v0^{}' 'refs/tags/v0.1.0^{}'
```

The independently resolved `v0.1.0` and `v0` must both peel to the verified
candidate SHA, and that revision must contain
`.github/workflows/reusable-go-ci.yml`. The validator must reject swapped
values. Independent resolution is a release gate, not an optional follow-up.
G1 may not start until both refs resolve independently.

## Conditional publication sequence

Only after the seven-job CI result and independent resolution have been
recorded may an explicitly authorized release operator create and push the two
refs atomically:

```bash
# Only after all gates above pass and release is explicitly authorized:
git tag -a v0.1.0 "$CANDIDATE" -m "core v0.1.0"
git tag -a v0 "$CANDIDATE" -m "Reusable workflow major v0"
git push --atomic origin refs/tags/v0.1.0 refs/tags/v0
```

These commands are shown to define the conditional procedure only. They are not
implied actions for documentation work. Do not create tags or push from this
task, and do not publish a release when writing or reviewing this page.

## Documentation verification

The documentation repository is verified separately after the code and release
procedure are complete:

```bash
pnpm check && pnpm build
```

The expected result is a passing Docus check and build. Code and documentation
commits are separate and require authorization; tagging and pushing are
separate authorized actions. Record the seven job conclusions, candidate SHA,
module resolution, workflow resolution, and documentation build result as
release evidence.
