package dist

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type walkTarTestEntry struct {
	header tar.Header
	body   string
}

func walkTarTestTarBytes(t *testing.T, entries ...walkTarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, entry := range entries {
		header := entry.header
		if header.Typeflag == 0 {
			header.Typeflag = tar.TypeReg
		}
		if header.Mode == 0 {
			header.Mode = 0o644
		}
		if header.Typeflag == tar.TypeReg {
			header.Size = int64(len(entry.body))
		}
		if err := tw.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if entry.body != "" {
			if _, err := io.WriteString(tw, entry.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func walkTarTestGzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func walkTarTestGzipArchive(t *testing.T, entries ...walkTarTestEntry) []byte {
	t.Helper()
	return walkTarTestGzip(t, walkTarTestTarBytes(t, entries...))
}

func walkTarTestManyEntriesGzip(t *testing.T, count int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for i := 0; i < count; i++ {
		header := &tar.Header{
			Name:     fmt.Sprintf("entry-%05d.txt", i),
			Mode:     0o644,
			Size:     0,
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func walkTarTestTruncatedEntryGzip(t *testing.T) []byte {
	t.Helper()
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	header := &tar.Header{
		Name:     "short.txt",
		Mode:     0o644,
		Size:     10,
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	return walkTarTestGzip(t, raw.Bytes())
}

func TestWalkTarGzStreamsRegularFiles(t *testing.T) {
	data := walkTarTestGzipArchive(t,
		walkTarTestEntry{header: tar.Header{Name: "notes.md", Mode: 0o600}, body: "hello\n"},
		walkTarTestEntry{header: tar.Header{Name: "bin/run.sh", Mode: 0o755}, body: "#!/bin/sh\necho hi\n"},
		walkTarTestEntry{header: tar.Header{Name: "private/key", Mode: 0o700}, body: "secret"},
		walkTarTestEntry{header: tar.Header{Name: "empty.txt", Mode: 0o644}, body: ""},
	)
	var names []string
	var modes []fs.FileMode
	var bodies []string
	err := WalkTarGz(bytes.NewReader(data), func(name string, mode fs.FileMode, contents io.Reader) error {
		names = append(names, name)
		modes = append(modes, mode)
		if name == "notes.md" {
			prefix := make([]byte, 2)
			if _, err := io.ReadFull(contents, prefix); err != nil {
				return err
			}
			bodies = append(bodies, string(prefix))
			return nil
		}
		body, err := io.ReadAll(contents)
		if err != nil {
			return err
		}
		bodies = append(bodies, string(body))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"notes.md", "bin/run.sh", "private/key", "empty.txt"}
	wantModes := []fs.FileMode{0o600, 0o755, 0o700, 0o644}
	wantBodies := []string{"he", "#!/bin/sh\necho hi\n", "secret", ""}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("names = %#v, want %#v", names, wantNames)
	}
	if !reflect.DeepEqual(modes, wantModes) {
		t.Fatalf("modes = %#v, want %#v", modes, wantModes)
	}
	if !reflect.DeepEqual(bodies, wantBodies) {
		t.Fatalf("bodies = %#v, want %#v", bodies, wantBodies)
	}
}

func TestWalkTarGzRestrictsContentsReader(t *testing.T) {
	data := walkTarTestGzipArchive(t, walkTarTestEntry{
		header: tar.Header{Name: "a.txt", Mode: 0o644},
		body:   "hello",
	})
	var stashed io.Reader
	calls := 0
	err := WalkTarGz(bytes.NewReader(data), func(_ string, _ fs.FileMode, contents io.Reader) error {
		calls++
		if _, ok := contents.(*tar.Reader); ok {
			t.Fatal("visit received *tar.Reader")
		}
		if _, ok := contents.(interface{ Next() (*tar.Header, error) }); ok {
			t.Fatal("visit received a tar-advancing reader")
		}
		stashed = contents
		prefix := make([]byte, 1)
		if _, err := io.ReadFull(contents, prefix); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}
	if _, err := stashed.Read(make([]byte, 1)); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stashed contents read error = %v, want fs.ErrClosed", err)
	}
}

func TestPackageTarGzRoundTripWalkTarGz(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "notes.md", "hello\n")
	writeArchiveSource(t, root, "run.sh", "#!/bin/sh\necho hi\n")
	writeArchiveSource(t, root, "version.txt", "1.2.3\n")
	archive := filepath.Join(root, "handoff.tar.gz")
	files := []InputFile{
		{Source: filepath.Join(root, "notes.md"), Name: "notes.md", Mode: 0o600},
		{Source: filepath.Join(root, "run.sh"), Name: "bin/run.sh", Mode: 0o755},
		{Source: filepath.Join(root, "version.txt"), Name: "bin/version.txt", Mode: 0o644},
	}
	if err := PackageTarGz(archive, files); err != nil {
		t.Fatal(err)
	}
	var names []string
	var modes []fs.FileMode
	var bodies []string
	err := WalkTarGz(bytes.NewReader(readArchiveBytes(t, archive)), func(name string, mode fs.FileMode, contents io.Reader) error {
		body, err := io.ReadAll(contents)
		if err != nil {
			return err
		}
		names = append(names, name)
		modes = append(modes, mode)
		bodies = append(bodies, string(body))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"bin/run.sh", "bin/version.txt", "notes.md"}
	wantModes := []fs.FileMode{0o755, 0o644, 0o600}
	wantBodies := []string{"#!/bin/sh\necho hi\n", "1.2.3\n", "hello\n"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("names = %#v, want %#v", names, wantNames)
	}
	if !reflect.DeepEqual(modes, wantModes) {
		t.Fatalf("modes = %#v, want %#v", modes, wantModes)
	}
	if !reflect.DeepEqual(bodies, wantBodies) {
		t.Fatalf("bodies = %#v, want %#v", bodies, wantBodies)
	}
}

func TestPackageTarGzLongPAXNameRoundTripWalkTarGz(t *testing.T) {
	root := t.TempDir()
	writeArchiveSource(t, root, "source", "long name contents")
	longName := strings.Join([]string{
		strings.Repeat("a", 200),
		strings.Repeat("b", 200),
		strings.Repeat("c", 200),
		strings.Repeat("d", 200),
		strings.Repeat("e", 200),
	}, "/")
	if len(longName) <= 255 || len(longName) > 1024 {
		t.Fatalf("long name length = %d, want PAX-sized path within 1024 bytes", len(longName))
	}
	archive := filepath.Join(root, "long-name.tar.gz")
	if err := PackageTarGz(archive, []InputFile{{
		Source: filepath.Join(root, "source"),
		Name:   longName,
		Mode:   0o640,
	}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var gotName, gotBody string
	var gotMode fs.FileMode
	err := WalkTarGz(bytes.NewReader(readArchiveBytes(t, archive)), func(name string, mode fs.FileMode, contents io.Reader) error {
		calls++
		body, err := io.ReadAll(contents)
		if err != nil {
			return err
		}
		gotName = name
		gotMode = mode
		gotBody = string(body)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}
	if gotName != longName || gotMode != 0o640 || gotBody != "long name contents" {
		t.Fatalf("roundtrip = %q/%o/%q, want %q/640/%q", gotName, gotMode, gotBody, longName, "long name contents")
	}
}

type walkTarTestNoProgressReader struct {
	calls int
}

func (r *walkTarTestNoProgressReader) Read([]byte) (int, error) {
	r.calls++
	if r.calls > 100 {
		panic("reader polled beyond no-progress bound")
	}
	return 0, nil
}

func TestBoundedStreamReaderStopsNoProgress(t *testing.T) {
	cases := []struct {
		name      string
		remaining int64
	}{
		{"positive remaining", 1},
		{"zero remaining probe", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			underlying := &walkTarTestNoProgressReader{}
			reader := &boundedStreamReader{r: underlying, remaining: tc.remaining}
			n, err := reader.Read(make([]byte, 1))
			if n != 0 || !errors.Is(err, io.ErrNoProgress) {
				t.Fatalf("no-progress read = %d, %v, want 0, io.ErrNoProgress", n, err)
			}
			if underlying.calls != 100 {
				t.Fatalf("read calls = %d, want 100", underlying.calls)
			}
		})
	}
}

func TestWalkTarGzEmptyArchive(t *testing.T) {
	data := walkTarTestGzipArchive(t)
	calls := 0
	err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
		calls++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("visit calls = %d, want 0", calls)
	}
}

func TestWalkTarGzRejectsInvalidPaths(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"absolute", "/abs.txt"},
		{"parent traversal", "../escape.txt"},
		{"nested traversal", "dir/../../escape.txt"},
		{"backslash", `dir\file.txt`},
		{"empty component", "dir//file.txt"},
		{"dot component", "dir/./file.txt"},
		{"reserved device", "CON.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := walkTarTestGzipArchive(t, walkTarTestEntry{
				header: tar.Header{Name: tc.path, Mode: 0o644},
				body:   "x",
			})
			called := false
			err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
				called = true
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for path %q", tc.path)
			}
			if called {
				t.Fatalf("visit called for invalid path %q", tc.path)
			}
		})
	}
}

func TestWalkTarGzRejectsNonRegularEntries(t *testing.T) {
	cases := []struct {
		name   string
		header tar.Header
	}{
		{"symlink", tar.Header{Name: "link", Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: "target"}},
		{"hardlink", tar.Header{Name: "hard", Mode: 0o644, Typeflag: tar.TypeLink, Linkname: "target"}},
		{"directory", tar.Header{Name: "dir", Mode: 0o755, Typeflag: tar.TypeDir}},
		{"fifo", tar.Header{Name: "pipe", Mode: 0o644, Typeflag: tar.TypeFifo}},
		{"character device", tar.Header{Name: "char", Mode: 0o600, Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3}},
		{"block device", tar.Header{Name: "block", Mode: 0o600, Typeflag: tar.TypeBlock, Devmajor: 8, Devminor: 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := walkTarTestGzipArchive(t, walkTarTestEntry{header: tc.header})
			called := false
			err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
				called = true
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for %s entry", tc.name)
			}
			if called {
				t.Fatalf("visit called for %s entry", tc.name)
			}
		})
	}
}

func TestWalkTarGzRejectsDuplicateAndCollidingNames(t *testing.T) {
	cases := []struct {
		name  string
		first string
		last  string
	}{
		{"duplicate", "same.txt", "same.txt"},
		{"unicode case fold", "K.txt", "\u212A.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := walkTarTestGzipArchive(t,
				walkTarTestEntry{header: tar.Header{Name: tc.first, Mode: 0o644}, body: "a"},
				walkTarTestEntry{header: tar.Header{Name: tc.last, Mode: 0o644}, body: "b"},
			)
			calls := 0
			err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
				calls++
				return nil
			})
			if err == nil {
				t.Fatalf("expected collision error for %q and %q", tc.first, tc.last)
			}
			if calls != 1 {
				t.Fatalf("visit calls = %d, want 1", calls)
			}
		})
	}
}

