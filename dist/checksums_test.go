package dist

import (
	"bytes"
	"strings"
	"testing"
)

func TestChecksumsExactTwoSpacesSortedAndLF(t *testing.T) {
	artifacts := []Artifact{
		{Name: "z name", SHA256: strings.Repeat("b", 64)},
		{Name: "a.txt", SHA256: strings.Repeat("a", 64)},
	}
	var output bytes.Buffer
	if err := WriteChecksums(&output, artifacts); err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("a", 64) + "  a.txt\n" + strings.Repeat("b", 64) + "  z name\n"
	if output.String() != want {
		t.Fatalf("got %q, want %q", output.String(), want)
	}
	got, err := ReadChecksums(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got["z name"] != strings.Repeat("b", 64) || got["a.txt"] != strings.Repeat("a", 64) {
		t.Fatalf("round trip mismatch: %#v", got)
	}
	for _, invalid := range []string{
		"x\n",
		strings.Repeat("a", 64) + " a.txt\n",
		strings.Repeat("a", 64) + "   a.txt\n",
		strings.Repeat("A", 64) + "  a.txt\n",
		strings.Repeat("a", 63) + "  a.txt\n",
		strings.Repeat("a", 64) + "  a.txt",
		strings.Repeat("b", 64) + "  z.txt\n" + strings.Repeat("a", 64) + "  a.txt\n",
		strings.Repeat("a", 64) + "  a.txt\n" + strings.Repeat("b", 64) + "  A.txt\n",
		strings.Repeat("a", 64) + "  A\n" + strings.Repeat("b", 64) + "  a\n",
		strings.Repeat("a", 64) + "  K\n" + strings.Repeat("b", 64) + "  K\n",
	} {
		if _, err := ReadChecksums(strings.NewReader(invalid)); err == nil {
			t.Fatalf("accepted invalid checksum bytes: %q", invalid)
		}
	}
}

func TestWriteChecksumsEmitsArtifactNameNotPath(t *testing.T) {
	artifacts := []Artifact{
		{Name: "hello.txt", Path: "dist/hello.txt", SHA256: strings.Repeat("a", 64)},
		{Name: "nested/other.txt", Path: "../not-used/other.txt", SHA256: strings.Repeat("b", 64)},
	}
	var output bytes.Buffer
	if err := WriteChecksums(&output, artifacts); err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("a", 64) + "  hello.txt\n" + strings.Repeat("b", 64) + "  nested/other.txt\n"
	if output.String() != want {
		t.Fatalf("got %q, want %q", output.String(), want)
	}
	got, err := ReadChecksums(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(artifacts) {
		t.Fatalf("round trip size = %d, want %d", len(got), len(artifacts))
	}
	for _, artifact := range artifacts {
		if got[artifact.Name] != artifact.SHA256 {
			t.Fatalf("round trip %q = %q, want %q", artifact.Name, got[artifact.Name], artifact.SHA256)
		}
		if _, ok := got[artifact.Path]; ok {
			t.Fatalf("checksum record used path %q instead of name %q", artifact.Path, artifact.Name)
		}
	}
}

func TestWriteChecksumsValidatesBeforeWriting(t *testing.T) {
	cases := [][]Artifact{
		{{Name: "", SHA256: strings.Repeat("a", 64)}},
		{{Name: "a", SHA256: "bad"}},
		{{Name: "a", SHA256: strings.Repeat("a", 64)}, {Name: "A", SHA256: strings.Repeat("b", 64)}},
	}
	for _, artifacts := range cases {
		var output bytes.Buffer
		if err := WriteChecksums(&output, artifacts); err == nil {
			t.Fatal("expected checksum validation failure")
		}
		if output.Len() != 0 {
			t.Fatalf("writer received %d bytes before validation", output.Len())
		}
	}
}

func TestReadChecksumsAcceptsEmptyReader(t *testing.T) {
	got, err := ReadChecksums(strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("empty checksum input = %#v", got)
	}
}

func TestChecksumsCodecPropagatesReaderWriterErrors(t *testing.T) {
	artifact := Artifact{Name: "a", SHA256: strings.Repeat("a", 64)}
	if err := WriteChecksums(errorWriter{}, []Artifact{artifact}); err == nil {
		t.Fatal("expected writer error")
	}
	if _, err := ReadChecksums(errorReader{}); err == nil {
		t.Fatal("expected reader error")
	}
	if err := WriteChecksums(shortWriter{}, []Artifact{artifact}); err == nil {
		t.Fatal("expected short writer error")
	}
}

func TestChecksumsNestedPathsSortAndRoundTrip(t *testing.T) {
	artifacts := []Artifact{
		{Name: "sub/b.sig", SHA256: strings.Repeat("d", 64)},
		{Name: "a.txt", SHA256: strings.Repeat("a", 64)},
		{Name: "sub/deep/z.sig", SHA256: strings.Repeat("c", 64)},
		{Name: "sub/a.sig", SHA256: strings.Repeat("b", 64)},
	}
	var output bytes.Buffer
	if err := WriteChecksums(&output, artifacts); err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("a", 64) + "  a.txt\n" +
		strings.Repeat("b", 64) + "  sub/a.sig\n" +
		strings.Repeat("d", 64) + "  sub/b.sig\n" +
		strings.Repeat("c", 64) + "  sub/deep/z.sig\n"
	if output.String() != want {
		t.Fatalf("got %q, want %q", output.String(), want)
	}
	got, err := ReadChecksums(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(artifacts) {
		t.Fatalf("round trip size = %d, want %d", len(got), len(artifacts))
	}
	for _, artifact := range artifacts {
		if got[artifact.Name] != artifact.SHA256 {
			t.Fatalf("round trip %q = %q, want %q", artifact.Name, got[artifact.Name], artifact.SHA256)
		}
	}
}

func TestChecksumsRejectUnsafePaths(t *testing.T) {
	for _, name := range []string{"../a", "sub/../a", "/abs", "sub//a", "sub/", "sub\\a", "./a", "sub/./a", "a\x00b"} {
		artifact := Artifact{Name: name, SHA256: strings.Repeat("a", 64)}
		var output bytes.Buffer
		if err := WriteChecksums(&output, []Artifact{artifact}); err == nil {
			t.Fatalf("WriteChecksums accepted unsafe path %q", name)
		}
		if output.Len() != 0 {
			t.Fatalf("writer received %d bytes for unsafe path %q before validation", output.Len(), name)
		}
		input := strings.Repeat("a", 64) + "  " + name + "\n"
		if _, err := ReadChecksums(strings.NewReader(input)); err == nil {
			t.Fatalf("ReadChecksums accepted unsafe path %q", name)
		}
	}
}

func TestChecksumsRejectNestedCaseFoldCollisions(t *testing.T) {
	cases := [][]Artifact{
		{
			{Name: "sub/A.txt", SHA256: strings.Repeat("a", 64)},
			{Name: "sub/a.txt", SHA256: strings.Repeat("b", 64)},
		},
		{
			{Name: "dir/K", SHA256: strings.Repeat("a", 64)},
			{Name: "dir/K", SHA256: strings.Repeat("b", 64)},
		},
	}
	for _, artifacts := range cases {
		var output bytes.Buffer
		if err := WriteChecksums(&output, artifacts); err == nil {
			t.Fatalf("WriteChecksums accepted colliding paths %q and %q", artifacts[0].Name, artifacts[1].Name)
		}
		if output.Len() != 0 {
			t.Fatalf("writer received %d bytes before collision validation", output.Len())
		}
		input := artifacts[0].SHA256 + "  " + artifacts[0].Name + "\n" + artifacts[1].SHA256 + "  " + artifacts[1].Name + "\n"
		if _, err := ReadChecksums(strings.NewReader(input)); err == nil {
			t.Fatalf("ReadChecksums accepted colliding paths %q and %q", artifacts[0].Name, artifacts[1].Name)
		}
	}
}

func TestChecksumsRejectUnicodeNormalizationCollisions(t *testing.T) {
	cases := []struct {
		name   string
		first  string
		second string
	}{
		{"composed_decomposed", "café.txt", "cafe\u0301.txt"},
		{"casefold_composed_decomposed", "CAFÉ.txt", "cafe\u0301.txt"},
		{"multi_mark_composed_decomposed", "Ångström.txt", "A\u030Angstro\u0308m.txt"},
		{"nested_composed_decomposed", "dir/café.txt", "dir/cafe\u0301.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			artifacts := []Artifact{
				{Name: tc.first, SHA256: strings.Repeat("a", 64)},
				{Name: tc.second, SHA256: strings.Repeat("b", 64)},
			}
			var output bytes.Buffer
			if err := WriteChecksums(&output, artifacts); err == nil {
				t.Fatalf("WriteChecksums accepted %q and %q", tc.first, tc.second)
			}
			if output.Len() != 0 {
				t.Fatalf("writer received %d bytes before collision validation", output.Len())
			}
			first, second := tc.first, tc.second
			if first > second {
				first, second = second, first
			}
			input := strings.Repeat("a", 64) + "  " + first + "\n" + strings.Repeat("b", 64) + "  " + second + "\n"
			if _, err := ReadChecksums(strings.NewReader(input)); err == nil {
				t.Fatalf("ReadChecksums accepted %q and %q", tc.first, tc.second)
			}
		})
	}
}

func TestChecksumsAllowUnicodeNormalizationDistinctNames(t *testing.T) {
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
		artifacts[i] = Artifact{Name: name, SHA256: strings.Repeat("abcdef0123456789"[i:i+1], 64)}
	}
	var output bytes.Buffer
	if err := WriteChecksums(&output, artifacts); err != nil {
		t.Fatal(err)
	}
	got, err := ReadChecksums(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(names) {
		t.Fatalf("round trip size = %d, want %d", len(got), len(names))
	}
	for _, artifact := range artifacts {
		if got[artifact.Name] != artifact.SHA256 {
			t.Fatalf("round trip %q = %q, want %q", artifact.Name, got[artifact.Name], artifact.SHA256)
		}
	}
}

func TestChecksumsAllowInteriorSpaces(t *testing.T) {
	name := "file with two  spaces.txt"
	artifact := Artifact{Name: name, SHA256: strings.Repeat("a", 64)}
	var output bytes.Buffer
	if err := WriteChecksums(&output, []Artifact{artifact}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadChecksums(bytes.NewReader(output.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got[name] != artifact.SHA256 {
		t.Fatalf("interior spaces were not preserved: %#v", got)
	}
}
