package config

import (
	"errors"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestDecodeRejectsNilValidate(t *testing.T) {
	_, err := Decode[sample]([]byte("version: 1\n"), nil)
	if !errors.Is(err, ErrNilValidate) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\nunknown: true\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsNestedUnknownField(t *testing.T) {
	if _, err := Decode[nestedSample]([]byte("settings:\n  name: ok\n  untrusted-secret-field: true\n"), func(nestedSample) error { return nil }); err == nil || !strings.Contains(err.Error(), "unknown field") || strings.Contains(err.Error(), "untrusted-secret-field") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsDuplicateKey(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\nversion: 2\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err == nil {
		t.Fatal("expected duplicate-key error")
	}
}

func TestDecodeRejectsNestedDuplicateKey(t *testing.T) {
	_, err := Decode[nestedSample]([]byte("settings:\n  name: one\n  name: two\n"), func(nestedSample) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeRejectsTypeMismatch(t *testing.T) {
	_, err := Decode[sample]([]byte("version: not-an-int\n"), valid)
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeRejectsMissingAlias(t *testing.T) {
	_, err := Decode[sample]([]byte("name: *missing\n"), valid)
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") || strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v", err)
	}
}

var errCustomDecode = errors.New("invalid s3cr3t-value")

type rejectsYAML struct{}

func (*rejectsYAML) UnmarshalYAML(*yaml.Node) error { return errCustomDecode }

func TestDecodeRedactsCustomDecoderError(t *testing.T) {
	_, err := Decode[rejectsYAML]([]byte("token: s3cr3t-value\n"), func(rejectsYAML) error {
		t.Fatal("validate called after decoding failed")
		return nil
	})
	if !errors.Is(err, errCustomDecode) || strings.Contains(err.Error(), "s3cr3t-value") {
		t.Fatalf("error = %v, want redacted decoder error", err)
	}
}

func TestLoadRedactsScalarValue(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: s3cr3t-value\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err == nil || strings.Contains(err.Error(), "s3cr3t-value") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeMatchesLoadSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outgit:\n  version: 2\n  name: same\n")
	source, err := Resolve(Options{CWD: dir, Tool: "outgit"})
	if err != nil {
		t.Fatal(err)
	}
	fromDecode, err := Decode[sample](source.Section, valid)
	if err != nil {
		t.Fatal(err)
	}
	fromLoad, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if fromDecode != fromLoad {
		t.Fatalf("decode=%#v load=%#v", fromDecode, fromLoad)
	}

	called := false
	if _, err := Decode[sample]([]byte("version: 1\nunknown: true\n"), func(sample) error {
		called = true
		return nil
	}); err == nil || called {
		t.Fatalf("unknown field error=%v validate_called=%v", err, called)
	}
	if _, err := Decode[sample]([]byte("version: 1\nversion: 2\n"), func(sample) error {
		called = true
		return nil
	}); err == nil || called {
		t.Fatalf("duplicate error=%v validate_called=%v", err, called)
	}
	want := errors.New("last validation")
	if _, err := Decode[sample]([]byte("version: 1\n"), func(sample) error { return want }); !errors.Is(err, want) {
		t.Fatalf("validate error=%v", err)
	}
}

func TestDecodeRejectsNullConfig(t *testing.T) {
	_, err := Decode[sample]([]byte("null\n"), valid)
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsExtraDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outgit.yaml", "version: 1\n---\nversion: 2\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outgit"}, valid)
	if err == nil {
		t.Fatal("expected extra-document error")
	}
}