func TestWalkTarGzRejectsCaseFoldedAncestorConflicts(t *testing.T) {
	cases := []struct {
		name   string
		first  string
		second string
	}{
		{"file then descendant", "a", "a/b"},
		{"descendant then folded file", "a/b", "A"},
		{"file then folded descendant", "a", "A/b"},
		{"folded descendant then file", "a/b", "A/B/c"},
		{"unicode folded ancestor", "K/x", "\u212A"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := walkTarTestGzipArchive(t,
				walkTarTestEntry{header: tar.Header{Name: tc.first, Mode: 0o644}, body: "a"},
				walkTarTestEntry{header: tar.Header{Name: tc.second, Mode: 0o644}, body: "b"},
			)
			calls := 0
			err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
				calls++
				return nil
			})
			if err == nil {
				t.Fatalf("expected ancestor conflict for %q and %q", tc.first, tc.second)
			}
			if calls != 1 {
				t.Fatalf("visit calls = %d, want 1", calls)
			}
		})
	}
}

func TestWalkTarGzAllowsCaseFoldedSiblings(t *testing.T) {
	data := walkTarTestGzipArchive(t,
		walkTarTestEntry{header: tar.Header{Name: "a/b", Mode: 0o644}, body: "a"},
		walkTarTestEntry{header: tar.Header{Name: "A/c", Mode: 0o644}, body: "b"},
	)
	calls := 0
	err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
		calls++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("visit calls = %d, want 2", calls)
	}
}

