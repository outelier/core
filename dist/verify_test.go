package dist

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyRejectsTamperedArtifactAndEscapingPath(t *testing.T) {
	root := t.TempDir()
	directory := "dist"
	if err := os.Mkdir(filepath.Join(root, directory), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, directory, "hello.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	goodHash := fmt.Sprintf("%x", sha256.Sum256([]byte("hello\n")))
	good := Artifact{Name: "hello.txt", Path: "dist/hello.txt", Format: "raw", SHA256: goodHash, Size: 6}
	m := Manifest{SchemaVersion: 1, Version: "1.2.3", Artifacts: []Artifact{good}}
	if err := Verify(root, directory, m); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}

	for _, test := range []struct {
		name string
		edit func(*Artifact)
	}{
		{name: "digest", edit: func(a *Artifact) { a.SHA256 = strings.Repeat("0", 64) }},
		{name: "size", edit: func(a *Artifact) { a.Size = 7 }},
		{name: "absolute", edit: func(a *Artifact) { a.Path = "/dist/hello.txt" }},
		{name: "parent", edit: func(a *Artifact) { a.Path = "dist/../hello.txt" }},
		{name: "dot", edit: func(a *Artifact) { a.Path = "dist/./hello.txt" }},
		{name: "backslash", edit: func(a *Artifact) { a.Path = "dist\\hello.txt" }},
		{name: "outside-directory", edit: func(a *Artifact) { a.Path = "other/hello.txt" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			artifact := good
			test.edit(&artifact)
			manifest := m
			manifest.Artifacts = []Artifact{artifact}
			if err := Verify(root, directory, manifest); err == nil {
				t.Fatal("Verify accepted invalid artifact")
			}
		})
	}
}

func TestOpenDirectoryRootsAtOutputDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}

	confined, err := openDirectory(root, "dist")
	if err != nil {
		t.Fatal(err)
	}
	defer confined.Close()
	if _, err := confined.Open("outside.txt"); err == nil {
		t.Fatal("output root opened a sibling file")
	}
}

func TestVerifierConfinementFailureSeams(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}

	openErr := errors.New("confined open failed")
	oldOpen := openConfinedRoot
	openConfinedRoot = func(*os.Root, string) (*os.Root, error) { return nil, openErr }
	_, err := openDirectory(root, "dist")
	openConfinedRoot = oldOpen
	if !errors.Is(err, openErr) {
		t.Fatalf("confined open error = %v, want %v", err, openErr)
	}

	statErr := errors.New("confined stat failed")
	oldStat := statConfinedRoot
	statConfinedRoot = func(*os.Root) (os.FileInfo, error) { return nil, statErr }
	_, err = openDirectory(root, "dist")
	statConfinedRoot = oldStat
	if !errors.Is(err, statErr) {
		t.Fatalf("confined stat error = %v, want %v", err, statErr)
	}
}

func TestVerifierConfinedIdentityFailureUsesRealRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := os.OpenRoot(filepath.Join(root, "other"))
	if err != nil {
		t.Fatal(err)
	}
	oldOpen := openConfinedRoot
	openConfinedRoot = func(*os.Root, string) (*os.Root, error) { return other, nil }
	_, err = openDirectory(root, "dist")
	openConfinedRoot = oldOpen
	if err == nil {
		t.Fatal("openDirectory accepted a real mismatched directory identity")
	}
}

