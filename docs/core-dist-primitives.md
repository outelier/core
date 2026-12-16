---
title: Core Distribution Primitives
description: The strict manifest, checksum, verification, and deterministic archive contract shared by Outelier tools.
---

## Scope

The `dist` package is stateless wire and archive plumbing. It owns the manifest,
checksum, verification, and archive rules used by Outelier. It does not resolve
versions, read configuration, invoke Git, or parse CLI arguments. The caller
supplies the release version.

## Public API

```go
package dist

import (
	"io"
	"io/fs"
)

type Artifact struct {
	Name   string  `json:"name"`
	Path   string  `json:"path"`
	Format string  `json:"format"`
	SHA256 string  `json:"sha256"`
	OS     *string `json:"os"`
	Arch   *string `json:"arch"`
	Size   int64   `json:"size"`
}

type Manifest struct {
	SchemaVersion int        `json:"schema_version"`
	Version       string     `json:"version"`
	Artifacts     []Artifact `json:"artifacts"`
}

type InputFile struct {
	Source string
	Name   string
	Mode   fs.FileMode
}

func WriteManifest(w io.Writer, m Manifest) error
func ReadManifest(r io.Reader) (Manifest, error)
func WriteChecksums(w io.Writer, artifacts []Artifact) error
func ReadChecksums(r io.Reader) (map[string]string, error)
func Verify(root, directory string, m Manifest) error
func SumFile(root, directory, path string) (size int64, sha256 string, err error)
func PackageTarGz(dst string, files []InputFile) error
func PackageZip(dst string, files []InputFile) error
func WalkTarGz(src io.Reader, visit func(name string, mode fs.FileMode, contents io.Reader) error) error
```

## Manifest contract

`artifacts.json` uses exactly these JSON keys: `schema_version`, `version`, and
`artifacts`, with artifact keys `name`, `path`, `format`, `sha256`, `os`, `arch`,
and `size`. The schema version is `1`. `version` is non-empty and comes from
the caller; `dist` never computes or resolves it.

`format` is one of `raw`, `tar.gz`, or `zip`. `os` and `arch` are a pair: both
are non-empty for a known platform, including platform-specific raw artifacts,
or both are `null` when the platform is unavailable or not applicable. A mixed
pair is invalid. `size` is the uncompressed file size in bytes, and `sha256` is
lowercase 64-character hexadecimal.

`name` is a unique portable basename. `path` is slash-separated, project-
relative, and must be exactly `<directory>/<name>`, for example
`dist/hello.txt`. Names are compared using canonical Unicode normalization and
Unicode simple case folding, so canonically equivalent composed and decomposed names collide.
Names may contain interior spaces and may begin with a dot, but may not be
empty, `/`, `\\`,
control characters, `.` or `..`, leading or trailing spaces, trailing dots,
Windows-reserved characters, or Windows device names. A name is at most 255 bytes and a path is at most 1024
bytes. The archive limits are 10,000 entries and 4 GiB aggregate uncompressed
content.

`WriteManifest` validates before writing anything, sorts artifacts by `Name` in
byte order, uses two-space JSON indentation, and emits exactly one trailing LF.
It never closes the supplied writer. It rejects unknown formats, invalid names,
paths, sizes, hashes, duplicate or case-fold-colliding names, and mixed platform
pairs.

`ReadManifest` uses the same validator after strict parsing. It rejects unknown
fields, duplicate JSON keys, trailing data, a schema other than `1`, an empty
version, invalid names or paths, invalid sizes or hashes, and mixed or empty
platform values. Read and write therefore agree on every enum, name, path, and
platform-pair rule.

## Checksums

`WriteChecksums` validates slash-relative paths and hashes before writing anything,
sorts by `Name`, and writes one record per line:

```text
<64 lowercase hex sha256><two spaces><name>\n
```

`ReadChecksums` accepts only that exact grammar. Names may contain nested,
portable slash-relative paths. Records must be sorted by name, unique, terminated
by LF, and use exactly two spaces. It rejects one space,
extra whitespace, uppercase or non-64-hex hashes, duplicate or case-fold-
colliding names, unsorted records, and a missing final LF.

