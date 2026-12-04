package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadPrefersDedicatedConfig(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\nname: dedicated\n")
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 2\n  name: organization\n")
	writeConfig(t, dir, "out.yaml", "outgit:\n  version: 3\n  name: short\n")

	got, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "dedicated" || got.Version != 1 {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadFallsThroughAbsentDedicated(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 2\n  name: organization\n")

	got, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "organization" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadFallsThroughUnifiedWithoutSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outrelease:\n  version: 1\n")
	writeConfig(t, dir, "out.yaml", "outgit:\n  version: 2\n  name: short\n")

	got, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "short" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadRejectsMalformedUnifiedBeforeFallback(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit: [\n")
	writeConfig(t, dir, "out.yaml", "outgit:\n  version: 2\n  name: short\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadRejectsInvalidSectionBeforeFallback(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: not-an-int\n")
	writeConfig(t, dir, "out.yaml", "outgit:\n  version: 2\n  name: short\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadRejectsExistingMalformedDedicated(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: [\n")
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 2\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outgit.yaml"))
}

func TestResolveUsesRelativeExplicitPath(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "custom.yaml", "version: 1\nname: relative\n")
	source, err := Resolve(Options{CWD: dir, Path: "custom.yaml", Tool: "outgit"})
	if err != nil || source.Path != filepath.Join(dir, "custom.yaml") {
		t.Fatalf("source=%#v err=%v", source, err)
	}
}

func TestResolveReportsWorkingDirectoryFailure(t *testing.T) {
	original := getwd
	getwd = func() (string, error) { return "", errors.New("getwd unavailable") }
	t.Cleanup(func() { getwd = original })
	_, err := Resolve(Options{Tool: "outgit"})
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveExplicitAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outgit.yaml")
	writeConfig(t, dir, "outgit.yaml", "version: 1\nname: absolute\n")
	source, err := Resolve(Options{Path: path, Tool: "outgit"})
	if err != nil || source.Path != path || string(source.Section) != "version: 1\nname: absolute\n" {
		t.Fatalf("source=%#v err=%v", source, err)
	}
}

func TestResolveRejectsDirectoryCandidate(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "outgit.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(Options{CWD: dir, Tool: "outgit"})
	assertConfigError(t, err, filepath.Join(dir, "outgit.yaml"))
	if errors.Is(err, ErrNotFound) {
		t.Fatalf("directory error was treated as not found: %v", err)
	}
}

func TestResolveRejectsMalformedDedicatedStructure(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\nversion: 2\n")
	_, err := Resolve(Options{CWD: dir, Tool: "outgit"})
	assertConfigError(t, err, filepath.Join(dir, "outgit.yaml"))
}

func TestResolveRejectsInvalidSecondDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\n---\n[\n")
	_, err := Resolve(Options{CWD: dir, Tool: "outgit"})
	assertConfigError(t, err, filepath.Join(dir, "outgit.yaml"))
}

func TestLoadExplicitPathOverridesDiscovery(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\nname: discovered\n")
	path := filepath.Join(dir, "other.yaml")
	writeConfig(t, dir, "other.yaml", "version: 2\nname: explicit\n")

	got, err := Load[sample](Options{CWD: dir, Path: path, Tool: "outgit"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "explicit" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadExplicitPathMissingIsNotFound(t *testing.T) {
	_, err := Load[sample](Options{Path: "/missing/outgit.yaml", Tool: "outgit"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadNotFound(t *testing.T) {
	_, err := Load[sample](Options{CWD: t.TempDir(), Tool: "outgit"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveSectionIsToolSection(t *testing.T) {
	dir := t.TempDir()
	dedicated := []byte("version: 1\nname: dedicated\n")
	writeConfig(t, dir, "outgit.yaml", string(dedicated))
	source, err := Resolve(Options{CWD: dir, Tool: "outgit"})
	if err != nil {
		t.Fatal(err)
	}
	if string(source.Section) != string(dedicated) {
		t.Fatalf("dedicated section = %q", source.Section)
	}

	if err := os.Remove(filepath.Join(dir, "outgit.yaml")); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 2\n  name: unified\noutrelease:\n  version: 9\n")
	source, err = Resolve(Options{CWD: dir, Tool: "outgit"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source.Section), "name: unified") || strings.Contains(string(source.Section), "outrelease") {
		t.Fatalf("unified section = %q", source.Section)
	}
}

func TestLoadDoesNotSearchParents(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, parent, "outgit.yaml", "version: 1\n")
	_, err := Load[sample](Options{CWD: child, Tool: "outgit"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadExplicitUnifiedAlwaysSelectsSection(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"outelier.yaml", "out.yaml"} {
		writeConfig(t, dir, name, "outgit:\n  version: 1\n  name: selected\noutrelease:\n  version: 2\n")
		got, err := Load[sample](Options{Path: filepath.Join(dir, name), Tool: "outgit"}, valid)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "selected" {
			t.Fatalf("%s: got %#v", name, got)
		}
	}
	writeConfig(t, dir, "outgit.yaml", "version: 3\nname: dedicated\n")
	got, err := Load[sample](Options{Path: filepath.Join(dir, "outgit.yaml"), Tool: "outgit"}, valid)
	if err != nil || got.Name != "dedicated" {
		t.Fatalf("dedicated: %#v, %v", got, err)
	}
}

func TestLoadRejectsDuplicateUnifiedKey(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 1\noutgit:\n  version: 2\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadRejectsWrongUnifiedShape(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "- outgit\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadRejectsExtraUnifiedDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 1\n---\noutgit:\n  version: 2\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadReportsUnifiedMarshalFailure(t *testing.T) {
	original := marshalYAML
	marshalYAML = func(any) ([]byte, error) { return nil, errors.New("serialization failed") }
	t.Cleanup(func() { marshalYAML = original })
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 1\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if strings.Contains(err.Error(), "serialization failed") {
		t.Fatalf("error leaked serialization detail: %v", err)
	}
}

func TestLoadRejectsNullUnifiedSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit: null\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadExplicitUnifiedMissingSectionIsNotFound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outelier.yaml")
	writeConfig(t, dir, "outelier.yaml", "outrelease:\n  version: 1\n")
	_, err := Load[sample](Options{Path: path, Tool: "outgit"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}
