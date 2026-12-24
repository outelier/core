---
title: Execution and Git
description: The portable execution, Git discovery, path matching, batching, and process-safe lease primitives shared by Outelier tools.
---

## Direct process execution

`execx.Run` accepts an `execx.Command` whose `Argv` is passed directly to the
operating system. It never constructs a shell command line, so shell operators,
redirection, glob expansion, and pipelines are not interpreted.

```go
err := execx.Run(ctx, execx.Command{
	Argv: []string{"tool", "--input", "file name.txt"},
	Dir:  workdir,
	Env:  []string{"OUTELIER_MODE=check"},
}, execx.Streams{
	In:  input,
	Out: output,
	Err: diagnostics,
})
```

`Dir` defaults to the process working directory when empty. A nil `In` is empty
stdin. Nil `Out` and `Err` discard the corresponding stream. Standard output and
standard error remain separate; a caller that needs both must provide both
writers explicitly.

`Env` overlays `os.Environ()` by key. On Windows, keys are compared
case-insensitively, so an override of `PATH` replaces inherited `Path` rather
than creating a second effective entry. `UnsetEnv` removes named inherited keys
before `Env` overrides are applied; key matching follows the same platform rules.
Invalid removal names and malformed overrides return `execx.ErrInvalidEnv`.

## Errors and cancellation

A non-zero child exit is returned as `*execx.ExitError`. Its `Code` is the
process exit code and `Stderr` is captured and trimmed. Use `errors.As` rather
than matching a formatted error string:

```go
var exitErr *execx.ExitError
if errors.As(err, &exitErr) {
	fmt.Println(exitErr.Code, exitErr.Stderr)
}
```

If the context is canceled, the returned error matches `ctx.Err()`, even when
the process also reports that it was killed. This lets callers distinguish
context cancellation from a child failure while still inspecting the captured
stderr for an ordinary non-zero exit.

## Command-line budgets

`execx.Batch(argv, placeholder, values, budget)` replaces one whole argv element
with each value and returns argv batches that fit the supplied budget. The
placeholder is an entire element such as `"{path}"`; it is not substituted
inside another argument. Values are never shell-quoted because the resulting
argv is still passed directly to a process.

The budget is the available platform command-line budget after environment
accounting. POSIX accounting uses bytes. Windows accounting uses UTF-16 units
with Windows quoting rules. A value that cannot fit by itself is rejected rather
than split:

```go
batches, err := execx.Batch(
	[]string{"tool", "upload", "--path", "{path}"},
	"{path}",
	[]string{"a.txt", "b.txt", "c.txt"},
	128,
)
```

## Git discovery and invocation

`gitx.Discover` runs Git's absolute-path queries and returns:

```go
type Repository struct {
	Root      string
	GitDir    string
	IndexPath string
}
```

All three returned paths are absolute. `IndexPath` is the effective index under
the discovery invocation environment; it is not necessarily the real index. An
unset or empty `GIT_INDEX_FILE` selects Git's default index. A nonempty relative
value is resolved against the worktree root, and its lexical path is preserved
without resolving symlinks. This also works for linked worktrees, where the
effective Git directory and index can be outside the worktree root.

```go
repository, err := gitx.Discover(ctx, cwd)
if err != nil {
	if errors.Is(err, gitx.ErrNotRepository) {
		// cwd is not inside a Git repository.
	}
	return err
}

stdout, err := repository.Run(ctx, "status", "--short")
```

