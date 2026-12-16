package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type sample struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name"`
}

type nestedSample struct {
	Settings struct {
		Name string `yaml:"name"`
	} `yaml:"settings"`
}

var valid = func(sample) error { return nil }

func TestErrorRendersSafeReasonsAndUnwraps(t *testing.T) {
	cause := errors.New("raw scalar secret-value")
	err := &Error{Path: "config.yaml", Err: cause}
	if strings.Contains(err.Error(), "secret-value") || !errors.Is(err, cause) {
		t.Fatalf("error = %v", err)
	}
	if (&Error{}).Error() != "configuration: unknown error" {
		t.Fatalf("nil error rendering = %q", (&Error{}).Error())
	}
	failure := invalidFailure(cause)
	if failure.Error() != "invalid configuration" || !errors.Is(failure, cause) {
		t.Fatalf("failure = %v", failure)
	}
}

func TestErrorHandlesNilReceiverAndSentinels(t *testing.T) {
	var nilError *Error
	if nilError.Error() != "" {
		t.Fatalf("nil receiver = %q", nilError.Error())
	}
	for _, test := range []struct {
		cause  error
		reason string
	}{
		{ErrNotFound, ErrNotFound.Error()},
		{ErrNilValidate, ErrNilValidate.Error()},
		{ErrInvalidTool, ErrInvalidTool.Error()},
	} {
		err := &Error{Err: test.cause}
		if !strings.Contains(err.Error(), test.reason) || !errors.Is(err, test.cause) {
			t.Fatalf("cause=%v error=%v", test.cause, err)
		}
	}
}

func TestLoadRejectsInvalidOptions(t *testing.T) {
	if _, err := Load[sample](Options{CWD: t.TempDir()}, valid); !errors.Is(err, ErrInvalidTool) {
		t.Fatalf("tool error = %v", err)
	}
	if _, err := Load[sample](Options{CWD: t.TempDir(), Tool: "outflow"}, nil); !errors.Is(err, ErrNilValidate) {
		t.Fatalf("validate error = %v", err)
	}
}

func TestLoadCallsValidate(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 1\n")
	want := errors.New("validation failed")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, func(sample) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadDoesNotMutate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outflow.yaml")
	contents := []byte("version: 1\nname: unchanged\n")
	if err := os.WriteFile(path, contents, 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(contents) || before.Mode() != after.Mode() {
		t.Fatalf("file changed: contents=%q mode=%v", got, after.Mode())
	}
}

func writeConfig(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o640); err != nil {
		t.Fatal(err)
	}
}

func assertConfigError(t *testing.T, err error, path string) {
	t.Helper()
	var configErr *Error
	if !errors.As(err, &configErr) || configErr.Path != path {
		t.Fatalf("error = %v, want path %q", err, path)
	}
}
