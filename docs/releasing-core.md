---
title: Releasing Core
description: The conditional procedure for verifying and releasing the upcoming Core v0.1.1 module and reusable workflow refs.
---

## Scope

This is a release procedure, not a publishing command. Do not tag, push,
dispatch, or publish while following this page unless the release has been
explicitly approved and every gate below is satisfied. The procedure applies to
the upcoming Core `v0.1.1` release, which follows the already-published
`v0.1.0` release.

Current state:

- `v0.1.0` exists as an immutable Go module tag and must not be moved,
  recreated, or deleted.
- `v0` exists as a mutable reusable-workflow major alias. It does not have to
  move for `v0.1.1`. Advance it only with explicit approval and verified
  compatibility; otherwise record its existing peeled SHA and leave it
  unchanged.
- A `v0.1.1` candidate is not a release until the exact candidate commit has
  passed the six-platform native CI and all remaining release gates. Do not
  describe `v0.1.1` as released or treat historical `v0.1.0` evidence as
  evidence for a later candidate.
- Until `v0.1.1` is published and independently verified, public documentation
  may continue to describe Core as source-available. Do not update consumer
  pins or public availability guidance before release verification.
- The historical `v0.1.0` release evidence in
  [Coverage and CI](coverage-and-ci.md) remains historical evidence for
  `v0.1.0`; do not erase or rewrite it while preparing `v0.1.1`.

The release candidate is one exact commit SHA. CI, the `v0.1.1` tag, and
module resolution must identify that candidate. The existing `v0` workflow
alias must resolve to its recorded SHA unless an approved advancement moves it
to the candidate. Verify the module checksums independently. A failed check or
an identity mismatch blocks release.

## Before release

Confirm that the required `v0.1.1` code and documentation changes are complete,
reviewed, and authorized. Confirm that the canonical remote is the approved
`github.com/outelier/core` repository. The release owns no version lookup: the
module version is selected explicitly as `v0.1.1`.

Use Go `1.27.5` in the release and independent-consumer examples:

```yaml
go-version: "1.27.5"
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
is green. This gate is pending until the authorized candidate exists and the
hosted matrix runs.

## Release refs

The release has distinct refs with distinct roles:

| Ref | Existing state | Action for `v0.1.1` |
| --- | --- | --- |
| Go module tag `v0.1.1` | Must not exist before the gates pass | Create only on `CANDIDATE` after all gates; immutable thereafter |
| Go module tag `v0.1.0` | Exists; immutable historical release | Never move, delete, or recreate |
| Reusable workflow alias `v0` | Exists; mutable workflow major alias | Leave unchanged if compatible and not explicitly approved to advance; may advance to `CANDIDATE` only with explicit approval and verified compatibility |
| Evidence for every changed ref | The verified object it resolves to | `CANDIDATE` |

Create the exact Go module tag `v0.1.1` only on the verified candidate SHA.
`v0.1.1` is immutable and must not be moved after publication. `v0.1.0` must
remain at its existing release revision. `v0` is not a substitute for the exact
module version, and moving `v0` is not required for `v0.1.1` when the reusable
workflow is unchanged and already compatible.

Each Go module version is immutable. Never move or recreate an existing module
tag to change its content, and never treat a module proxy or cache retag as a
replacement for checksum verification. Checksums authenticate a module path and
version; serving different content under the same version produces an
authentication failure rather than replacing the recorded checksum. If a defect
is found after publication, publish a new module version instead of retagging.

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
      go-version: "1.27.5"
      core-ref: v0.1.1
```

The `uses:` value is the reusable workflow major alias. `core-ref` is the exact
Go module tag consumed by the workflow. Do not swap them, replace either with a
branch or SHA, or claim that the alias itself proves the module revision. Record
the resolved workflow commit SHA as provenance evidence rather than putting a
SHA in the caller ref. If `v0` is left unchanged, the caller still uses `@v0`;
if `v0` is advanced, it has the same caller shape.

The candidate’s caller-contract validator and tests must accept this exact
`v0.1.1` caller shape and reject swapped values, a SHA, branch, alias, or
inexact version in `core-ref`, and a SHA, branch, or non-major ref for the
workflow. The historical `v0.1.0` fixture is not evidence for `v0.1.1`.

Run the caller-contract test from `core` with `CALLER_FIXTURE` pointing at the
independent consumer file. The committed default fixture remains `v0.1.0`;
the test also exercises an in-memory `v0.1.1` fixture, and an explicitly
supplied `CALLER_FIXTURE` is asserted to be `core-ref: v0.1.1`:

