package dist

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPackageDeterministicTarGz(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "z.txt", "z")
	writeArchiveSource(t, root, "a.sh", "#!/bin/sh\n")
	one := filepath.Join(root, "one.tar.gz")
	two := filepath.Join(root, "two.tar.gz")
	files := []InputFile{
		{Source: filepath.Join(root, "z.txt"), Name: "z.txt", Mode: 0o644},
		{Source: filepath.Join(root, "a.sh"), Name: "a.sh", Mode: 0o755},
	}
	if err := PackageTarGz(one, files); err != nil {
		t.Fatal(err)
	}
	if err := PackageTarGz(two, files); err != nil {
		t.Fatal(err)
	}
	first := readArchiveBytes(t, one)
	second := readArchiveBytes(t, two)
	if !bytes.Equal(first, second) {
		t.Fatal("repeated tar.gz packaging differs")
	}

	gz, err := gzip.NewReader(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	if !gz.ModTime.IsZero() || gz.OS != 255 || gz.Name != "" || gz.Comment != "" {
		t.Fatalf("gzip header = %#v", gz.Header)
	}
	// Normal entries need no synthetic PAX records; validate the normalized
	// read-back header regardless of whether archive/tar selected USTAR or PAX.
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)

		if h.ModTime.Unix() != 0 {
			t.Fatalf("tar mtime = %v", h.ModTime)
		}
		if h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" {
			t.Fatalf("tar ownership = %#v", h)
		}
		wantMode := int64(0o644)
		if h.Name == "a.sh" {
			wantMode = 0o755
		}
		if h.Mode != wantMode || h.Typeflag != tar.TypeReg {
			t.Fatalf("tar mode/type for %q = %o/%d", h.Name, h.Mode, h.Typeflag)
		}
	}
	if want := []string{"a.sh", "z.txt"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("tar names = %#v, want %#v", names, want)
	}
}

func TestPackageDeterministicZip(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "z.txt", "z")
	writeArchiveSource(t, root, "a.sh", "#!/bin/sh\n")
	one := filepath.Join(root, "one.zip")
	two := filepath.Join(root, "two.zip")
	files := []InputFile{
		{Source: filepath.Join(root, "z.txt"), Name: "z.txt", Mode: 0o644},
		{Source: filepath.Join(root, "a.sh"), Name: "a.sh", Mode: 0o755},
	}
	if err := PackageZip(one, files); err != nil {
		t.Fatal(err)
	}
	if err := PackageZip(two, files); err != nil {
		t.Fatal(err)
	}
	first := readArchiveBytes(t, one)
	second := readArchiveBytes(t, two)
	if !bytes.Equal(first, second) {
		t.Fatal("repeated zip packaging differs")
	}
	zr, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Method != zip.Deflate || !f.Modified.Equal(time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)) || len(f.Extra) != 0 || f.Comment != "" {
			t.Fatalf("zip header for %q = method %d modified %v extra %x comment %q", f.Name, f.Method, f.Modified, f.Extra, f.Comment)
		}
		wantMode := fs.FileMode(0o644)
		if f.Name == "a.sh" {
			wantMode = 0o755
		}
		if got := f.Mode().Perm(); got != wantMode {
			t.Fatalf("zip mode for %q = %o, want %o", f.Name, got, wantMode)
		}
	}
	if want := []string{"a.sh", "z.txt"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("zip names = %#v, want %#v", names, want)
	}
}

