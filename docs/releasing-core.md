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
go-version: "1.27.4"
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

Use both pins for their separate purposes. For the independent caller probe,
keep the fixture’s names and quoting as shown so the test can mutate it to
exercise invalid inputs:

```yaml
name: Consumer CI
on: [push, pull_request]
permissions:
  contents: read
jobs:
  quality:
    uses: outelier/core/.github/workflows/reusable-go-ci.yml@v0
    with:
      go-version: "1.27.4"
      core-ref: v0.1.0
```

The `uses:` value is the workflow major alias. `core-ref` is the exact Go
module tag consumed by the workflow. Do not swap them, replace either with a
branch, or claim that the alias itself proves the module revision. Record the
resolved commit SHA as provenance evidence rather than putting a SHA in the
caller ref.

## Independent preflight before tagging

From an unrelated temporary Go module, fetch Core by the candidate commit SHA,
verify its dependencies, and build against its exported packages. This checks
candidate usability without creating a tag. Separately validate a caller
fixture that uses `@v0` for the workflow and `v0.1.0` for `core-ref`; reject
swapped values. Check that neither release tag exists locally or on the
canonical remote. The caller fixture validates contract shape, not resolution
of unpublished refs.

## Authorized publication

After the candidate passes review, the seven hosted jobs, and preflight, an
explicitly authorized release operator can create and push the refs atomically.
Recheck that the worktree is clean, `HEAD` and the canonical remote’s `main`
still match `CANDIDATE`, and the tags are absent. Do not overwrite either ref.

```bash
git tag -a v0.1.0 "$CANDIDATE" -m "core v0.1.0"
git tag -a v0 "$CANDIDATE" -m "Reusable workflow major v0"
git push --atomic origin refs/tags/v0.1.0 refs/tags/v0
```

## Verify the published refs independently

After the tag push, resolve the exact Go module and workflow alias from an
unrelated temporary directory, not from local refs. The module must report
`v0.1.0`, `go mod verify` must pass, and both remote tags must resolve to the
verified candidate SHA.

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

## Release evidence

Record the seven job conclusions, candidate SHA, independent preflight, and
post-push module and workflow resolution. If either tag fails to resolve to
the verified SHA, stop downstream adoption and investigate; do not move the
exact module tag. This procedure does not deploy the user documentation site.