`Discover` rejects an empty cwd with `gitx.ErrEmptyCWD` and returns the context
error if discovery is canceled. An empty command argument list returns
`gitx.ErrEmptyGitArgv`. `Repository.Run` invokes
`git --no-optional-locks -C <Root> <argv...>` directly through `execx`,
overriding `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, and
`GIT_TERMINAL_PROMPT=0`. It preserves `GIT_COMMON_DIR` and
`GIT_OBJECT_DIRECTORY` when they were set during discovery and ignores later
changes to those two variables. Other inherited variables, including Git
configuration and alternate-object-directory variables, remain available. It
returns stdout and preserves an `*execx.ExitError` on failure.

## Slash-relative path matching

`pathmatch.Match` matches slash-relative paths and supports `**` plus brace
alternation. The required patterns below match a root Go file and a TypeScript
file below `web`:

```go
rootGo, err := pathmatch.Match("**/*.go", "main.go")
webScript, err := pathmatch.Match("web/**/*.{js,ts,tsx}", "web/a.ts")
```

Brace alternatives stay within one slash-separated segment. Alternatives that
contain `/` and malformed patterns return an error. Callers should normalize
paths to slash-relative form before matching.

## Nonblocking lock leases

`lockx.Acquire(path, command)` obtains an OS-backed, nonblocking exclusive
advisory lease and returns an `io.Closer`. `command` is a validated, bounded,
non-secret diagnostic label written with the holder's bounded JSON metadata
(`pid`, `command`, `started_at`, `hostname`) to the lock file. Contention
returns a `*lockx.HeldError` wrapping `lockx.ErrHeld`; check it with
`errors.Is(err, lockx.ErrHeld)`. When valid holder metadata is available,
`HeldError.Owner` exposes `PID`, `Command`, `StartedAt`, and `Hostname` (`pid`,
`command`, `started_at`, `hostname` in JSON); `Owner` is `nil` otherwise, and
these fields are diagnostic only and never authorize access or ownership
decisions. The empty path, a directory, a nonregular target, and a
final-component symlink are rejected. The final symlink is never followed.

Closing the returned closer clears the owner metadata to an exact empty
metadata region (zero bytes) while the lease is still held, then releases the
descriptor. Writing new metadata clears prior bytes before writing the new
record. `Close` releases the kernel lease but does not unlink the lock path;
the regular lock-file inode remains. `Close` always attempts descriptor release
even when clearing fails: it returns the clearing error when closing succeeds,
returns both errors joined when both clearing and closing fail, and does not
promise descriptor release when closing itself fails. A failed `Close` does not
promise that metadata is empty.

Metadata is diagnostic only and never authorizes access or ownership decisions;
a valid record is not proof that the recorded process still holds the lease.
If the process dies or an I/O failure occurs, the kernel releases the held
descriptor, but old metadata bytes may remain and may not identify the current
holder, including between a new holder's acquisition and its metadata clear or
write. A metadata-write failure releases the lease and returns an error. Strict
no-stale reporting after an abrupt crash is not guaranteed by the single-file
advisory lock; if required, a spec-approved generation/epoch protocol is needed
instead of undocumented sidecar files. Use a stable path in a tool-owned
directory. A lease is on the opened file, not its name, so cooperating
processes must not unlink or replace the file. Products use `lockx` for their
own transactions; Git's `index.lock` remains owned by Git.

## Outflow path-limited handoff

A direct Run on Staged invocation can use the real per-worktree index or a
standalone alternate. Only the owned pre-commit wrapper may process Git's
verified temporary path-limited index. Its transaction records the original
and verified matched entries (mode and full OID) and the expected commit tree.
The parent-prepared index is conceptual: Outflow never locates or opens it.

Post-commit uses only the actual `GIT_INDEX_FILE` export, including for an
alternate index. It records that destination and the verified commit before
changing staging. It updates only entries still equal to the known original
entry and leaves entries already equal to the commit alone. Any other entry
retains the journal and leaves the destination untouched.

The compared write uses Git's `update-index -z --index-info`. Git attempts its
own lock before it reads the index and cannot publish if the lock attempt
failed. Outflow waits for the Trace2 index-read event before rechecking the
entries and supplying updates over stdin. The event is a read barrier, not
proof of lock ownership. No update is sent when the barrier or the comparison
fails; Git controls its lock throughout.

## Run on Staged recovery

`outflow run-on-staged recover` reuses the per-worktree journal. Dry run only locates and reads that
journal and its evidence; it never opens the lease. Live recovery holds the
lease, validates the recorded state, and rechecks the verified index digest and
matched worktree before a write. Index-backed recovery restores original matched
entries with the same Git-owned compared update, never by replacing the whole
index; it advances through `restoring` to `committed` before cleanup removes the
journal last. Aborted temporary-commit recovery restores only the worktree and
marks cleanup terminal without rewriting an index.

For an `awaiting-post-commit` journal, recovery verifies the recorded absolute
`PostCommitIndex` and exact `PostCommitHead` when both were recorded and finishes
that reconciliation. When neither was recorded, recovery treats the journal as a
possible abort and restores only the worktree, and only if the original HEAD,
branch, and merge metadata still match, Git's temporary index and its lock are
absent, the backup and original objects validate, and every matched worktree
path matches either the original or verified checkpoint. A partial recording, a
failed abort proof, or a successful commit with no recorded destination is a
refusal, not license to infer an index or replay the task. An interruption
between a mutation and its durable verification can require manual inspection;
the recorded intent alone is not proof of ownership.

```go
lease, err := lockx.Acquire(lockPath, "outflow run-on-staged")
if errors.Is(err, lockx.ErrHeld) {
	return err
}
if err != nil {
	return err
}
defer lease.Close()
```
