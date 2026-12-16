package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/outelier/core/config"
	"github.com/outelier/core/lockx"
)

func TestRunPrintsVersion(t *testing.T) {
	code, out, errOut := execute(t, &fakeApp{version: "v1.2.3"}, "--version")
	requireExit(t, code, ExitOK)
	if out != "v1.2.3\n" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunHelp(t *testing.T) {
	code, out, errOut := execute(t, &fakeApp{}, "--bogus", "--help")
	requireExit(t, code, ExitOK)
	for _, flag := range []string{"--config", "--cwd", "--json"} {
		if !strings.Contains(out, flag) {
			t.Errorf("help missing %s", flag)
		}
	}
	if errOut != "" {
		t.Fatalf("err=%q", errOut)
	}
}

func TestRunRejectsUnknownFlagForBuiltin(t *testing.T) {
	code, out, _ := execute(t, &fakeApp{}, "init", "--bogus")
	requireExit(t, code, ExitUsage)
	if out != "" {
		t.Fatalf("out=%q", out)
	}
}

func TestRunPassesProductArgsVerbatim(t *testing.T) {
	app := &fakeApp{}
	args := []string{"serial-tool", "--serial", "3", "--release-version=v1.2.3", "--target", "linux/amd64", "pre", "--unknown", "value"}
	code, _, _ := execute(t, app, args...)
	requireExit(t, code, ExitOK)
	if strings.Join(app.runInv.Args, "\x00") != strings.Join(args, "\x00") {
		t.Fatalf("args=%#v", app.runInv.Args)
	}
}

func TestRunPassesArgsBeforeSubcommand(t *testing.T) {
	app := &fakeApp{}
	args := []string{"--product-flag", "value", "build", "--other"}
	requireExit(t, executeCode(t, app, args...), ExitOK)
	if strings.Join(app.runInv.Args, "\x00") != strings.Join(args, "\x00") {
		t.Fatalf("args=%#v", app.runInv.Args)
	}
}

func TestRunRejectsVerboseAndQuiet(t *testing.T) {
	code, _, _ := execute(t, &fakeApp{}, "--verbose", "--quiet", "run")
	requireExit(t, code, ExitUsage)
}

func TestRunResolvesCWD(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{}
	requireExit(t, executeCode(t, app, "--cwd", dir, "run"), ExitOK)
	if app.runInv.CWD != dir {
		t.Fatalf("cwd=%q, want %q", app.runInv.CWD, dir)
	}
	code, _, _ := execute(t, &fakeApp{}, "--cwd", filepath.Join(dir, "missing"), "run")
	requireExit(t, code, ExitUsage)
}

func TestRunInitWritesStarter(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{starter: []byte("version: 1\n")}
	code, _, errOut := execute(t, app, "--cwd", dir, "init")
	requireExit(t, code, ExitOK)
	path := filepath.Join(dir, "outflow.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(app.starter) || errOut == "" {
		t.Fatalf("data=%q err=%q", data, errOut)
	}
	before := append([]byte(nil), data...)
	requireExit(t, executeCode(t, app, "--cwd", dir, "init"), ExitError)
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("existing starter changed")
	}
}

func TestRunInitExplicitDedicatedPath(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{starter: []byte("version: 1\n")}
	path := filepath.Join(dir, "custom.yaml")
	requireExit(t, executeCode(t, app, "--cwd", dir, "--config", path, "init"), ExitOK)
	data, _ := os.ReadFile(path)
	if string(data) != string(app.starter) {
		t.Fatalf("data=%q", data)
	}
}

func TestRunInitExplicitUnifiedPathWrapsStarter(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{starter: []byte("version: 1\nname: x\n")}
	for _, name := range []string{"outelier.yaml", "out.yaml"} {
		path := filepath.Join(dir, name)
		requireExit(t, executeCode(t, app, "--cwd", dir, "--config", path, "init"), ExitOK)
		data, _ := os.ReadFile(path)
		want := "outflow:\n  version: 1\n  name: x\n"
		if string(data) != want {
			t.Fatalf("%s data=%q", name, data)
		}
	}
}

func TestRunInitDryRunDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{starter: []byte("version: 1\n")}
	requireExit(t, executeCode(t, app, "--cwd", dir, "--dry-run", "init"), ExitOK)
	if _, err := os.Stat(filepath.Join(dir, "outflow.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat err=%v", err)
	}
}

