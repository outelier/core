package dist

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateNameRules(t *testing.T) {
	valid := []string{"hello.txt", "two words.txt", "café", ".outrelease", ".notes.md", strings.Repeat("a", 255)}
	for _, name := range valid {
		if err := validateName(name); err != nil {
			t.Errorf("validateName(%q): %v", name, err)
		}
	}
	invalid := []string{"", ".", "..", "...", ".hidden.", " .hidden", ".hidden ", "a/b", "a\\b", " lead", "trail ", "a.", "bad:name", "x\x00", "x\u0085", string([]byte{0xff})}
	for _, name := range invalid {
		if err := validateName(name); err == nil {
			t.Errorf("validateName(%q) accepted", name)
		}
	}
	for _, device := range []string{"CON.txt", "con.foo.bar", "COM1", "com9.log", "COM¹.txt", "COM²", "COM³", "LPT¹", "LPT².log", "LPT³", "CONIN$", "CONOUT$.txt", "PRN.any"} {
		if err := validateName(device); err == nil {
			t.Errorf("validateName(%q) accepted reserved device alias", device)
		}
	}
	for _, punctuation := range []string{"<", ">", ":", "\"", "/", "\\", "|", "?", "*"} {
		if err := validateName("a" + punctuation + "b"); err == nil {
			t.Errorf("validateName accepted reserved punctuation %q", punctuation)
		}
	}
	if err := validateName(strings.Repeat("a", 256)); err == nil {
		t.Fatal("validateName accepted a name over 255 bytes")
	}
	if foldName("Straße") != foldName("straße") || foldName("K") != foldName("K") {
		t.Fatal("foldName does not apply Unicode simple case folding")
	}
}

func TestArchiveNamesRejectUnicodeNormalizationCollisions(t *testing.T) {
	var paths archivePathSet
	if err := paths.add("café.txt"); err != nil {
		t.Fatal(err)
	}
	if err := paths.add("cafe\u0301.txt"); err == nil {
		t.Fatal("canonically equivalent archive names were accepted")
	}
}

func TestValidateSlashPathBoundariesAndNesting(t *testing.T) {
	path1024 := strings.Join([]string{strings.Repeat("a", 204), strings.Repeat("b", 204), strings.Repeat("c", 204), strings.Repeat("d", 204), strings.Repeat("e", 204)}, "/")
	if len(path1024) != 1024 {
		t.Fatalf("test path length = %d", len(path1024))
	}
	for _, path := range []string{path1024, "build/linux/tool", ".outrelease/artifacts/app.tar.gz", ".outrelease/notes.md", "nested/.hidden/file"} {
		if err := validateSlashPath(path); err != nil {
			t.Errorf("validateSlashPath(%q): %v", path, err)
		}
	}
	if err := validateSlashPath(path1024 + "x"); err == nil {
		t.Fatal("validateSlashPath accepted a path over 1024 bytes")
	}
	for _, path := range []string{"", "/root", "a//b", "a/./b", "a/../b", "./outrelease/notes.md", ".outrelease/./notes.md", ".outrelease/../notes.md", ".outrelease/notes.md/", "a\\b", "C:/b"} {
		if err := validateSlashPath(path); err == nil {
			t.Errorf("validateSlashPath(%q) accepted unsafe path", path)
		}
	}
}

func TestValidateManifestRejectsInvalidNameWithValidPath(t *testing.T) {
	m := Manifest{SchemaVersion: 1, Version: "1.2.3", Artifacts: []Artifact{{
		Name: "CON.txt", Path: "dist/CON.txt", Format: "raw", SHA256: strings.Repeat("a", 64), Size: 0,
	}}}
	if err := validateManifest(m); err == nil {
		t.Fatal("validateManifest accepted an invalid name with otherwise valid fields and path")
	}
}

func TestValidateManifestRules(t *testing.T) {
	osName, arch := "linux", "amd64"
	m := Manifest{SchemaVersion: 1, Version: "1.2.3", Artifacts: []Artifact{{
		Name: "tool.tar.gz", Path: "dist/tool.tar.gz", Format: "tar.gz", SHA256: strings.Repeat("a", 64), OS: &osName, Arch: &arch,
	}}}
	if err := validateManifest(m); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"raw", "tar.gz", "zip"} {
		m.Artifacts[0].Format = format
		if err := validateManifest(m); err != nil {
			t.Errorf("format %q: %v", format, err)
		}
	}
	bad := m
	bad.SchemaVersion = 2
	if err := validateManifest(bad); err == nil {
		t.Fatal("manifest accepted unsupported schema")
	}
	bad.SchemaVersion = 1
	bad.Version = ""
	if err := validateManifest(bad); err == nil {
		t.Fatal("manifest accepted empty version")
	}
	bad.Version = "1.2.3"
	bad.Artifacts[0].Path = "../tool.tar.gz"
	if err := validateManifest(bad); err == nil {
		t.Fatal("manifest accepted unsafe path")
	}
	m.Artifacts[0].Format = "tar.gz"
	m.Artifacts[0].Path = "dist/other.tar.gz"
	if err := validateManifest(m); err == nil {
		t.Fatal("manifest accepted a path whose basename differs from Name")
	}

	m.Artifacts[0].Path = "build/linux/tool.tar.gz"
	m.Artifacts[0].Name = "tool.tar.gz"
	m.Artifacts = append(m.Artifacts, Artifact{Name: "K", Path: "build/linux/K", Format: "raw", SHA256: strings.Repeat("b", 64), Size: 0})
	m.Artifacts[0].Name = "K"
	m.Artifacts[0].Path = "build/linux/K"
	if err := validateManifest(m); err == nil {
		t.Fatal("manifest accepted Unicode case-fold collision")
	}

	artifactBad := m
	artifactBad.Artifacts = m.Artifacts[:1]
	artifactBad.Artifacts[0].Path = "build/linux/K"
	artifactBad.Artifacts[0].Format = "tgz"
	if err := validateManifest(artifactBad); err == nil {
		t.Fatal("manifest accepted invalid format")
	}
	artifactBad.Artifacts[0].Format = "raw"
	artifactBad.Artifacts[0].SHA256 = strings.Repeat("A", 64)
	if err := validateManifest(artifactBad); err == nil {
		t.Fatal("manifest accepted non-lowercase hash")
	}
	artifactBad.Artifacts[0].SHA256 = strings.Repeat("a", 64)
	artifactBad.Artifacts[0].Size = -1
	if err := validateManifest(artifactBad); err == nil {
		t.Fatal("manifest accepted negative size")
	}
	artifactBad.Artifacts[0].Size = 0
	artifactBad.Artifacts[0].OS = &osName
	artifactBad.Artifacts[0].Arch = nil
	if err := validateManifest(artifactBad); err == nil {
		t.Fatal("manifest accepted a mixed platform pair")
	}
	artifactBad.Artifacts[0].OS = &osName
	artifactBad.Artifacts[0].Arch = &arch
	*artifactBad.Artifacts[0].OS = ""
	if err := validateManifest(artifactBad); err == nil {
		t.Fatal("manifest accepted an empty platform value")
	}
}