func TestPackagePreservesFileModes(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name string
		mode fs.FileMode
	}{
		{"private.txt", 0o600},
		{"shared.txt", 0o644},
		{"owner-exec.sh", 0o700},
		{"exec.sh", 0o755},
	}
	files := make([]InputFile, 0, len(cases))
	for _, tc := range cases {
		writeArchiveSource(t, root, tc.name, tc.name)
		files = append(files, InputFile{Source: filepath.Join(root, tc.name), Name: tc.name, Mode: tc.mode})
	}

	tarPath := filepath.Join(root, "modes.tar.gz")
	if err := PackageTarGz(tarPath, files); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(readArchiveBytes(t, tarPath)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := gz.Close(); err != nil {
			t.Error(err)
		}
	}()
	tr := tar.NewReader(gz)
	tarModes := make(map[string]int64, len(cases))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			t.Fatalf("tar type for %q = %d, want regular", h.Name, h.Typeflag)
		}
		tarModes[h.Name] = h.Mode
	}

	zipPath := filepath.Join(root, "modes.zip")
	if err := PackageZip(zipPath, files); err != nil {
		t.Fatal(err)
	}
	zipBytes := readArchiveBytes(t, zipPath)
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	zipModes := make(map[string]fs.FileMode, len(cases))
	for _, f := range zr.File {
		if !f.Mode().IsRegular() {
			t.Fatalf("zip type for %q = %v, want regular", f.Name, f.Mode())
		}
		zipModes[f.Name] = f.Mode().Perm()
	}

	wantTar := make(map[string]int64, len(cases))
	wantZip := make(map[string]fs.FileMode, len(cases))
	for _, tc := range cases {
		wantTar[tc.name] = int64(tc.mode)
		wantZip[tc.name] = tc.mode
	}
	if !reflect.DeepEqual(tarModes, wantTar) {
		t.Fatalf("tar modes = %#v, want %#v", tarModes, wantTar)
	}
	if !reflect.DeepEqual(zipModes, wantZip) {
		t.Fatalf("zip modes = %#v, want %#v", zipModes, wantZip)
	}
}

func TestPackageRejectsUnsafeNamesAndCollisions(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	cases := []struct {
		name  string
		files []InputFile
	}{
		{"traversal", []InputFile{{Source: source, Name: "../x"}}},
		{"backslash", []InputFile{{Source: source, Name: `a\\b`}}},
		{"collision", []InputFile{{Source: source, Name: "A"}, {Source: source, Name: "a"}}},
		{"missing", []InputFile{{Source: filepath.Join(root, "missing"), Name: "x"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Mkdir(filepath.Join(root, tc.name), 0o755); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(root, tc.name, "out.tar.gz")
			if err := PackageTarGz(dst, tc.files); err == nil {
				t.Fatal("expected error")
			}
			if _, err := os.Stat(dst); !os.IsNotExist(err) {
				t.Fatalf("destination after failure: %v", err)
			}
		})
	}
	preserved := filepath.Join(root, "preserved.zip")
	if err := os.WriteFile(preserved, []byte("old archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := PackageZip(preserved, []InputFile{{Source: source, Name: "../x"}}); err == nil {
		t.Fatal("expected validation error")
	}
	if got, err := os.ReadFile(preserved); err != nil || string(got) != "old archive" {
		t.Fatalf("existing destination changed: %q, %v", got, err)
	}

	link := filepath.Join(root, "link")
	if err := os.Symlink(source, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := PackageZip(filepath.Join(root, "symlink.zip"), []InputFile{{Source: link, Name: "x"}}); err == nil {
		t.Fatal("expected symlink source error")
	}
}

func TestPackageRejectsAncestorConflicts(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "first", "first")
	writeArchiveSource(t, root, "second", "second")
	firstSource := filepath.Join(root, "first")
	secondSource := filepath.Join(root, "second")
	cases := []struct {
		name   string
		first  string
		second string
	}{
		{"file_then_descendant", "a", "a/b"},
		{"descendant_then_file", "a/b", "a"},
		{"file_then_folded_descendant", "a", "A/b"},
		{"descendant_then_folded_file", "a/b", "A"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := []InputFile{
				{Source: firstSource, Name: tc.first, Mode: 0o644},
				{Source: secondSource, Name: tc.second, Mode: 0o644},
			}
			writers := []struct {
				name  string
				write func(string, []InputFile) error
				dst   string
			}{
				{"tar.gz", PackageTarGz, filepath.Join(root, tc.name+".tar.gz")},
				{"zip", PackageZip, filepath.Join(root, tc.name+".zip")},
			}
			for _, writer := range writers {
				if err := writer.write(writer.dst, files); err == nil {
					t.Fatalf("Package%s accepted %q and %q", writer.name, tc.first, tc.second)
				}
				if _, err := os.Stat(writer.dst); !os.IsNotExist(err) {
					t.Fatalf("Package%s destination after failure: %v", writer.name, err)
				}
			}
		})
	}
}

func TestPackageRejectsUnicodeNormalizationCollisionsAndConflicts(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "source", "data")
	source := filepath.Join(root, "source")
	cases := []struct {
		name  string
		first string
		last  string
	}{
		{"composed_decomposed", "café.txt", "cafe\u0301.txt"},
		{"decomposed_composed", "cafe\u0301.txt", "café.txt"},
		{"casefold_composed_decomposed", "CAFÉ.txt", "cafe\u0301.txt"},
		{"multi_mark_composed_decomposed", "Ångström.txt", "A\u030Angstro\u0308m.txt"},
		{"parent_file_then_decomposed_descendant", "café", "cafe\u0301/x"},
		{"parent_decomposed_descendant_then_file", "cafe\u0301/x", "café"},
		{"parent_casefold_composed_then_decomposed_descendant", "CAFÉ", "cafe\u0301/x"},
		{"parent_decomposed_descendant_then_casefold_composed", "café/x", "CAFE\u0301"},
	}
	writers := []struct {
		name  string
		write func(string, []InputFile) error
		ext   string
	}{
		{"TarGz", PackageTarGz, ".tar.gz"},
		{"Zip", PackageZip, ".zip"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := []InputFile{
				{Source: source, Name: tc.first, Mode: 0o644},
				{Source: source, Name: tc.last, Mode: 0o644},
			}
			for _, writer := range writers {
				dst := filepath.Join(root, tc.name+writer.ext)
				if err := writer.write(dst, files); err == nil {
					t.Fatalf("Package%s accepted %q and %q", writer.name, tc.first, tc.last)
				}
				if _, err := os.Stat(dst); !os.IsNotExist(err) {
					t.Fatalf("Package%s destination after failure: %v", writer.name, err)
				}
			}
		})
	}
}

