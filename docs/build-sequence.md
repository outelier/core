# Build sequence

## Order

Development proceeds in dependency order. Update the public docs when user-facing behavior changes:

1. **`outelier/core` and `outelier/documentation`** — Establish shared libraries (unified config resolver; CLI, logging, and exec primitives), reusable CI with 100% coverage enforcement, `justfile` templates, and the Docus documentation hub.
2. **`outelier/outgit`** — Implement hook management and transactional `check-staged`; dogfood it immediately across all Outelier repositories.
3. **`outelier/outrelease`** — Implement SemVer inference, changelog generation, root-configured release transactions, and resumption.
4. **`outelier/outpack`** — Implement matrix build orchestration, deterministic packaging, checksums, and manifests.
5. **`outelier/outpublish`** — Implement verified artifact ingestion, DAG target orchestration, and resumable publication.

## Documentation stays in lockstep

This is an implementation order, not a runtime dependency between products.
Keep Outelier’s own development notes in this directory. The Docus site
contains only user-facing guides and reference pages.

See [Coverage and CI](coverage-and-ci.md) and [Commit titles](commit-titles.md)
for the checks shared across repositories.