func TestWalkTarGzRejectsUnicodeNormalizationCollisionsAndConflicts(t *testing.T) {
	cases := []struct {
		name   string
		first  string
		second string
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
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := walkTarTestGzipArchive(t,
				walkTarTestEntry{header: tar.Header{Name: tc.first, Mode: 0o644}, body: "a"},
				walkTarTestEntry{header: tar.Header{Name: tc.second, Mode: 0o644}, body: "b"},
			)
			calls := 0
			err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
				calls++
				return nil
			})
			if err == nil {
				t.Fatalf("expected normalization collision or conflict error for %q and %q", tc.first, tc.second)
			}
			if calls != 1 {
				t.Fatalf("visit calls = %d, want 1", calls)
			}
		})
	}
}

func TestWalkTarGzAllowsUnicodeNormalizationDistinctNames(t *testing.T) {
	names := []string{
		"café.txt",
		"cafe.txt",
		"cafè.txt",
		"cafe\u0301.log",
		"Ångström.txt",
		"Angstrom.txt",
		"A\u030Angstro\u0308m.log",
	}
	entries := make([]walkTarTestEntry, len(names))
	for i, name := range names {
		entries[i] = walkTarTestEntry{header: tar.Header{Name: name, Mode: 0o644}, body: "x"}
	}
	data := walkTarTestGzipArchive(t, entries...)
	visited := make([]string, 0, len(names))
	err := WalkTarGz(bytes.NewReader(data), func(name string, _ fs.FileMode, _ io.Reader) error {
		visited = append(visited, name)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(visited, names) {
		t.Fatalf("visited names = %#v, want %#v", visited, names)
	}
}

func TestWalkTarGzEnforcesDecompressedStreamBudget(t *testing.T) {
	basicRaw := walkTarTestTarBytes(t, walkTarTestEntry{
		header: tar.Header{Name: "f.txt", Mode: 0o644},
		body:   "data",
	})
	longName := strings.Join([]string{
		strings.Repeat("a", 200),
		strings.Repeat("b", 200),
		strings.Repeat("c", 200),
		strings.Repeat("d", 200),
		strings.Repeat("e", 200),
	}, "/")
	paxRaw := walkTarTestTarBytes(t, walkTarTestEntry{
		header: tar.Header{Name: longName, Mode: 0o644},
		body:   "data",
	})
	if len(paxRaw) <= len(basicRaw) {
		t.Fatalf("test archive lacks PAX metadata: basic %d, pax %d", len(basicRaw), len(paxRaw))
	}
	calls := 0
	if err := walkTarGz(bytes.NewReader(walkTarTestGzip(t, basicRaw)), func(string, fs.FileMode, io.Reader) error {
		calls++
		return nil
	}, int64(len(basicRaw))); err != nil {
		t.Fatalf("archive at budget: %v", err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}

	calls = 0
	if err := walkTarGz(bytes.NewReader(walkTarTestGzip(t, basicRaw)), func(string, fs.FileMode, io.Reader) error {
		calls++
		return nil
	}, int64(len(basicRaw)-1)); err == nil {
		t.Fatal("expected decompressed stream budget error")
	} else if !errors.Is(err, errArchiveStreamTooLarge) {
		t.Fatalf("error = %v, want decompressed stream budget error", err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}

	calls = 0
	if err := walkTarGz(bytes.NewReader(walkTarTestGzip(t, paxRaw)), func(string, fs.FileMode, io.Reader) error {
		calls++
		return nil
	}, int64(len(basicRaw))); err == nil {
		t.Fatal("expected PAX metadata to count toward stream budget")
	} else if !errors.Is(err, errArchiveStreamTooLarge) {
		t.Fatalf("error = %v, want decompressed stream budget error", err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}

	paddedRaw := append(append([]byte{}, basicRaw...), make([]byte, 2048)...)
	calls = 0
	if err := walkTarGz(bytes.NewReader(walkTarTestGzip(t, paddedRaw)), func(string, fs.FileMode, io.Reader) error {
		calls++
		return nil
	}, int64(len(basicRaw)+1024)); err == nil {
		t.Fatal("expected zero padding over budget error")
	} else if !errors.Is(err, errArchiveStreamTooLarge) {
		t.Fatalf("error = %v, want decompressed stream budget error", err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}
}

func TestBoundedStreamReader(t *testing.T) {
	reader := &boundedStreamReader{r: strings.NewReader("ab"), remaining: 2}
	if n, err := reader.Read(nil); n != 0 || err != nil {
		t.Fatalf("zero-length read = %d, %v, want 0, nil", n, err)
	}
	buf := make([]byte, 4)
	n, err := reader.Read(buf)
	if err != nil || string(buf[:n]) != "ab" {
		t.Fatalf("bounded read = %q, %v, want %q, nil", buf[:n], err, "ab")
	}
	if n, err := reader.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read at exact budget = %d, %v, want 0, io.EOF", n, err)
	}

	reader = &boundedStreamReader{r: strings.NewReader("abc"), remaining: 2}
	if n, err := reader.Read(buf); err != nil || string(buf[:n]) != "ab" {
		t.Fatalf("bounded read = %q, %v, want %q, nil", buf[:n], err, "ab")
	}
	if n, err := reader.Read(buf); n != 0 || err == nil {
		t.Fatalf("over-budget read = %d, %v, want error", n, err)
	}

	sentinel := errors.New("probe failed")
	reader = &boundedStreamReader{
		r:         &walkTarTestFailingReader{err: sentinel},
		remaining: 0,
	}
	if n, err := reader.Read(buf); n != 0 || !errors.Is(err, sentinel) {
		t.Fatalf("probe error read = %d, %v, want sentinel", n, err)
	}
}

type walkTarTestFixedReader struct {
	n   int
	err error
}

func (r walkTarTestFixedReader) Read([]byte) (int, error) {
	return r.n, r.err
}

func TestEOFTrackingReader(t *testing.T) {
	buf := make([]byte, 1)
	reader := &eofTrackingReader{r: walkTarTestFixedReader{n: 1, err: io.EOF}}
	if _, err := reader.Read(buf); err != io.EOF || reader.emptyEOF {
		t.Fatalf("nonempty EOF = %v, emptyEOF %v, want io.EOF, false", err, reader.emptyEOF)
	}
	readErr := errors.New("read failed")
	reader = &eofTrackingReader{r: walkTarTestFixedReader{err: readErr}}
	if _, err := reader.Read(buf); !errors.Is(err, readErr) || reader.emptyEOF {
		t.Fatalf("error read = %v, emptyEOF %v, want read error, false", err, reader.emptyEOF)
	}
	reader = &eofTrackingReader{r: walkTarTestFixedReader{err: io.EOF}}
	if _, err := reader.Read(buf); err != io.EOF || !reader.emptyEOF {
		t.Fatalf("empty EOF = %v, emptyEOF %v, want io.EOF, true", err, reader.emptyEOF)
	}
}

func TestBoundedStreamReaderRetriesEmptyReads(t *testing.T) {
	buf := make([]byte, 1)
	reader := &boundedStreamReader{r: &walkTarTestEmptyThenEOF{}, remaining: 1}
	if n, err := reader.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("bounded empty read = %d, %v, want 0, io.EOF", n, err)
	}
	reader = &boundedStreamReader{r: &walkTarTestEmptyThenEOF{}, remaining: 0}
	if n, err := reader.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("bounded probe empty read = %d, %v, want 0, io.EOF", n, err)
	}
}

type walkTarTestEmptyThenEOF struct {
	calls int
}

func (r *walkTarTestEmptyThenEOF) Read([]byte) (int, error) {
	r.calls++
	if r.calls == 1 {
		return 0, nil
	}
	return 0, io.EOF
}

func TestWalkTarGzEnforcesEntryLimit(t *testing.T) {
	t.Run("at limit", func(t *testing.T) {
		data := walkTarTestManyEntriesGzip(t, maxArchiveEntries)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if calls != maxArchiveEntries {
			t.Fatalf("visit calls = %d, want %d", calls, maxArchiveEntries)
		}
	})
	t.Run("over limit", func(t *testing.T) {
		data := walkTarTestManyEntriesGzip(t, maxArchiveEntries+1)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if err == nil {
			t.Fatal("expected entry limit error")
		}
		if calls != maxArchiveEntries {
			t.Fatalf("visit calls = %d, want %d", calls, maxArchiveEntries)
		}
	})
}

func TestWalkTarGzEnforcesByteLimit(t *testing.T) {
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	header := &tar.Header{
		Name:     "huge.bin",
		Mode:     0o644,
		Size:     maxArchiveBytes + 1,
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	data := walkTarTestGzip(t, raw.Bytes())
	called := false
	err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
		called = true
		return nil
	})
	if err == nil {
		t.Fatal("expected size limit error")
	}
	if called {
		t.Fatal("visit called for oversized entry")
	}
}

func TestWalkTarGzRejectsMalformedAndTruncatedArchives(t *testing.T) {
	t.Run("invalid gzip header", func(t *testing.T) {
		err := WalkTarGz(bytes.NewReader([]byte("not a gzip archive")), func(string, fs.FileMode, io.Reader) error {
			t.Fatal("visit called for invalid gzip header")
			return nil
		})
		if !errors.Is(err, gzip.ErrHeader) {
			t.Fatalf("error = %v, want gzip.ErrHeader", err)
		}
	})

	t.Run("malformed tar header", func(t *testing.T) {
		data := walkTarTestGzip(t, bytes.Repeat([]byte{'x'}, 512))
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			t.Fatal("visit called for malformed tar header")
			return nil
		})
		if !errors.Is(err, tar.ErrHeader) {
			t.Fatalf("error = %v, want tar.ErrHeader", err)
		}
	})

	t.Run("truncated tar header", func(t *testing.T) {
		valid := walkTarTestTarBytes(t, walkTarTestEntry{
			header: tar.Header{Name: "ok.txt", Mode: 0o644},
			body:   "ok",
		})
		data := walkTarTestGzip(t, valid[:100])
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			t.Fatal("visit called for truncated tar header")
			return nil
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("truncated entry drained by walker", func(t *testing.T) {
		data := walkTarTestTruncatedEntryGzip(t)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
		}
		if calls != 1 {
			t.Fatalf("visit calls = %d, want 1", calls)
		}
	})

	t.Run("truncated entry callback read error", func(t *testing.T) {
		data := walkTarTestTruncatedEntryGzip(t)
		err := WalkTarGz(bytes.NewReader(data), func(_ string, _ fs.FileMode, contents io.Reader) error {
			_, err := io.ReadAll(contents)
			return err
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("missing tar end-of-archive", func(t *testing.T) {
		raw := walkTarTestTarBytes(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		data := walkTarTestGzip(t, raw[:len(raw)-1024])
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			return nil
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("partial tar end-of-archive", func(t *testing.T) {
		raw := walkTarTestTarBytes(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		data := walkTarTestGzip(t, raw[:len(raw)-512])
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			return nil
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("truncated gzip trailer", func(t *testing.T) {
		data := walkTarTestGzipArchive(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		data = data[:len(data)-4]
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			return nil
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("zero padding after tar end", func(t *testing.T) {
		raw := walkTarTestTarBytes(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		raw = append(raw, make([]byte, 8*1024)...)
		data := walkTarTestGzip(t, raw)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if err != nil {
			t.Fatalf("zero padding rejected: %v", err)
		}
		if calls != 1 {
			t.Fatalf("visit calls = %d, want 1", calls)
		}
	})

	t.Run("trailing decompressed bytes", func(t *testing.T) {
		raw := walkTarTestTarBytes(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		raw = append(raw, make([]byte, 1024)...)
		raw = append(raw, 1)
		data := walkTarTestGzip(t, raw)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if err == nil {
			t.Fatal("expected trailing decompressed data error")
		}
		if !errors.Is(err, errArchiveTrailingData) {
			t.Fatalf("error = %v, want trailing data error", err)
		}
		if calls != 1 {
			t.Fatalf("visit calls = %d, want 1", calls)
		}
	})

	t.Run("extra gzip member", func(t *testing.T) {
		first := walkTarTestGzipArchive(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		second := walkTarTestGzipArchive(t, walkTarTestEntry{
			header: tar.Header{Name: "b.txt", Mode: 0o644},
			body:   "world",
		})
		data := append(append([]byte{}, first...), second...)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if err == nil {
			t.Fatal("expected extra gzip member error")
		}
		if !errors.Is(err, errArchiveTrailingData) {
			t.Fatalf("error = %v, want trailing data error", err)
		}
		if calls != 1 {
			t.Fatalf("visit calls = %d, want 1", calls)
		}
	})

	t.Run("compressed trailing data", func(t *testing.T) {
		data := walkTarTestGzipArchive(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		data = append(data, []byte("junk")...)
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if err == nil {
			t.Fatal("expected compressed trailing data error")
		}
		if !errors.Is(err, errArchiveTrailingData) {
			t.Fatalf("error = %v, want trailing data error", err)
		}
		if calls != 1 {
			t.Fatalf("visit calls = %d, want 1", calls)
		}
	})

	t.Run("invalid gzip checksum", func(t *testing.T) {
		raw := walkTarTestTarBytes(t, walkTarTestEntry{
			header: tar.Header{Name: "a.txt", Mode: 0o644},
			body:   "hello",
		})
		data := walkTarTestGzip(t, raw)
		data[len(data)-8] ^= 0xff
		calls := 0
		err := WalkTarGz(bytes.NewReader(data), func(string, fs.FileMode, io.Reader) error {
			calls++
			return nil
		})
		if !errors.Is(err, gzip.ErrChecksum) {
			t.Fatalf("error = %v, want gzip.ErrChecksum", err)
		}
		if calls != 1 {
			t.Fatalf("visit calls = %d, want 1", calls)
		}
	})
}

func TestWalkTarGzPropagatesCallbackError(t *testing.T) {
	data := walkTarTestGzipArchive(t,
		walkTarTestEntry{header: tar.Header{Name: "one.txt", Mode: 0o644}, body: "one"},
		walkTarTestEntry{header: tar.Header{Name: "two.txt", Mode: 0o644}, body: "two"},
	)
	sentinel := errors.New("visit failed")
	calls := 0
	err := WalkTarGz(bytes.NewReader(data), func(_ string, _ fs.FileMode, contents io.Reader) error {
		calls++
		prefix := make([]byte, 1)
		if _, err := io.ReadFull(contents, prefix); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want callback sentinel", err)
	}
	if calls != 1 {
		t.Fatalf("visit calls = %d, want 1", calls)
	}
}

type walkTarTestFailingReader struct {
	data []byte
	err  error
}

func (r *walkTarTestFailingReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestWalkTarGzPropagatesSourceReadError(t *testing.T) {
	data := walkTarTestGzipArchive(t, walkTarTestEntry{
		header: tar.Header{Name: "a.txt", Mode: 0o644},
		body:   "hello",
	})
	sentinel := errors.New("source read failed")
	source := &walkTarTestFailingReader{data: data, err: sentinel}
	err := WalkTarGz(source, func(string, fs.FileMode, io.Reader) error {
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want source sentinel", err)
	}
}