```bash
CALLER_FIXTURE=<independent-consumer-caller-path> \
  go test ./internal/covergate -run '^TestReusableWorkflowCallerContract(V011)?$'
```

## Independent preflight before tagging

Use an existing independent consumer checkout or module outside the Core
checkout; do not copy the Core repository and do not create a temporary
workspace. Fetch Core by the candidate commit SHA, verify its dependencies, and
build against its exported packages. This checks candidate usability without
creating a tag. Record the resolved pseudo-version and `CANDIDATE` as
provenance.

Separately validate a caller fixture in that independent consumer location that
uses `@v0` for the workflow and `core-ref: v0.1.1`, rejecting swapped values.
Check that `v0.1.1` does not exist locally or on the canonical remote. Record
the current peeled SHAs of `v0.1.0` and `v0`, and the unpeeled remote object ID
of `refs/tags/v0`. `v0.1.0` must remain at its historical revision; `v0` must
remain at its recorded revision unless advancement to `CANDIDATE` is explicitly
approved. The unpeeled ID is the expected ref value for a force-with-lease.
The caller fixture validates contract shape, not resolution of unpublished refs.

## Authorized publication

After the candidate passes review, the seven hosted jobs, and preflight, an
explicitly authorized release operator can create and push `v0.1.1`. Recheck
that the worktree is clean, `HEAD` and the canonical remote’s `main` still
match `CANDIDATE`, `v0.1.1` is absent, `v0.1.0` is unchanged, and the current
peeled SHA of `v0` has been recorded. Do not overwrite `v0.1.0` or `v0.1.1`.

```bash
CANDIDATE=<exact-40-character-commit-sha>
git tag -a v0.1.1 "$CANDIDATE" -m "core v0.1.1"
git push origin refs/tags/v0.1.1
```

Only if explicitly approved and compatibility of the reusable workflow has
been verified, advance the existing mutable alias `v0` separately; otherwise
leave `v0` untouched:

```bash
PREVIOUS_V0_OBJECT=<recorded-unpeeled-remote-ref-object-id>
git tag -f -a v0 "$CANDIDATE" -m "Reusable workflow major v0"
git push "--force-with-lease=refs/tags/v0:$PREVIOUS_V0_OBJECT" origin refs/tags/v0
```

Never retag `v0.1.0`, and never force-push `v0.1.1`.

## Verify the published refs independently

After publication, resolve the exact Go module and the workflow alias from an
independent consumer checkout or module outside Core, using remote resolution
rather than local refs and without copying repositories or creating a temporary
workspace. The module must report `v0.1.1`, the authenticated checksum must
match the checksum database, and `v0.1.1` must peel to `CANDIDATE`. In an
independent consumer module that requires `v0.1.1`, `GOWORK=off go mod verify`
must pass.

```bash
CANDIDATE=<exact-40-character-commit-sha>

GOWORK=off go list -m -json github.com/outelier/core@v0.1.1
GOWORK=off go mod download -json github.com/outelier/core@v0.1.1

# Record Version, Sum, GoModSum, and the VCS origin from the output above.
# In an existing independent consumer module that requires v0.1.1:
GOWORK=off go mod verify

git ls-remote \
  https://github.com/outelier/core \
  'refs/tags/v0.1.0^{}' 'refs/tags/v0.1.1^{}' 'refs/tags/v0^{}'
```

The independently resolved `v0.1.1` must peel to the verified candidate SHA,
`v0.1.0` must still peel to its historical SHA, and the resolved revision must
contain `.github/workflows/reusable-go-ci.yml`. The `v0^{}` result must equal
either the recorded previous `v0` SHA (unchanged) or `CANDIDATE` (only if an
advance was explicitly approved); do not assume `v0` points to `CANDIDATE`.
Validate the independent caller fixture; the validator must reject swapped
values and non-exact refs. Record the actual reusable workflow resolution SHA
from the authorized caller run metadata (`referenced_workflows[].sha`) rather
than deriving it from local refs. Independent resolution is a release gate, not
an optional follow-up. Downstream product adoption must not start until the
module tag and the chosen workflow-alias state resolve independently.

## Release evidence

Record the seven job conclusions, `CANDIDATE`, independent preflight, the
authenticated module checksum, each post-push ref resolution, and whether `v0`
stayed at its recorded SHA or was explicitly advanced to `CANDIDATE`. If a
required ref fails to resolve to its expected SHA, stop downstream adoption and
investigate; do not move an exact module tag or claim that a proxy retag or
checksum replacement repairs it. Keep the historical `v0.1.0` evidence separate
from `v0.1.1` evidence. This procedure does not deploy the user documentation
site.