func TestRunInitUsesAtomicCreate(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outflow.yaml")
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("unchanged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, target); err != nil {
		t.Skip("symlink unavailable")
	}
	requireExit(t, executeCode(t, &fakeApp{starter: []byte("x: 1\n")}, "--cwd", dir, "init"), ExitError)
	data, _ := os.ReadFile(victim)
	if string(data) != "unchanged" {
		t.Fatalf("victim=%q", data)
	}
}

func TestRunInitCreatesMissingParents(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configPath string
		want       string
	}{
		{name: "dedicated", configPath: filepath.Join("nested", "deeper", "custom.yaml"), want: "version: 1\n"},
		{name: "unified", configPath: filepath.Join("nested", "deeper", "outelier.yaml"), want: "outflow:\n  version: 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			app := &fakeApp{starter: []byte("version: 1\n")}
			code, _, errOut := execute(t, app, "--cwd", dir, "--config", tc.configPath, "init")
			requireExit(t, code, ExitOK)
			path := filepath.Join(dir, tc.configPath)
			if data := readFile(t, path); string(data) != tc.want {
				t.Fatalf("data=%q, want %q", data, tc.want)
			}
			if !strings.Contains(errOut, path) {
				t.Fatalf("err=%q missing %q", errOut, path)
			}
		})
	}
	t.Run("non-directory parent", func(t *testing.T) {
		dir := t.TempDir()
		blocker := filepath.Join(dir, "blocker")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		code := executeCode(t, &fakeApp{starter: []byte("version: 1\n")}, "--cwd", dir, "--config", filepath.Join("blocker", "outflow.yaml"), "init")
		requireExit(t, code, ExitError)
		if data := readFile(t, blocker); string(data) != "not a directory" {
			t.Fatalf("blocker=%q", data)
		}
		if _, err := os.Stat(filepath.Join(blocker, "outflow.yaml")); err == nil {
			t.Fatal("starter file was created beneath non-directory parent")
		}
	})
}

func TestRunInitDryRunDoesNotCreateParents(t *testing.T) {
	for _, name := range []string{"custom.yaml", "outelier.yaml", "out.yaml"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			configPath := filepath.Join("missing", "nested", name)
			code, out, errOut := execute(t, &fakeApp{starter: []byte("version: 1\n")}, "--json", "--dry-run", "--cwd", dir, "--config", configPath, "init")
			requireExit(t, code, ExitOK)
			if errOut != "" {
				t.Fatalf("err=%q", errOut)
			}
			var got initResult
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("decode init output %q: %v", out, err)
			}
			if got.SchemaVersion != 1 || got.Path != filepath.Join(dir, configPath) {
				t.Fatalf("init output = %s", out)
			}
			if _, err := os.Stat(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stat err=%v", err)
			}
		})
	}
}

func TestRunInitExistingUnifiedWithoutSectionIsNotOverwritten(t *testing.T) {
	for _, name := range []string{"outelier.yaml", "out.yaml"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			original := []byte("other: value\n")
			if err := os.WriteFile(path, original, 0o640); err != nil {
				t.Fatal(err)
			}
			code, out, errOut := execute(t, &fakeApp{starter: []byte("version: 1\n")}, "--cwd", dir, "--config", path, "init")
			requireExit(t, code, ExitError)
			if out != "" || errOut == "" {
				t.Fatalf("out=%q err=%q", out, errOut)
			}
			if data := readFile(t, path); string(data) != string(original) {
				t.Fatalf("data=%q, want %q", data, original)
			}
		})
	}
}

func TestRunValidateUsesResolvedSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outflow.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nname: test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &fakeApp{}
	requireExit(t, executeCode(t, app, "--cwd", dir, "config", "validate"), ExitOK)
	if string(app.validateSection) != "version: 1\nname: test\n" || app.validateCWD != dir {
		t.Fatalf("section=%q cwd=%q", app.validateSection, app.validateCWD)
	}
	if code := executeCode(t, &fakeApp{}, "--cwd", dir, "--config", filepath.Join(dir, "bad.yaml"), "config", "validate"); code != ExitUsage {
		t.Fatalf("bad config exit=%d", code)
	}
}

