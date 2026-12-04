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