func TestPackageAllowsUnicodeNormalizationDistinctNames(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "source", "data")
	source := filepath.Join(root, "source")
	names := []string{
		"café.txt",
		"cafe.txt",
		"cafè.txt",
		"cafe\u0301.log",
		"Ångström.txt",
		"Angstrom.txt",
		"A\u030Angstro\u0308m.log",
	}
	files := make([]InputFile, len(names))
	for i, name := range names {
		files[i] = InputFile{Source: source, Name: name, Mode: 0o644}
	}

	tarPath := filepath.Join(root, "distinct.tar.gz")
	if err := PackageTarGz(tarPath, files); err != nil {
		t.Fatal(err)
	}
	tarNames := make(map[string]bool, len(names))
	err := WalkTarGz(bytes.NewReader(readArchiveBytes(t, tarPath)), func(name string, _ fs.FileMode, _ io.Reader) error {
		tarNames[name] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tarNames) != len(names) {
		t.Fatalf("tar names = %#v, want %d distinct names", tarNames, len(names))
	}
	for _, name := range names {
		if !tarNames[name] {
			t.Fatalf("tar archive is missing %q", name)
		}
	}

	zipPath := filepath.Join(root, "distinct.zip")
	if err := PackageZip(zipPath, files); err != nil {
		t.Fatal(err)
	}
	zipBytes := readArchiveBytes(t, zipPath)
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	zipNames := make(map[string]bool, len(names))
	for _, file := range zr.File {
		zipNames[file.Name] = true
	}
	if len(zipNames) != len(names) {
		t.Fatalf("zip names = %#v, want %d distinct names", zipNames, len(names))
	}
	for _, name := range names {
		if !zipNames[name] {
			t.Fatalf("zip archive is missing %q", name)
		}
	}
}

func TestPackageRejectsMaxEntriesBeforeReading(t *testing.T) {
	root := t.TempDir()
	files := make([]InputFile, maxArchiveEntries+1)
	if err := PackageZip(filepath.Join(root, "out.zip"), files); err == nil {
		t.Fatal("expected max-entry error")
	}
}