func TestRunValidateDoesNotMutate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outflow.yaml")
	data := []byte("version: 1\n")
	if err := os.WriteFile(path, data, 0o640); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	requireExit(t, executeCode(t, &fakeApp{}, "--cwd", dir, "config", "validate"), ExitOK)
	after, _ := os.Stat(path)
	if string(readFile(t, path)) != string(data) || before.Mode() != after.Mode() {
		t.Fatal("config mutated")
	}
}

func TestRunDoctorJSON(t *testing.T) {
	app := &fakeApp{doctor: Report{Checks: []Check{{Name: "git", Status: "pass", Detail: "ok"}}}}
	code, out, errOut := execute(t, app, "--json", "doctor")
	requireExit(t, code, ExitOK)
	if errOut != "" {
		t.Fatalf("err=%q", errOut)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["schema_version"] != float64(1) {
		t.Fatalf("json=%s", out)
	}
}

func TestRunDoctorFailure(t *testing.T) {
	app := &fakeApp{doctor: Report{Checks: []Check{{Name: "git", Status: "fail"}}}}
	code, out, _ := execute(t, app, "--json", "doctor")
	requireExit(t, code, ExitError)
	if out != "" {
		t.Fatalf("out=%q", out)
	}
}

func TestRunJSONErrorKeepsStdoutEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := execute(t, &fakeApp{validateErr: errors.New("malformed configuration")}, "--json", "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitUsage)
	if out != "" || errOut == "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunMapsExitCodes(t *testing.T) {
	held := &lockx.HeldError{Owner: &lockx.Owner{
		PID:       4242,
		Command:   "outflow run-on-staged",
		StartedAt: time.Date(2026, 12, 14, 10, 11, 12, 0, time.UTC),
		Hostname:  "build-host",
	}}
	for _, tc := range []struct {
		name   string
		err    error
		want   int
		stderr []string
	}{
		{name: "nil", err: nil, want: ExitOK},
		{name: "usage", err: &UsageError{Err: errors.New("bad")}, want: ExitUsage},
		{name: "recovery", err: &RecoveryError{Err: errors.New("recover")}, want: ExitRecovery},
		{name: "error", err: errors.New("fail"), want: ExitError},
		{name: "held", err: lockx.ErrHeld, want: ExitLock, stderr: []string{"lock is held"}},
		{name: "held error", err: held, want: ExitLock, stderr: []string{"pid=4242", `command="outflow run-on-staged"`, "started_at=2026-12-14T10:11:12Z", `hostname="build-host"`}},
		{name: "held nested in recovery", err: &RecoveryError{Err: fmt.Errorf("lease busy: %w", held)}, want: ExitLock, stderr: []string{"lease busy", "pid=4242", `command="outflow run-on-staged"`, "started_at=2026-12-14T10:11:12Z", `hostname="build-host"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := execute(t, &fakeApp{runErr: tc.err}, "run")
			requireExit(t, code, tc.want)
			if out != "" {
				t.Fatalf("out=%q", out)
			}
			for _, fragment := range tc.stderr {
				if !strings.Contains(errOut, fragment) {
					t.Fatalf("err=%q missing %q", errOut, fragment)
				}
			}
		})
	}
	t.Run("json held keeps stdout empty", func(t *testing.T) {
		code, out, errOut := execute(t, &fakeApp{runErr: &RecoveryError{Err: fmt.Errorf("lease busy: %w", held)}}, "--json", "run")
		requireExit(t, code, ExitLock)
		if out != "" {
			t.Fatalf("out=%q", out)
		}
		if !strings.Contains(errOut, "pid=4242") || strings.Contains(errOut, `"schema_version"`) || strings.Contains(errOut, `"lock_held"`) {
			t.Fatalf("err=%q", errOut)
		}
	})
}

func TestRunMapsProductExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		want   int
		stderr string
	}{
		{name: "remote or manual action", err: &ExitCodeError{Code: 10, Err: errors.New("push required")}, want: 10, stderr: "push required"},
		{name: "unknown state", err: &ExitCodeError{Code: 20, Err: errors.New("unknown state")}, want: 20, stderr: "unknown state"},
		{name: "wrapped product code", err: fmt.Errorf("publish failed: %w", &ExitCodeError{Code: 10, Err: errors.New("push required")}), want: 10, stderr: "publish failed: push required"},
		{name: "lower boundary code", err: &ExitCodeError{Code: 1, Err: errors.New("lower")}, want: 1, stderr: "lower"},
		{name: "upper boundary code", err: &ExitCodeError{Code: 255, Err: errors.New("upper")}, want: 255, stderr: "upper"},
		{name: "zero code", err: &ExitCodeError{Code: 0, Err: errors.New("zero")}, want: ExitError, stderr: "zero"},
		{name: "nil underlying error", err: &ExitCodeError{Code: 10}, want: ExitError, stderr: "exit code error"},
		{name: "wrapped nil underlying error", err: fmt.Errorf("outer: %w", &ExitCodeError{Code: 10}), want: ExitError, stderr: "outer: exit code error"},
		{name: "typed nil receiver", err: (*ExitCodeError)(nil), want: ExitError, stderr: "exit code error"},
		{name: "wrapped typed nil receiver", err: fmt.Errorf("outer: %w", (*ExitCodeError)(nil)), want: ExitError, stderr: "outer: exit code error"},
		{name: "outer invalid code wraps valid code", err: &ExitCodeError{Code: 0, Err: &ExitCodeError{Code: 10, Err: errors.New("inner")}}, want: ExitError, stderr: "inner"},
		{name: "negative code", err: &ExitCodeError{Code: -1, Err: errors.New("negative")}, want: ExitError, stderr: "negative"},
		{name: "out of range code", err: &ExitCodeError{Code: 256, Err: errors.New("too large")}, want: ExitError, stderr: "too large"},
		{name: "wrapped invalid code", err: fmt.Errorf("outer: %w", &ExitCodeError{Code: 0, Err: errors.New("zero")}), want: ExitError, stderr: "outer: zero"},
		{name: "usage wraps product code", err: &UsageError{Err: &ExitCodeError{Code: 10, Err: errors.New("manual")}}, want: ExitUsage, stderr: "manual"},
		{name: "product code wraps usage", err: &ExitCodeError{Code: 10, Err: &UsageError{Err: errors.New("bad usage")}}, want: ExitUsage, stderr: "bad usage"},
		{name: "product code wraps lock", err: &ExitCodeError{Code: 10, Err: lockx.ErrHeld}, want: ExitLock, stderr: "lock is held"},
		{name: "product code wraps recovery", err: &ExitCodeError{Code: 10, Err: &RecoveryError{Err: errors.New("recover")}}, want: ExitRecovery, stderr: "recover"},
		{name: "recovery wraps lock and product code", err: &RecoveryError{Err: &ExitCodeError{Code: 10, Err: lockx.ErrHeld}}, want: ExitLock, stderr: "lock is held"},
		{name: "join usage beats product code", err: errors.Join(&ExitCodeError{Code: 10, Err: errors.New("joined")}, &UsageError{Err: errors.New("joined usage")}), want: ExitUsage, stderr: "joined usage"},
		{name: "join lock beats product code", err: errors.Join(&ExitCodeError{Code: 10, Err: errors.New("joined")}, lockx.ErrHeld), want: ExitLock, stderr: "lock is held"},
		{name: "join recovery beats product code", err: errors.Join(&ExitCodeError{Code: 10, Err: errors.New("joined")}, &RecoveryError{Err: errors.New("joined recovery")}), want: ExitRecovery, stderr: "joined recovery"},
		{name: "join first invalid code stays general", err: errors.Join(&ExitCodeError{Code: 0, Err: errors.New("first")}, &ExitCodeError{Code: 10, Err: errors.New("second")}), want: ExitError, stderr: "first"},
		{name: "normal error", err: errors.New("fail"), want: ExitError, stderr: "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := execute(t, &fakeApp{runErr: tc.err}, "run")
			requireExit(t, code, tc.want)
			if out != "" {
				t.Fatalf("out=%q", out)
			}
			if !strings.Contains(errOut, tc.stderr) {
				t.Fatalf("err=%q missing %q", errOut, tc.stderr)
			}
		})
	}
}

func TestRunDryRunPassesFlag(t *testing.T) {
	app := &fakeApp{}
	requireExit(t, executeCode(t, app, "--dry-run", "run"), ExitOK)
	if !app.runInv.DryRun {
		t.Fatal("dry-run not passed")
	}
}

func TestRunQuietSuppressesCommonOutput(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{starter: []byte("version: 1\n")}
	code, out, errOut := execute(t, app, "--quiet", "--cwd", dir, "init")
	requireExit(t, code, ExitOK)
	if out != "" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, &fakeApp{validateErr: errors.New("missing")}, "--quiet", "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitUsage)
	if out != "" {
		t.Fatalf("out=%q", out)
	}
	_ = errOut
}

func TestRunAcceptsNoColor(t *testing.T) {
	requireExit(t, executeCode(t, &fakeApp{}, "--no-color", "run"), ExitOK)
}

func TestRunDoesNotLeakSecret(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("token: s3cr3t-value\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &fakeApp{validateErr: errors.New("token: s3cr3t-value")}
	for _, args := range [][]string{{"--verbose", "--cwd", dir, "config", "validate"}, {"--json", "--cwd", dir, "config", "validate"}} {
		code, out, errOut := execute(t, app, args...)
		requireExit(t, code, ExitUsage)
		if strings.Contains(out, "s3cr3t-value") || strings.Contains(errOut, "s3cr3t-value") {
			t.Fatalf("secret leaked out=%q err=%q", out, errOut)
		}
	}
}

func executeCode(t *testing.T, app *fakeApp, args ...string) int {
	code, _, _ := execute(t, app, args...)
	return code
}
func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRunStreamsNonJSONProductOutput(t *testing.T) {
	app := &fakeApp{runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte("streamed")) }}
	code, out, _ := execute(t, app, "run")
	requireExit(t, code, ExitOK)
	if out != "streamed" {
		t.Fatalf("out=%q", out)
	}
}

func TestRunRejectsInvalidAndMultipleJSON(t *testing.T) {
	for _, payload := range []string{"not json", "{} {}"} {
		app := &fakeApp{runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(payload)) }}
		code, out, errOut := execute(t, app, "--json", "run")
		requireExit(t, code, ExitError)
		if out != "" || errOut == "" {
			t.Fatalf("payload=%q out=%q err=%q", payload, out, errOut)
		}
	}
	app := &fakeApp{}
	code, out, _ := execute(t, app, "--json", "run")
	requireExit(t, code, ExitOK)
	if out != "null\n" {
		t.Fatalf("out=%q", out)
	}
}

func TestRunConfigValidateHumanSuccessStderr(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := execute(t, &fakeApp{}, "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitOK)
	if out != "" || !strings.Contains(errOut, "valid") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunConfigValidateQuiet(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := execute(t, &fakeApp{}, "--quiet", "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitOK)
	if out != "" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunAdditionalErrorBranches(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "not-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := executeCode(t, &fakeApp{}, "--cwd", filePath, "run"); code != ExitUsage {
		t.Fatalf("file cwd exit=%d", code)
	}
	if code := executeCode(t, &fakeApp{}, "config", "validate", "extra"); code != ExitUsage {
		t.Fatalf("malformed validate exit=%d", code)
	}
	if code := executeCode(t, &fakeApp{doctorErr: &UsageError{Err: errors.New("bad")}}, "doctor"); code != ExitUsage {
		t.Fatalf("doctor error exit=%d", code)
	}
	if code := executeCode(t, &fakeApp{}, "init", "extra"); code != ExitUsage {
		t.Fatalf("init args exit=%d", code)
	}
	if code := executeCode(t, &fakeApp{}, "doctor", "extra"); code != ExitUsage {
		t.Fatalf("doctor args exit=%d", code)
	}
	if code := executeCode(t, &fakeApp{}, "config"); code != ExitOK {
		t.Fatalf("product config exit=%d", code)
	}
}

func TestRunQuietDoctorAndEmptyDetail(t *testing.T) {
	app := &fakeApp{doctor: Report{Checks: []Check{{Name: "git", Status: "pass"}}}}
	code, out, errOut := execute(t, app, "--quiet", "doctor")
	requireExit(t, code, ExitOK)
	if out != "" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, app, "doctor")
	requireExit(t, code, ExitOK)
	if out != "" || !strings.Contains(errOut, "git: pass") || strings.Contains(errOut, "(") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunAcceptsProvidedInputStream(t *testing.T) {
	input := strings.NewReader("input")
	app := &fakeApp{}
	var out, errOut testBuffer
	if code := Run(context.Background(), []string{"run"}, Streams{In: input, Out: &out, Err: &errOut}, app); code != ExitOK {
		t.Fatal(code)
	}
	if app.runInv.Streams.In != input {
		t.Fatal("input stream was not passed through")
	}
}

func TestRunHumanDoctorOutput(t *testing.T) {
	app := &fakeApp{doctor: Report{Checks: []Check{{Name: "git", Status: "pass", Detail: "ready"}}}}
	code, out, errOut := execute(t, app, "doctor")
	requireExit(t, code, ExitOK)
	if out != "" || !strings.Contains(errOut, "git: pass (ready)") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunNilStreamsAndConfigError(t *testing.T) {
	if code := Run(context.Background(), []string{"--help"}, Streams{}, &fakeApp{}); code != ExitOK {
		t.Fatal(code)
	}
	app := &fakeApp{validateErr: &config.Error{Path: "secret", Err: errors.New("token: s3cr3t-value")}}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := execute(t, app, "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitUsage)
	if strings.Contains(errOut, "secret") || strings.Contains(errOut, "s3cr3t") {
		t.Fatalf("err=%q", errOut)
	}
}

type failingCloser struct {
	failWrite bool
	failClose bool
}

func (f failingCloser) Write(data []byte) (int, error) {
	if f.failWrite {
		return 0, errors.New("write")
	}
	return len(data), nil
}
func (f failingCloser) Close() error {
	if f.failClose {
		return errors.New("close")
	}
	return nil
}

func TestRunInitInjectedWriteAndCloseErrors(t *testing.T) {
	writeOpen := func(string) (io.WriteCloser, error) { return failingCloser{failWrite: true}, nil }
	if code, _, _ := executeWithOpen(t, writeOpen, &fakeApp{starter: []byte("x: 1\n")}, "--cwd", t.TempDir(), "init"); code != ExitError {
		t.Fatalf("write exit=%d", code)
	}
	closeOpen := func(string) (io.WriteCloser, error) { return failingCloser{failClose: true}, nil }
	if code, _, _ := executeWithOpen(t, closeOpen, &fakeApp{starter: []byte("x: 1\n")}, "--cwd", t.TempDir(), "init"); code != ExitError {
		t.Fatalf("close exit=%d", code)
	}
}

func TestRunAdditionalOutputAndOpenBranches(t *testing.T) {
	if code := executeCode(t, &fakeApp{}); code != ExitUsage {
		t.Fatalf("empty args exit=%d", code)
	}
	for _, extra := range [][]string{nil, {"--dry-run"}} {
		dir := t.TempDir()
		args := append([]string{"--json", "--cwd", dir, "init"}, extra...)
		code, out, _ := execute(t, &fakeApp{starter: []byte("version: 1\n")}, args...)
		requireExit(t, code, ExitOK)
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("decode init output %q: %v", out, err)
		}
		if len(got) != 2 || got["schema_version"] != float64(1) || got["path"] != filepath.Join(dir, "outflow.yaml") {
			t.Fatalf("init output = %s", out)
		}
	}
	relativeDir := t.TempDir()
	if code := executeCode(t, &fakeApp{starter: []byte("x: 1\n")}, "--cwd", relativeDir, "--config", "custom.yaml", "init"); code != ExitOK {
		t.Fatalf("relative init exit=%d", code)
	}
	openError := func(string) (io.WriteCloser, error) { return nil, errors.New("open") }
	if code, _, _ := executeWithOpen(t, openError, &fakeApp{starter: []byte("x: 1\n")}, "--cwd", t.TempDir(), "init"); code != ExitError {
		t.Fatalf("open exit=%d", code)
	}
	app := &fakeApp{doctorErr: &config.Error{Path: "secret", Err: errors.New("payload")}}
	if code := executeCode(t, app, "doctor"); code != ExitError {
		t.Fatalf("doctor config exit=%d", code)
	}
}

func TestRunValidateJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := execute(t, &fakeApp{}, "--json", "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitOK)
	if !strings.Contains(out, `"valid":true`) {
		t.Fatalf("out=%q", out)
	}
}

func TestRunConfigProductArgs(t *testing.T) {
	app := &fakeApp{}
	requireExit(t, executeCode(t, app, "config", "show", "--raw"), ExitOK)
	if strings.Join(app.runInv.Args, " ") != "config show --raw" {
		t.Fatalf("args=%#v", app.runInv.Args)
	}
}