func TestManifestCodecsRejectUnicodeNormalizationCollisions(t *testing.T) {
	cases := []struct {
		name   string
		first  string
		second string
	}{
		{"composed_decomposed", "café.txt", "cafe\u0301.txt"},
		{"casefold_composed_decomposed", "CAFÉ.txt", "cafe\u0301.txt"},
		{"multi_mark_composed_decomposed", "Ångström.txt", "A\u030Angstro\u0308m.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest := Manifest{SchemaVersion: 1, Version: "1.0.0", Artifacts: []Artifact{
				{Name: tc.first, Path: "dist/" + tc.first, Format: "raw", SHA256: strings.Repeat("a", 64)},
				{Name: tc.second, Path: "dist/" + tc.second, Format: "raw", SHA256: strings.Repeat("b", 64)},
			}}
			var output strings.Builder
			if err := WriteManifest(&output, manifest); err == nil {
				t.Fatalf("WriteManifest accepted %q and %q", tc.first, tc.second)
			}
			if output.Len() != 0 {
				t.Fatalf("writer received %d bytes before collision validation", output.Len())
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ReadManifest(strings.NewReader(string(raw))); err == nil {
				t.Fatalf("ReadManifest accepted %q and %q", tc.first, tc.second)
			}
		})
	}
}

func TestManifestCodecsAllowUnicodeNormalizationDistinctNames(t *testing.T) {
	names := []string{
		"café.txt",
		"cafe.txt",
		"cafè.txt",
		"cafe\u0301.log",
		"Ångström.txt",
		"Angstrom.txt",
		"A\u030Angstro\u0308m.log",
	}
	artifacts := make([]Artifact, len(names))
	for i, name := range names {
		artifacts[i] = Artifact{
			Name:   name,
			Path:   "dist/" + name,
			Format: "raw",
			SHA256: strings.Repeat("abcdef0123456789"[i:i+1], 64),
			Size:   int64(i),
		}
	}
	manifest := Manifest{SchemaVersion: 1, Version: "1.0.0", Artifacts: artifacts}
	var output strings.Builder
	if err := WriteManifest(&output, manifest); err != nil {
		t.Fatal(err)
	}
	got, err := ReadManifest(strings.NewReader(output.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Artifacts) != len(names) {
		t.Fatalf("round trip artifact count = %d, want %d", len(got.Artifacts), len(names))
	}
	seen := make(map[string]bool, len(names))
	for _, artifact := range got.Artifacts {
		seen[artifact.Name] = true
		if artifact.Path != "dist/"+artifact.Name {
			t.Fatalf("artifact path = %q, want %q", artifact.Path, "dist/"+artifact.Name)
		}
	}
	for _, name := range names {
		if !seen[name] {
			t.Fatalf("manifest is missing %q", name)
		}
	}
}

func TestManifestRoundTripAndChecksums(t *testing.T) {
	m := Manifest{SchemaVersion: 1, Version: "1.0.0", Artifacts: []Artifact{{Name: "b", Path: "dist/b", Format: "raw", SHA256: strings.Repeat("b", 64), Size: 2}, {Name: "a", Path: "dist/a", Format: "raw", SHA256: strings.Repeat("a", 64), Size: 1}}}
	var manifest strings.Builder
	if err := WriteManifest(&manifest, m); err != nil {
		t.Fatal(err)
	}
	got, err := ReadManifest(strings.NewReader(manifest.String()))
	if err != nil {
		t.Fatal(err)
	}
	if got.Artifacts[0].Name != "a" {
		t.Fatalf("manifest not sorted: %#v", got.Artifacts)
	}
	var checksums strings.Builder
	if err := WriteChecksums(&checksums, m.Artifacts); err != nil {
		t.Fatal(err)
	}
	parsed, err := ReadChecksums(strings.NewReader(checksums.String()))
	if err != nil || parsed["a"] != strings.Repeat("a", 64) {
		t.Fatalf("checksums: %#v %v", parsed, err)
	}
}