func TestVerifierIdentityFailureUsesRealFileInfo(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	if err := os.WriteFile(first, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstInfo, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	secondInfo, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := requireSameFile(firstInfo, secondInfo, "file test"); err == nil {
		t.Fatal("identity helper accepted mismatched real files")
	}
}

func TestVerifierFileFailureSeams(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", "file.txt"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}

	openErr := errors.New("file open failed")
	oldOpen := openRegularFile
	openRegularFile = func(*os.Root, string) (*os.File, error) { return nil, openErr }
	_, _, err := SumFile(root, "dist", "dist/file.txt")
	openRegularFile = oldOpen
	if !errors.Is(err, openErr) {
		t.Fatalf("file open error = %v, want %v", err, openErr)
	}

	file, err := os.Open(filepath.Join(root, "dist", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	oldOpen = openRegularFile
	openRegularFile = func(*os.Root, string) (*os.File, error) { return file, nil }
	_, _, err = SumFile(root, "dist", "dist/file.txt")
	openRegularFile = oldOpen
	if err == nil {
		t.Fatal("SumFile accepted an invalid opened file descriptor")
	}

	otherPath := filepath.Join(root, "other.txt")
	if err := os.WriteFile(otherPath, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldOpen = openRegularFile
	openRegularFile = func(*os.Root, string) (*os.File, error) {
		return os.Open(otherPath)
	}
	_, _, err = SumFile(root, "dist", "dist/file.txt")
	openRegularFile = oldOpen
	if err == nil {
		t.Fatal("SumFile accepted a real mismatched file identity")
	}

	oldStat := statOpenedFile
	statOpenedFile = func(opened *os.File) (os.FileInfo, error) {
		info, statErr := opened.Stat()
		if statErr != nil {
			return nil, statErr
		}
		if closeErr := opened.Close(); closeErr != nil {
			return nil, closeErr
		}
		return info, nil
	}
	_, _, err = SumFile(root, "dist", "dist/file.txt")
	statOpenedFile = oldStat
	if err == nil {
		t.Fatal("SumFile accepted a read failure after the opened file was closed")
	}
}

func TestHashReaderPropagatesRealReadFailure(t *testing.T) {
	if _, _, err := hashReader(failingReader{}); err == nil {
		t.Fatal("hashReader accepted a reader that failed")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestVerifyRejectsMissingTrustRoot(t *testing.T) {
	manifest := Manifest{SchemaVersion: 1, Version: "1.0.0"}
	if err := Verify(filepath.Join(t.TempDir(), "missing"), "dist", manifest); err == nil {
		t.Fatal("Verify accepted a missing trust root")
	}
}

func TestVerifyRejectsNonDirectoryAndFailedIntermediate(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "not-a-directory"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", "component"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{SchemaVersion: 1, Version: "1.0.0"}

	if err := Verify(root, "not-a-directory", manifest); err == nil {
		t.Fatal("Verify accepted a non-directory output")
	}
	if err := Verify(root, "dist/component/child", manifest); err == nil {
		t.Fatal("Verify accepted a non-directory intermediate component")
	}
}

func TestSumFileRejectsNonregularFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dist", "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := SumFile(root, "dist", "dist/subdir"); err == nil {
		t.Fatal("SumFile accepted a directory as a regular file")
	}
}

func TestVerifyPropagatesSumFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("hello\n")
	if err := os.WriteFile(filepath.Join(root, "dist", "hello.txt"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	artifact := Artifact{
		Name:   "hello.txt",
		Path:   "dist/hello.txt",
		Format: "raw",
		SHA256: fmt.Sprintf("%x", sha256.Sum256(content)),
		Size:   int64(len(content)),
	}
	if err := os.Remove(filepath.Join(root, "dist", "hello.txt")); err != nil {
		t.Fatal(err)
	}
	if err := Verify(root, "dist", Manifest{SchemaVersion: 1, Version: "1.0.0", Artifacts: []Artifact{artifact}}); err == nil {
		t.Fatal("Verify accepted a missing artifact")
	}
}

func TestSumFileRejectsPathOver1024Bytes(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := "dist/" + strings.Repeat("a", 1020)
	if len(path) != 1025 {
		t.Fatalf("test path length = %d", len(path))
	}
	if _, _, err := SumFile(root, "dist", path); err == nil {
		t.Fatal("SumFile accepted a path over 1024 bytes")
	}
}

func TestVerifyValidatesDirectoryWithoutArtifacts(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{SchemaVersion: 1, Version: "1.0.0"}
	if err := Verify(root, "dist", manifest); err != nil {
		t.Fatalf("empty manifest with valid directory rejected: %v", err)
	}
	if err := Verify(root, "missing", manifest); err == nil {
		t.Fatal("empty manifest with missing directory accepted")
	}
}

func TestVerifyRejectsUnsafeDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{SchemaVersion: 1, Version: "1.0.0"}
	for _, directory := range []string{"", ".", "../dist", "dist/..", "/dist", `dist\\child`} {
		t.Run(directory, func(t *testing.T) {
			if err := Verify(root, directory, manifest); err == nil {
				t.Fatal("Verify accepted unsafe directory")
			}
		})
	}

	if err := os.Symlink("dist", filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := Verify(root, "alias", manifest); err == nil {
		t.Fatal("Verify accepted symlinked directory")
	}
}

func TestSumFileIsConfined(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "dist", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("nested\n")
	if err := os.WriteFile(filepath.Join(root, "dist", "nested", "file.txt"), content, 0o644); err != nil {
		t.Fatal(err)
	}

	size, digest, err := SumFile(root, "dist", "dist/nested/file.txt")
	if err != nil {
		t.Fatalf("nested file rejected: %v", err)
	}
	if size != int64(len(content)) || digest != fmt.Sprintf("%x", sha256.Sum256(content)) {
		t.Fatalf("unexpected result: size=%d digest=%q", size, digest)
	}

	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"dist/../outside.txt",
		"../outside.txt",
		"/etc/passwd",
		`dist\nested\file.txt`,
		"other/file.txt",
	} {
		t.Run(path, func(t *testing.T) {
			if _, _, err := SumFile(root, "dist", path); err == nil {
				t.Fatal("SumFile accepted path outside the allowed directory")
			}
		})
	}

	if err := os.Symlink(outside, filepath.Join(root, "dist", "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, err := SumFile(root, "dist", "dist/link.txt"); err == nil {
		t.Fatal("SumFile accepted symlink")
	}
}

func TestSumFileRejectsUnsafeDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", "file.txt"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{"", ".", "../dist", "/dist", `dist\\child`} {
		t.Run(directory, func(t *testing.T) {
			if _, _, err := SumFile(root, directory, directory+"/file.txt"); err == nil {
				t.Fatal("SumFile accepted unsafe directory")
			}
		})
	}

	if err := os.Symlink("dist", filepath.Join(root, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, err := SumFile(root, "alias", "alias/file.txt"); err == nil {
		t.Fatal("SumFile accepted symlinked directory")
	}
}