func TestPackageRejectsOutputTempFailure(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	parent := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(parent, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := PackageZip(filepath.Join(parent, "out.zip"), []InputFile{{Source: source, Name: "source"}}); err == nil {
		t.Fatal("expected temporary-output error")
	}
	if got, err := os.ReadFile(parent); err != nil || string(got) != "keep" {
		t.Fatalf("output parent changed: %q, %v", got, err)
	}
}

func TestPackageWorksThroughAliasedTMPDIR(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(root, "tmp-alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Setenv("TMPDIR", alias)
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	if err := PackageZip(filepath.Join(alias, "out.zip"), []InputFile{{Source: source, Name: "source"}}); err != nil {
		t.Fatal(err)
	}
}

func TestPackageRejectsAggregateOverLimitBeforeReading(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sparse")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxArchiveBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "out.zip")
	if err := PackageZip(dst, []InputFile{{Source: path, Name: "sparse"}}); err == nil {
		t.Fatal("expected aggregate size error")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("destination after size failure: %v", err)
	}
}

func TestPackageRejectsSameSizeReplacementBeforeCopy(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "old")
	entries, err := prepareArchiveFiles([]InputFile{{Source: source, Name: "source", Mode: 0o644}})
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(root, "replacement")
	writeArchiveSource(t, root, "replacement", "new")
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, source); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = copyArchiveSource(&output, entries[0])
	if err == nil {
		t.Fatal("expected replacement source error")
	}
	if output.Len() != 0 {
		t.Fatalf("replacement bytes copied before rejection: %d", output.Len())
	}
}

func TestPackageRejectsRenameIOFailure(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	dst := filepath.Join(root, "existing-directory")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := PackageZip(dst, []InputFile{{Source: source, Name: "source", Mode: 0o644}}); err == nil {
		t.Fatal("expected rename error")
	}
	if info, err := os.Stat(dst); err != nil || !info.IsDir() {
		t.Fatalf("destination directory changed: %v", err)
	}
}

func TestArchiveErrorPathsUseRealWriters(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	info, err := os.Lstat(source)
	if err != nil {
		t.Fatal(err)
	}
	entry := archiveEntry{InputFile: InputFile{Source: source, Name: "source", Mode: 0o644}, info: info, size: info.Size()}

	if err := writeTarEntries(tar.NewWriter(alwaysFailWriter{}), []archiveEntry{entry}); err == nil {
		t.Fatal("expected TAR header failure")
	}
	if err := writeTarEntries(tar.NewWriter(&failAfterWriter{remaining: 512}), []archiveEntry{entry}); err == nil {
		t.Fatal("expected TAR data failure")
	}
	oldHeader := createArchiveZipHeader
	createArchiveZipHeader = func(*zip.Writer, *zip.FileHeader) (io.Writer, error) {
		return nil, errors.New("ZIP header failed")
	}
	if err := writeZipEntry(zip.NewWriter(&bytes.Buffer{}), entry); err == nil {
		t.Fatal("expected ZIP header failure")
	}
	createArchiveZipHeader = oldHeader
	oldCopy := copyArchiveData
	copyArchiveData = func(io.Writer, io.Reader) (int64, error) {
		return 0, errors.New("copy failed")
	}
	if err := writeZipEntry(zip.NewWriter(&bytes.Buffer{}), entry); err == nil {
		t.Fatal("expected ZIP data failure")
	}
	if err := PackageZip(filepath.Join(root, "zip-copy-failure.zip"), []InputFile{{Source: source, Name: "source"}}); err == nil {
		t.Fatal("expected PackageZip copy failure")
	}
	copyArchiveData = oldCopy
	if err := copyArchiveSource(alwaysFailWriter{}, entry); err == nil {
		t.Fatal("expected source writer failure")
	}
}

