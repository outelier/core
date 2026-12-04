package dist

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

var newArchiveGzipWriter = func(out io.Writer) (*gzip.Writer, error) {
	return gzip.NewWriterLevel(out, gzip.BestCompression)
}

var copyArchiveData = io.Copy

var createArchiveZipHeader = func(zw *zip.Writer, header *zip.FileHeader) (io.Writer, error) {
	return zw.CreateHeader(header)
}

var statArchiveSource = func(file *os.File) (fs.FileInfo, error) {
	return file.Stat()
}

func PackageTarGz(dst string, files []InputFile) error {
	entries, err := prepareArchiveFiles(files)
	if err != nil {
		return err
	}
	return writeArchiveAtomically(dst, func(out *os.File) error {
		gz, err := newArchiveGzipWriter(out)
		if err != nil {
			return err
		}
		gz.Header = gzip.Header{OS: 255}
		tr := tar.NewWriter(gz)
		writeErr := writeTarEntries(tr, entries)
		closeTarErr := tr.Close()
		closeGzipErr := gz.Close()
		return errors.Join(writeErr, closeTarErr, closeGzipErr)
	})
}

func PackageZip(dst string, files []InputFile) error {
	entries, err := prepareArchiveFiles(files)
	if err != nil {
		return err
	}
	return writeArchiveAtomically(dst, func(out *os.File) error {
		zw := zip.NewWriter(out)
		for _, entry := range entries {
			if err := writeZipEntry(zw, entry); err != nil {
				return errors.Join(err, zw.Close())
			}
		}
		return zw.Close()
	})
}

type archiveEntry struct {
	InputFile
	info fs.FileInfo
	size int64
}

func prepareArchiveFiles(files []InputFile) ([]archiveEntry, error) {
	if len(files) > maxArchiveEntries {
		return nil, fmt.Errorf("archive has too many entries")
	}
	entries := make([]archiveEntry, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	var total int64
	for _, file := range files {
		if err := validateSlashPath(file.Name); err != nil {
			return nil, err
		}
		key := foldName(file.Name)
		if _, ok := seen[key]; ok {
			return nil, fmt.Errorf("duplicate archive name %q", file.Name)
		}
		seen[key] = struct{}{}

		info, err := archiveSourceInfo(file.Source)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("archive source %q is not a regular file", file.Source)
		}
		if info.Size() > maxArchiveBytes-total {
			return nil, fmt.Errorf("archive is too large")
		}
		total += info.Size()
		entries = append(entries, archiveEntry{InputFile: file, info: info, size: info.Size()})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

func archiveSourceInfo(source string) (fs.FileInfo, error) {
	root, err := os.OpenRoot(filepath.Dir(source))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// Root.Lstat captures the file identity on Windows. os.Lstat can defer
	// looking up the file ID until SameFile, after a replacement has happened.
	return root.Lstat(filepath.Base(source))
}

func writeArchiveAtomically(dst string, write func(*os.File) error) (err error) {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".archive-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(tmpName))
		}
	}()
	writeErr := write(tmp)
	closeErr := tmp.Close()
	if stageErr := errors.Join(writeErr, closeErr); stageErr != nil {
		return stageErr
	}
	if err = os.Rename(tmpName, dst); err != nil {
		return err
	}
	return nil
}

func writeTarEntries(tw *tar.Writer, entries []archiveEntry) error {
	for _, entry := range entries {
		mode := int64(0o644)
		if entry.Mode&0111 != 0 {
			mode = 0o755
		}
		header := &tar.Header{
			Name:       entry.Name,
			Mode:       mode,
			Size:       entry.size,
			ModTime:    time.Unix(0, 0).UTC(),
			AccessTime: time.Time{},
			ChangeTime: time.Time{},
			Typeflag:   tar.TypeReg,
			Uid:        0,
			Gid:        0,
			Uname:      "",
			Gname:      "",
			Format:     tar.FormatPAX,
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if err := copyArchiveSource(tw, entry); err != nil {
			return err
		}
	}
	return nil
}

func writeZipEntry(zw *zip.Writer, entry archiveEntry) error {
	mode := fs.FileMode(0o644)
	if entry.Mode&0111 != 0 {
		mode = 0o755
	}
	header := &zip.FileHeader{Name: entry.Name, Method: zip.Deflate}
	// A nonzero Modified adds an extended timestamp field to the header.
	header.ModifiedDate = (1 << 5) | 1 //nolint:staticcheck // Keep only the required DOS epoch.
	header.SetMode(mode)
	writer, err := createArchiveZipHeader(zw, header)
	if err != nil {
		return err
	}
	if err := copyArchiveSource(writer, entry); err != nil {
		return err
	}
	return nil
}

func copyArchiveSource(dst io.Writer, entry archiveEntry) error {
	return copyArchiveSourceWithLstat(dst, entry, archiveSourceInfo)
}

func copyArchiveSourceWithLstat(dst io.Writer, entry archiveEntry, lstat func(string) (fs.FileInfo, error)) (err error) {
	file, err := os.OpenFile(entry.Source, archiveSourceFlags, 0)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()
	openedInfo, err := statArchiveSource(file)
	if err != nil {
		return err
	}
	if !os.SameFile(entry.info, openedInfo) {
		return fmt.Errorf("archive source %q changed before reading", entry.Source)
	}
	if openedInfo.Size() != entry.size {
		return fmt.Errorf("archive source %q changed size before reading", entry.Source)
	}
	written, err := copyArchiveData(dst, io.LimitReader(file, entry.size))
	if err != nil {
		return err
	}
	if written != entry.size {
		return fmt.Errorf("archive source %q changed size while reading", entry.Source)
	}
	info, err := statArchiveSource(file)
	if err != nil {
		return err
	}
	if info.Size() != entry.size {
		return fmt.Errorf("archive source %q changed size while reading", entry.Source)
	}
	pathInfo, err := lstat(entry.Source)
	if err != nil {
		return err
	}
	if !os.SameFile(entry.info, pathInfo) {
		return fmt.Errorf("archive source %q changed while reading", entry.Source)
	}
	return nil
}
