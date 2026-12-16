# Build sequence

## Order

Development proceeds in dependency order. Update the public docs when user-facing behavior changes:

1. **`outelier/core` and `outelier/documentation`** — Establish shared libraries (unified config resolver; CLI, logging, and exec primitives), reusable CI with 100% coverage enforcement, `justfile` templates, and the Docus documentation hub.
2. **`outelier/outflow`** — Implement hook management and transactional `run-on-staged`, including verified recovery. Hook installation and execution remain opt-in.
3. **`outelier/outrelease`** — Implement SemVer inference and promotion, changelogs, release notes, source preparation, build orchestration, packaging, publication, and recovery.

## Documentation stays in lockstep

This is an implementation order, not a runtime dependency between products.
Keep Outelier’s own development notes in this directory. The canonical public
documentation URL is `https://outelier.dev`, served at the site root `/`. The public site has a separate section for each tool: `/outflow` and `/outrelease`. Outrelease owns build and publication, so its section covers versioning,
build, and publication workflows. Put product workflows, configuration, CLI reference, and troubleshooting in the owning section. Keep cross-product
onboarding in `/getting-started` and shared contracts in `/references`. Add
runnable examples only when the behavior and installation channel they require
are verified.
See the [product documentation design](product-documentation-design.md) for
page ownership rules.

See [Coverage and CI](coverage-and-ci.md) and [Commit titles](commit-titles.md)
for the checks shared across repositories.
