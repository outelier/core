package dist

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const frozenDigestV1 = "5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"

func frozenManifestV1() Manifest {
	return Manifest{SchemaVersion: 1, Version: "1.2.0", Artifacts: []Artifact{{
		Name: "hello.txt", Path: "dist/hello.txt", Format: "raw", SHA256: frozenDigestV1, Size: 6,
	}}}
}

func readFixtureV1(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "v1", "dist", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWriteOutputMatchesFrozenFixture(t *testing.T) {
	m := frozenManifestV1()
	var out bytes.Buffer
	if err := WriteManifest(&out, m); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), readFixtureV1(t, "artifacts.json")) {
		t.Fatalf("manifest drift:\n%s", &out)
	}
	out.Reset()
	if err := WriteChecksums(&out, m.Artifacts); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), readFixtureV1(t, "checksums.txt")) {
		t.Fatalf("checksum drift:\n%s", &out)
	}
}

func TestCanonicalFixtureV1(t *testing.T) {
	payload := readFixtureV1(t, "hello.txt")
	if string(payload) != "hello\n" || len(payload) != 6 || fmt.Sprintf("%x", sha256.Sum256(payload)) != frozenDigestV1 {
		t.Fatalf("invalid fixture payload: %q", payload)
	}
	checksums := readFixtureV1(t, "checksums.txt")
	if string(checksums) != frozenDigestV1+"  hello.txt\n" {
		t.Fatalf("invalid fixture checksum bytes: %q", checksums)
	}
	decodedChecksums, err := ReadChecksums(bytes.NewReader(checksums))
	if err != nil || !reflect.DeepEqual(decodedChecksums, map[string]string{"hello.txt": frozenDigestV1}) {
		t.Fatalf("checksums = %v, error = %v", decodedChecksums, err)
	}
	m, err := ReadManifest(bytes.NewReader(readFixtureV1(t, "artifacts.json")))
	if err != nil || !reflect.DeepEqual(m, frozenManifestV1()) {
		t.Fatalf("manifest = %#v, error = %v", m, err)
	}
	if err := Verify(filepath.Join("testdata", "v1"), "dist", m); err != nil {
		t.Fatal(err)
	}
}
