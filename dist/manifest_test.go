package dist

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestWriteManifestUsesSection53ShapeAndCWDRelativePaths(t *testing.T) {
	osName, arch := "linux", "amd64"
	manifest := Manifest{SchemaVersion: 1, Version: "1.2.0", Artifacts: []Artifact{
		{Name: "z file", Path: "dist/z file", Format: "raw", SHA256: strings.Repeat("b", 64), OS: &osName, Arch: &arch, Size: 2},
		{Name: "a.txt", Path: "dist/a.txt", Format: "raw", SHA256: strings.Repeat("a", 64), Size: 1},
	}}
	var got bytes.Buffer
	if err := WriteManifest(&got, manifest); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"schema_version\": 1,\n  \"version\": \"1.2.0\",\n  \"artifacts\": [\n    {\n      \"name\": \"a.txt\",\n      \"path\": \"dist/a.txt\",\n      \"format\": \"raw\",\n      \"sha256\": \"" + strings.Repeat("a", 64) + "\",\n      \"os\": null,\n      \"arch\": null,\n      \"size\": 1\n    },\n    {\n      \"name\": \"z file\",\n      \"path\": \"dist/z file\",\n      \"format\": \"raw\",\n      \"sha256\": \"" + strings.Repeat("b", 64) + "\",\n      \"os\": \"linux\",\n      \"arch\": \"amd64\",\n      \"size\": 2\n    }\n  ]\n}\n"
	if got.String() != want {
		t.Fatalf("manifest bytes differ\n got: %q\nwant: %q", got.String(), want)
	}
	if manifest.Artifacts[0].Name != "z file" {
		t.Fatal("WriteManifest mutated caller artifact order")
	}

	var empty bytes.Buffer
	if err := WriteManifest(&empty, Manifest{SchemaVersion: 1, Version: "1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(empty.String(), "  \"artifacts\": []\n") {
		t.Fatalf("nil artifacts were not canonicalized to []: %q", empty.String())
	}
	if _, err := ReadManifest(bytes.NewReader(empty.Bytes())); err != nil {
		t.Fatal(err)
	}
}

func TestWriteManifestValidatesBeforeWriting(t *testing.T) {
	cases := []Manifest{
		{SchemaVersion: 1, Version: "v", Artifacts: []Artifact{{Name: "x", Path: "dist/x", Format: "bad", SHA256: strings.Repeat("a", 64)}}},
		{SchemaVersion: 1, Version: "v", Artifacts: []Artifact{{Name: "x", Path: "dist/x", Format: "raw", SHA256: strings.Repeat("a", 64), OS: stringPtr("linux")}}},
		{SchemaVersion: 1, Version: "v", Artifacts: []Artifact{{Name: "x", Path: "dist/x", Format: "raw", SHA256: "bad", Size: -1}}},
		{SchemaVersion: 1, Version: "v", Artifacts: []Artifact{{Name: "x", Path: "../x", Format: "raw", SHA256: strings.Repeat("a", 64)}}},
	}
	for _, manifest := range cases {
		var got bytes.Buffer
		if err := WriteManifest(&got, manifest); err == nil {
			t.Fatal("expected validation error")
		}
		if got.Len() != 0 {
			t.Fatalf("writer received %d bytes before validation", got.Len())
		}
	}
}

func TestManifestRoundTripIsStrict(t *testing.T) {
	valid := `{"schema_version":1,"version":"1","artifacts":[]}`
	bad := []string{
		`{`,
		`{"schema_version":`,
		`{"schema_version":1`,
		`{"schema_version":1,"version":"1","artifacts":[]`,
		`{"schema_version":1,"version":"1","artifacts":[]]`,
		valid + `}`,
		`{"schema_version":1,"version":"1"}`,
		`{"schema_version":1,"version":"1","artifacts":[],"extra":1}`,
		`{"schema_version":1,"Schema_Version":1,"version":"1","artifacts":[]}`,
		`{"schema_version":1,"version":"1","Artifacts":[]}`,
		`{"schema_version":1,"version":"1","artifacts":[{"name":"x","Name":"x","path":"dist/x","format":"raw","sha256":"` + strings.Repeat("a", 64) + `","os":null,"arch":null,"size":0}]}`,
		`{"schema_version":1,"version":"1","version":"2","artifacts":[]}`,
		valid + ` {}`,
		`{"schema_version":2,"version":"1","artifacts":[]}`,
		`{"schema_version":1,"version":"","artifacts":[]}`,
		`{"schema_version":1,"version":"1","artifacts":null}`,
		`{"schema_version":"1","version":"1","artifacts":[]}`,
		`{"schema_version":1,"version":1,"artifacts":[]}`,
		`{"schema_version":1,"version":"1","artifacts":{}}`,
		`{"schema_version":1,"version":"1","artifacts":[null]}`,
		`{"schema_version":1,"version":"1","artifacts":[{"name":1,"path":"dist/x","format":"raw","sha256":"` + strings.Repeat("a", 64) + `","os":null,"arch":null,"size":1}]}`,
		`{"schema_version":1,"version":"1","artifacts":[{"name":"x","path":"dist/x","format":"raw","sha256":"` + strings.Repeat("a", 64) + `","os":"linux","arch":null,"size":1}]}`,
	}
	if _, err := ReadManifest(strings.NewReader(valid)); err != nil {
		t.Fatal(err)
	}
	for _, input := range bad {
		if _, err := ReadManifest(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted invalid manifest: %s", input)
		}
	}
}

func TestReadManifestRejectsMissingRequiredKeys(t *testing.T) {
	hash := strings.Repeat("a", 64)
	manifestWithArtifact := func(artifact string) string {
		return `{"schema_version":1,"version":"1","artifacts":[` + artifact + `]}`
	}
	cases := []struct {
		name  string
		input string
	}{
		{"missing schema_version", `{"version":"1","artifacts":[]}`},
		{"missing version", `{"schema_version":1,"artifacts":[]}`},
		{"missing artifacts", `{"schema_version":1,"version":"1"}`},
		{"missing name", manifestWithArtifact(`{"path":"dist/x","format":"raw","sha256":"` + hash + `","os":null,"arch":null,"size":1}`)},
		{"missing path", manifestWithArtifact(`{"name":"x","format":"raw","sha256":"` + hash + `","os":null,"arch":null,"size":1}`)},
		{"missing format", manifestWithArtifact(`{"name":"x","path":"dist/x","sha256":"` + hash + `","os":null,"arch":null,"size":1}`)},
		{"missing sha256", manifestWithArtifact(`{"name":"x","path":"dist/x","format":"raw","os":null,"arch":null,"size":1}`)},
		{"missing os", manifestWithArtifact(`{"name":"x","path":"dist/x","format":"raw","sha256":"` + hash + `","arch":null,"size":1}`)},
		{"missing arch", manifestWithArtifact(`{"name":"x","path":"dist/x","format":"raw","sha256":"` + hash + `","os":null,"size":1}`)},
		{"missing size", manifestWithArtifact(`{"name":"x","path":"dist/x","format":"raw","sha256":"` + hash + `","os":null,"arch":null}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadManifest(strings.NewReader(tc.input)); err == nil {
				t.Fatalf("accepted manifest with %s: %s", tc.name, tc.input)
			}
		})
	}
}

func TestReadManifestAcceptsExplicitNullPlatformPair(t *testing.T) {
	input := `{"schema_version":1,"version":"1","artifacts":[{"name":"x","path":"dist/x","format":"raw","sha256":"` + strings.Repeat("a", 64) + `","os":null,"arch":null,"size":1}]}`
	manifest, err := ReadManifest(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Artifacts) != 1 {
		t.Fatalf("artifact count = %d, want 1", len(manifest.Artifacts))
	}
	if manifest.Artifacts[0].OS != nil || manifest.Artifacts[0].Arch != nil {
		t.Fatalf("explicit null platform pair decoded as os=%v arch=%v", manifest.Artifacts[0].OS, manifest.Artifacts[0].Arch)
	}
}

func TestReadWriteAgreeOnEnumsAndPairing(t *testing.T) {
	for _, format := range []string{"raw", "tar.gz", "zip"} {
		manifest := Manifest{SchemaVersion: 1, Version: "1", Artifacts: []Artifact{{Name: "x", Path: "dist/x", Format: format, SHA256: strings.Repeat("a", 64)}}}
		var encoded bytes.Buffer
		if err := WriteManifest(&encoded, manifest); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadManifest(bytes.NewReader(encoded.Bytes())); err != nil {
			t.Fatal(err)
		}
	}
	invalid := Manifest{SchemaVersion: 1, Version: "1", Artifacts: []Artifact{{Name: "x", Path: "dist/x", Format: "unknown", SHA256: strings.Repeat("a", 64)}}}
	var encoded bytes.Buffer
	if err := WriteManifest(&encoded, invalid); err == nil || encoded.Len() != 0 {
		t.Fatal("unknown format was not rejected before writing")
	}
	mixed := Manifest{SchemaVersion: 1, Version: "1", Artifacts: []Artifact{{Name: "x", Path: "dist/x", Format: "raw", SHA256: strings.Repeat("a", 64), OS: stringPtr("linux")}}}
	encoded.Reset()
	if err := WriteManifest(&encoded, mixed); err == nil || encoded.Len() != 0 {
		t.Fatal("mixed platform pair was not rejected before writing")
	}
	if _, err := ReadManifest(strings.NewReader(`{"schema_version":1,"version":"1","artifacts":[{"name":"x","path":"dist/x","format":"raw","sha256":"` + strings.Repeat("a", 64) + `","os":"linux","arch":null,"size":0}]}`)); err == nil {
		t.Fatal("mixed platform pair was accepted while reading")
	}
}

func TestManifestRejectsDuplicateAndCaseFoldNames(t *testing.T) {
	for _, names := range [][]string{{"a", "a"}, {"a", "A"}} {
		manifest := Manifest{SchemaVersion: 1, Version: "1", Artifacts: []Artifact{
			{Name: names[0], Path: "dist/" + names[0], Format: "raw", SHA256: strings.Repeat("a", 64)},
			{Name: names[1], Path: "dist/" + names[1], Format: "raw", SHA256: strings.Repeat("b", 64)},
		}}
		var output bytes.Buffer
		if err := WriteManifest(&output, manifest); err == nil || output.Len() != 0 {
			t.Fatal("duplicate or case-folded names accepted")
		}
	}
}

func TestManifestCodecPropagatesReaderWriterErrors(t *testing.T) {
	manifest := Manifest{SchemaVersion: 1, Version: "1", Artifacts: []Artifact{}}
	if err := WriteManifest(errorWriter{}, manifest); !errors.Is(err, errCodecTest) {
		t.Fatalf("writer error = %v", err)
	}
	if _, err := ReadManifest(errorReader{}); !errors.Is(err, errCodecTest) {
		t.Fatalf("reader error = %v", err)
	}
}

var errCodecTest = errors.New("codec test error")

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errCodecTest }

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errCodecTest }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func stringPtr(value string) *string { return &value }
