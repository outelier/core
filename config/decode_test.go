package config

import (
	"errors"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestDecodeRejectsNilValidate(t *testing.T) {
	_, err := Decode[sample]([]byte("version: 1\n"), nil)
	if !errors.Is(err, ErrNilValidate) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 1\nunknown: true\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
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
	writeConfig(t, dir, "outflow.yaml", "version: 1\nversion: 2\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeRejectsAliasedDuplicateKeys(t *testing.T) {
	type hooksAliasSample struct {
		Hooks map[string][][]string `yaml:"hooks"`
	}
	for _, tc := range []struct {
		name   string
		source string
		decode func([]byte) error
	}{
		{
			name:   "top-level scalar alias",
			source: "&key name: first\n*key: second\n",
			decode: func(source []byte) error {
				_, err := Decode[sample](source, valid)
				return err
			},
		},
		{
			name:   "nested scalar alias",
			source: "settings:\n  &key name: one\n  *key: two\n",
			decode: func(source []byte) error {
				_, err := Decode[nestedSample](source, func(nestedSample) error { return nil })
				return err
			},
		},
		{
			name:   "hook key alias",
			source: "hooks:\n  &name pre-commit: [[tool]]\n  *name: [[other]]\n",
			decode: func(source []byte) error {
				_, err := Decode[hooksAliasSample](source, func(hooksAliasSample) error { return nil })
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.decode([]byte(tc.source))
			if err == nil || !strings.Contains(err.Error(), "duplicate key") {
				t.Fatalf("error = %v, want duplicate key", err)
			}
		})
	}
}

func TestDecodeAcceptsAliasedKeysInDistinctMappings(t *testing.T) {
	type pair struct {
		First  map[string]int `yaml:"first"`
		Second map[string]int `yaml:"second"`
	}
	_, err := Decode[pair]([]byte("first:\n  &key name: 1\nsecond:\n  *key: 2\n"), func(pair) error { return nil })
	if err != nil {
		t.Fatalf("distinct mapping alias key rejected: %v", err)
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
	writeConfig(t, dir, "outflow.yaml", "version: s3cr3t-value\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err == nil || strings.Contains(err.Error(), "s3cr3t-value") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeMatchesLoadSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 2\n  name: same\n")
	source, err := Resolve(Options{CWD: dir, Tool: "outflow"})
	if err != nil {
		t.Fatal(err)
	}
	fromDecode, err := Decode[sample](source.Section, valid)
	if err != nil {
		t.Fatal(err)
	}
	fromLoad, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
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
	writeConfig(t, dir, "outflow.yaml", "version: 1\n---\nversion: 2\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeRejectsNonMappingRoot(t *testing.T) {
	_, err := Decode[sample]([]byte("- version: 1\n"), valid)
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeRejectsRecursiveDuplicateKey(t *testing.T) {
	_, err := Decode[nestedSample]([]byte("items:\n  - name: one\n    name: two\n"), func(nestedSample) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestDecodeFailureNonLoadErrors(t *testing.T) {
	cause := errors.New("field secret-name not found")
	err := decodeFailure(cause)
	if err.Error() != "invalid configuration" || !errors.Is(err, cause) {
		t.Fatalf("decodeFailure(non-LoadErrors) = %v, want invalid configuration wrapping cause", err)
	}
}

func TestDecodeFailureDoesNotClassifyDuplicateMessages(t *testing.T) {
	for _, message := range []string{
		"field name already set in type config.sample",
		"mapping key \"name\" already defined at line 1",
		"not found",
	} {
		err := decodeFailure(&yaml.LoadErrors{Errors: []*yaml.LoadError{{Message: message}}})
		if err.Error() != "invalid configuration" {
			t.Fatalf("message=%q error = %v", message, err)
		}
	}
}

func TestDecodeRejectsEmptyAndCommentOnly(t *testing.T) {
	for _, input := range []string{"", "# comment only\n", "---\n"} {
		_, err := Decode[sample]([]byte(input), valid)
		if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
			t.Fatalf("input=%q error = %v", input, err)
		}
	}
}

var errCustomDuplicateMessage = errors.New(`field name already set in type config.sample; mapping key "x" already defined at line 1`)

type customDuplicateMessage struct{}

func (*customDuplicateMessage) UnmarshalYAML(*yaml.Node) error { return errCustomDuplicateMessage }

func TestDecodeCustomDecoderDuplicateMessageIsInvalid(t *testing.T) {
	_, err := Decode[customDuplicateMessage]([]byte("key: value\n"), func(customDuplicateMessage) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") || strings.Contains(err.Error(), "duplicate key") || !errors.Is(err, errCustomDuplicateMessage) {
		t.Fatalf("error = %v", err)
	}
}