For example, the canonical checksum line is:

```text
5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03  hello.txt
```

## Confined verification

`SumFile` and `Verify` use a confined resolver. `root` is the trust root and
`directory` is the allowed output directory. The directory must be non-empty,
relative, slash-separated, free of `..`, `.`, backslashes, volume names, and
symlinks, and must resolve to a real directory below `root`. Dot-prefixed
components such as `.outrelease` are allowed; `.` and `..` components are not.

Each artifact path must remain inside `root/directory`. Absolute paths,
traversal, `./`, backslashes, volume names, escaping symlinks, paths outside the
selected directory, symlinks, and non-regular files are rejected. Negative
sizes and values beyond the documented caps are rejected as well. `SumFile`
returns the exact size and lowercase SHA-256. `Verify` requires every artifact
path to equal `directory/Name`, then compares its regular-file size and digest,
reporting the first violating artifact.

The package does not define typed metadata or path sentinel errors. Consumers
map manifest or checksum parse errors to their metadata error and check path
confinement separately.

## Deterministic archives

`PackageTarGz` and `PackageZip` validate and sort `InputFile` entries by slash
`Name`. They reject duplicate or case-fold-colliding names, unsafe names,
missing or symlinked sources, and oversized inputs. Each package is written to a
temporary file in `dst`'s directory and renamed over `dst`; a failure leaves no
partial archive. Each source’s final component is opened without following a
symlink. The caller supplies trusted source directories and destination parent;
these APIs have no project-root argument. Use `SumFile` or `Verify` for confined
reads of project-relative artifacts.

Tar gzip archives use PAX headers, epoch modification time, uid and gid `0`,
empty uname and gname, and no extended attributes. Each entry uses the permission
bits supplied by `InputFile.Mode`; callers must supply the intended mode, including
`0000` when no permissions are desired. Gzip uses best compression, zero
modification time, `OS = 255`, and empty name and comment.

Zip archives use deflate, the timestamp `1980-01-01T00:00:00Z`, the supplied
permission bits, sorted entries, and no extra fields or comments. Repeating a package
operation with the same inputs produces identical bytes.

## Streaming tar.gz verification

`WalkTarGz` validates a single gzip-compressed tar stream without writing files.
It visits regular entries in archive order, providing each slash-relative name,
permission bits, and a reader valid only during that callback. It rejects unsafe
paths, nonregular entries, duplicate or case-fold-colliding names, and conflicts
between a file and another entry's parent directory. The writer uses the same
path-conflict rules.

The caller must bound compressed input separately, including gzip headers. The
reader enforces the archive entry and aggregate file-size limits, plus a
bounded decompressed-stream budget for headers, metadata, and padding. It drains
unread entry data, verifies the gzip checksum, accepts bounded zero padding, and
rejects nonzero trailing data or additional gzip members. Callbacks for earlier
entries can run before a later error is found: callers must use private staging,
verify the complete archive and their expected inventory, and only then publish.
The caller remains responsible for approving the archive digest and its contents.

## Canonical v1 fixture

The canonical fixture is `dist/testdata/v1/dist/hello.txt`, containing exactly
`hello\n` (6 bytes). Its SHA-256 is
`5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03`.

`dist/testdata/v1/dist/checksums.txt` contains exactly that lowercase hash,
two spaces, `hello.txt`, and LF. `dist/testdata/v1/dist/artifacts.json` is the
v1 manifest with `version: "1.2.0"` and one raw artifact:

```json
{
  "schema_version": 1,
  "version": "1.2.0",
  "artifacts": [
    {
      "name": "hello.txt",
      "path": "dist/hello.txt",
      "format": "raw",
      "sha256": "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
      "os": null,
      "arch": null,
      "size": 6
    }
  ]
}
```

Generate the manifest with `WriteManifest`; its byte order, two-space
indentation, and single LF are part of the fixture contract. The fixture must
round-trip through `ReadManifest`, `ReadChecksums`, and `Verify` without
modification.
