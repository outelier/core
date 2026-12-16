package dist

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
)

var (
	errArchiveStreamTooLarge = errors.New("archive decompressed stream exceeds size limit")
	errArchiveTrailingData   = errors.New("archive has trailing data")
)

// maxConsecutiveEmptyReads matches bufio's no-progress bound.
const maxConsecutiveEmptyReads = 100

// maxArchiveStreamBytes bounds the complete decompressed tar stream, including
// PAX/GNU metadata, headers, padding, and end-of-archive blocks. The
// per-entry allowance covers writer-generated PAX metadata and padding for
// every allowed entry without rejecting archives within the package limits.
const maxArchiveStreamBytes int64 = maxArchiveBytes + maxArchiveEntries*4096

// WalkTarGz validates and streams regular-file entries from a single-member
// gzip-compressed tar archive to visit without writing to the filesystem.
// Entries are visited in archive order with a validated slash path and
// permission bits. Unsafe paths, file-versus-directory ancestor conflicts,
// duplicate or Unicode case-fold-colliding names, nonregular entries, more
// than maxArchiveEntries entries, and more than maxArchiveBytes of
// regular-file contents are rejected.
//
// The caller must bound compressed input separately; gzip headers and compressed
// input are not limited here. The complete decompressed tar stream, including
// PAX/GNU metadata, headers, padding, and end-of-archive blocks, is bounded by
// maxArchiveStreamBytes.
// Bounded all-zero tar padding after the end-of-archive marker is accepted.
// Additional gzip members, compressed trailing data, and nonzero decompressed
// trailing bytes are rejected; the gzip CRC is verified before success.
//
// The contents reader is a limited wrapper valid only while visit runs. After
// visit returns, WalkTarGz drains any unread entry bytes. Because entries are
// streamed, visit may run for earlier entries before a later invalid or
// conflicting entry is discovered; callers must stage privately and verify the
// complete archive before publication. Errors from visit and the underlying
// reader are returned unchanged.
func WalkTarGz(src io.Reader, visit func(name string, mode fs.FileMode, contents io.Reader) error) error {
	return walkTarGz(src, visit, maxArchiveStreamBytes)
}

func walkTarGz(src io.Reader, visit func(name string, mode fs.FileMode, contents io.Reader) error, budget int64) error {
	source := bufio.NewReader(src)
	gz, err := gzip.NewReader(source)
	if err != nil {
		return err
	}
	defer gz.Close()
	gz.Multistream(false)

	bounded := &boundedStreamReader{r: gz, remaining: budget}
	tracked := &eofTrackingReader{r: bounded}
	tr := tar.NewReader(tracked)
	var paths archivePathSet
	entries := 0
	var total int64
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxArchiveEntries {
			return fmt.Errorf("archive has too many entries")
		}
		if err := validateSlashPath(header.Name); err != nil {
			return err
		}
		if err := paths.add(header.Name); err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			return fmt.Errorf("archive entry %q is not a regular file", header.Name)
		}
		if header.Size > maxArchiveBytes-total {
			return fmt.Errorf("archive is too large")
		}
		total += header.Size
		contents := &entryReader{r: tr, active: true}
		visitErr := visit(header.Name, fs.FileMode(header.Mode).Perm(), contents)
		contents.active = false
		if visitErr != nil {
			return visitErr
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return err
		}
	}
	if tracked.emptyEOF {
		return io.ErrUnexpectedEOF
	}
	var padding [512]byte
	for {
		n, err := bounded.Read(padding[:])
		for _, b := range padding[:n] {
			if b != 0 {
				return errArchiveTrailingData
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if _, err := source.ReadByte(); err == nil {
		return errArchiveTrailingData
	} else if err != io.EOF {
		return err
	}
	return nil
}

type entryReader struct {
	r      io.Reader
	active bool
}

func (r *entryReader) Read(p []byte) (int, error) {
	if !r.active {
		return 0, fs.ErrClosed
	}
	return r.r.Read(p)
}

type boundedStreamReader struct {
	r         io.Reader
	remaining int64
}

func (r *boundedStreamReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for emptyReads := 0; ; {
		if r.remaining == 0 {
			var probe [1]byte
			n, err := r.r.Read(probe[:])
			if n > 0 {
				return 0, errArchiveStreamTooLarge
			}
			if err != nil {
				return 0, err
			}
		} else {
			if int64(len(p)) > r.remaining {
				p = p[:r.remaining]
			}
			n, err := r.r.Read(p)
			r.remaining -= int64(n)
			if n > 0 || err != nil {
				return n, err
			}
		}
		emptyReads++
		if emptyReads >= maxConsecutiveEmptyReads {
			return 0, io.ErrNoProgress
		}
	}
}

type eofTrackingReader struct {
	r        io.Reader
	emptyEOF bool
}

func (r *eofTrackingReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n == 0 && err == io.EOF {
		r.emptyEOF = true
	}
	return n, err
}
