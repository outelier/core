# Commit titles

All four repositories use the same four enforcement files. Their contents must
remain byte-identical, with one canonical validator and no per-repository fork:

- `.githooks/commit-msg` — minimal shim forwarding to the validator.
- `scripts/check-commits` — the canonical validator.
- `scripts/check-commits-test` — regression tests for the validator.
- `.github/workflows/check-commits.yml` — workflow and job both named `check-commits`.

The entire UTF-8 title must be lowercase, including the Conventional Commit
scope and any acronyms. The validator does not rewrite the message; its body and
trailers, including `BREAKING CHANGE:`, are untouched. A literal `#` title counts
as content in a stored or non-editor commit message; in editor mode, comments
removed by Git are ignored.

Run `git config --local core.hooksPath .githooks` only when there is no hook
configuration or active hook. Otherwise integrate the shim without replacing
active hooks. CI checks `base..head` for pull requests and `before..after` for
pushes to `main`; on a first push or when the previous tip is unavailable after
a history rewrite, it checks every commit reachable from `after`. The hosted
check blocks merges only when required in repository settings.