func TestArchiveCopySourceFailures(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	info, err := os.Lstat(source)
	if err != nil {
		t.Fatal(err)
	}
	entry := archiveEntry{InputFile: InputFile{Source: source, Name: "source", Mode: 0o644}, info: info, size: info.Size()}

	missing := entry
	missing.Source = filepath.Join(root, "missing")
	if err := copyArchiveSource(io.Discard, missing); err == nil {
		t.Fatal("expected missing-source error")
	}
	wrongSize := entry
	wrongSize.size++
	if err := copyArchiveSource(io.Discard, wrongSize); err == nil {
		t.Fatal("expected changed-size error")
	}
	for _, path := range []string{filepath.Join(root, "missing"), filepath.Join(root, "missing-dir", "source")} {
		if _, err := prepareArchiveFiles([]InputFile{{Source: path, Name: "missing"}}); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("prepare %q error = %v, want missing source", path, err)
		}
	}

	oldStat := statArchiveSource
	statArchiveSource = func(*os.File) (fs.FileInfo, error) {
		return nil, errors.New("source stat failed")
	}
	if err := copyArchiveSource(io.Discard, entry); err == nil {
		t.Fatal("expected initial source-stat error")
	}
	statArchiveSource = oldStat
	statCalls := 0
	statArchiveSource = func(file *os.File) (fs.FileInfo, error) {
		statCalls++
		if statCalls == 2 {
			return nil, errors.New("source post-stat failed")
		}
		return file.Stat()
	}
	if err := copyArchiveSource(io.Discard, entry); err == nil {
		t.Fatal("expected post-copy source-stat error")
	}
	statArchiveSource = oldStat

	oldCopy := copyArchiveData
	defer func() { copyArchiveData = oldCopy }()
	copyArchiveData = func(dst io.Writer, src io.Reader) (int64, error) {
		if err := os.Truncate(source, 0); err != nil {
			return 0, err
		}
		return io.Copy(dst, src)
	}
	if err := copyArchiveSource(io.Discard, entry); err == nil {
		t.Fatal("expected source-shrank error")
	}

	if err := os.WriteFile(source, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyArchiveData = func(dst io.Writer, src io.Reader) (int64, error) {
		n, err := io.Copy(dst, src)
		return n, errors.Join(err, os.Truncate(source, 0))
	}
	if err := copyArchiveSource(io.Discard, entry); err == nil || !strings.Contains(err.Error(), "changed size while reading") {
		t.Fatalf("post-copy error = %v, want changed size", err)
	}

	if err := os.WriteFile(source, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyArchiveData = oldCopy
	writeArchiveSource(t, root, "replacement", "new!")
	// Windows may forbid renaming an open file. Have the final path lookup
	// stat a real replacement or a missing path instead of racing the handle.
	replaced := func(string) (fs.FileInfo, error) { return os.Lstat(filepath.Join(root, "replacement")) }
	if err := copyArchiveSourceWithLstat(io.Discard, entry, replaced); err == nil || !strings.Contains(err.Error(), "changed while reading") {
		t.Fatalf("post-copy error = %v, want changed identity", err)
	}
	removed := func(string) (fs.FileInfo, error) { return os.Lstat(missing.Source) }
	if err := copyArchiveSourceWithLstat(io.Discard, entry, removed); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("post-copy error = %v, want missing path", err)
	}
}

func TestArchiveGzipConstructorFailure(t *testing.T) {
	old := newArchiveGzipWriter
	defer func() { newArchiveGzipWriter = old }()
	newArchiveGzipWriter = func(io.Writer) (*gzip.Writer, error) {
		return nil, errors.New("gzip constructor failed")
	}
	root := t.TempDir()
	source := filepath.Join(root, "source")
	writeArchiveSource(t, root, "source", "data")
	if err := PackageTarGz(filepath.Join(root, "out.tar.gz"), []InputFile{{Source: source, Name: "source"}}); err == nil {
		t.Fatal("expected gzip constructor error")
	}
}

type alwaysFailWriter struct{}

func (alwaysFailWriter) Write([]byte) (int, error) { return 0, errors.New("writer failed") }

type failAfterWriter struct {
	remaining int
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.remaining <= 0 {
		return 0, errors.New("writer failed")
	}
	if len(p) > w.remaining {
		n := w.remaining
		w.remaining = 0
		return n, errors.New("writer failed")
	}
	w.remaining -= len(p)
	return len(p), nil
}

func writeArchiveSource(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readArchiveBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
