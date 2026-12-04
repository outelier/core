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
than creating a second effective entry. An overlay cannot remove an inherited
key; callers that must unset one must construct an explicitly filtered full
`Cmd.Env` for that narrow operation. Malformed entries that do not have the form
`KEY=VALUE` return `execx.ErrInvalidEnv`.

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
the discovery invocation environment; it is not necessarily the real index. This
also works for linked worktrees, where the effective Git directory and index can
be outside the worktree root.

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

`Discover` rejects an empty cwd with `gitx.ErrEmptyCWD`, and an empty command
argument list returns `gitx.ErrEmptyGitArgv`. `Repository.Run` invokes
`git --no-optional-locks -C <Root> <argv...>` directly through `execx`, with the
repository's isolated `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, and
`GIT_TERMINAL_PROMPT=0` environment. It returns stdout and preserves an
`*execx.ExitError` on failure.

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

`lockx.Acquire` obtains an OS-backed, nonblocking exclusive advisory lease and
returns an `io.Closer`. A second holder receives `lockx.ErrHeld` immediately.
The empty path, a directory, a nonregular target, and a final-component symlink
are rejected. The final symlink is never followed.

Closing the returned closer releases the kernel lease but does not unlink the
lock path; the regular lock-file inode remains. If the process dies, the kernel
releases its held descriptor. Use a stable path in a tool-owned directory. A
lease is on the opened file, not its name, so cooperating processes must not
unlink or replace the file. Products use `lockx` for their own transactions;
Git's `index.lock` remains owned by Git.

```go
lease, err := lockx.Acquire(lockPath)
if errors.Is(err, lockx.ErrHeld) {
	return err
}
if err != nil {
	return err
}
defer lease.Close()
```
