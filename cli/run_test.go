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

type usageApp struct {
	*fakeApp
	usage string
}

func (a *usageApp) Usage() string { return a.usage }

func TestRunDispatchesEmptyArgsToProductApp(t *testing.T) {
	app := &fakeApp{}
	code, out, errOut := execute(t, app)
	requireExit(t, code, ExitOK)
	if len(app.runInv.Args) != 0 {
		t.Fatalf("args=%#v", app.runInv.Args)
	}
	if app.runInv.CWD == "" || !filepath.IsAbs(app.runInv.CWD) {
		t.Fatalf("cwd=%q", app.runInv.CWD)
	}
	if out != "" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunProductCanRejectEmptyInvocation(t *testing.T) {
	app := &fakeApp{runErr: &UsageError{Err: errors.New("bare command unsupported")}}
	code, _, errOut := execute(t, app)
	requireExit(t, code, ExitUsage)
	if !strings.Contains(errOut, "bare command unsupported") {
		t.Fatalf("err=%q", errOut)
	}
}

func TestRunHelpUsesProductUsage(t *testing.T) {
	const usage = "Usage: outrelease [global flags] [command] [args]"
	app := &usageApp{fakeApp: &fakeApp{}, usage: usage}
	var out, errOut testBuffer
	code := runWithOpen(context.Background(), []string{"--help"}, Streams{Out: &out, Err: &errOut}, app, defaultOpenExclusive)
	requireExit(t, code, ExitOK)
	if lines := strings.Split(out.String(), "\n"); lines[0] != usage {
		t.Fatalf("out=%q", out.String())
	}
	if errOut.String() != "" {
		t.Fatalf("err=%q", errOut.String())
	}
	code, outStr, errOutStr := execute(t, &fakeApp{}, "--help")
	requireExit(t, code, ExitOK)
	if !strings.Contains(outStr, "Usage: outflow [global flags] <command> [args]") || errOutStr != "" {
		t.Fatalf("out=%q err=%q", outStr, errOutStr)
	}
}

func TestRunGlobalsOnlyBareDispatch(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{}
	code, out, errOut := execute(t, app, "--json", "--cwd", dir)
	requireExit(t, code, ExitOK)
	if len(app.runInv.Args) != 0 || !app.runInv.JSON || app.runInv.CWD != dir {
		t.Fatalf("inv=%+v", app.runInv)
	}
	if out != "null\n" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunHelpVersionPrecedenceAndCWD(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	code, out, errOut := execute(t, &fakeApp{}, "--help", "--cwd", missing)
	requireExit(t, code, ExitOK)
	if !strings.Contains(out, "Usage:") || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, &fakeApp{version: "v1.2.3"}, "--version", "--help")
	requireExit(t, code, ExitOK)
	if out != "v1.2.3\n" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, &fakeApp{}, "--json", "--help")
	requireExit(t, code, ExitOK)
	if !strings.Contains(out, "Usage:") || strings.Contains(out, `"schema_version"`) || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, &fakeApp{version: "v1.2.3"}, "--json", "--version")
	requireExit(t, code, ExitOK)
	if out != "v1.2.3\n" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, &fakeApp{version: "v1.2.3"}, "--json", "--version", "--help")
	requireExit(t, code, ExitOK)
	if out != "v1.2.3\n" || errOut != "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, _, _ = execute(t, &fakeApp{}, "--help", "--cwd")
	requireExit(t, code, ExitUsage)
	code, _, _ = execute(t, &fakeApp{}, "--cwd", missing)
	requireExit(t, code, ExitUsage)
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
	code, out, errOut := execute(t, app, "--json", "doctor")
	requireExit(t, code, ExitError)
	if out != jsonOperationalEnvelope || errOut == "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, app, "doctor")
	requireExit(t, code, ExitError)
	if out != "" || !strings.Contains(errOut, "git: fail") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunJSONErrorEmitsUsageEnvelope(t *testing.T) {
	t.Run("validation failure", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := execute(t, &fakeApp{validateErr: errors.New("malformed configuration")}, "--json", "--cwd", dir, "config", "validate")
		requireExit(t, code, ExitUsage)
		if out != jsonUsageEnvelope || errOut == "" {
			t.Fatalf("out=%q err=%q", out, errOut)
		}
	})
	t.Run("resolution failure", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: [\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := execute(t, &fakeApp{}, "--json", "--cwd", dir, "config", "validate")
		requireExit(t, code, ExitUsage)
		if out != jsonUsageEnvelope || errOut == "" {
			t.Fatalf("out=%q err=%q", out, errOut)
		}
	})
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
	t.Run("json held emits lock envelope", func(t *testing.T) {
		code, out, errOut := execute(t, &fakeApp{runErr: &RecoveryError{Err: fmt.Errorf("lease busy: %w", held)}}, "--json", "run")
		requireExit(t, code, ExitLock)
		if out != jsonLockEnvelope {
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
		if out != jsonOperationalEnvelope || errOut == "" {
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
	emptyApp := &fakeApp{}
	if code := executeCode(t, emptyApp); code != ExitOK {
		t.Fatalf("empty args exit=%d", code)
	}
	if len(emptyApp.runInv.Args) != 0 {
		t.Fatalf("empty args=%#v", emptyApp.runInv.Args)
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

const (
	jsonOperationalEnvelope = "{\"schema_version\":1,\"error\":{\"kind\":\"operational\",\"message\":\"command failed\"}}\n"
	jsonUsageEnvelope       = "{\"schema_version\":1,\"error\":{\"kind\":\"usage\",\"message\":\"invalid command usage\"}}\n"
	jsonRecoveryEnvelope    = "{\"schema_version\":1,\"error\":{\"kind\":\"recovery_required\",\"message\":\"recovery required\"}}\n"
	jsonLockEnvelope        = "{\"schema_version\":1,\"error\":{\"kind\":\"lock_held\",\"message\":\"lock held\"}}\n"
)

type streamPolicyApp struct {
	*fakeApp
	streamOnly bool
	calls      int
}

func (a *streamPolicyApp) JSONStreamOnly(Invocation) bool {
	a.calls++
	return a.streamOnly
}

type errorPolicyApp struct {
	*fakeApp
	kind    string
	message string
	ok      bool
	codes   []int
}

func (a *errorPolicyApp) JSONError(code int) (string, string, bool) {
	a.codes = append(a.codes, code)
	return a.kind, a.message, a.ok
}

func executeApp(t *testing.T, app App, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut testBuffer
	code := runWithOpen(context.Background(), args, Streams{Out: &out, Err: &errOut}, app, defaultOpenExclusive)
	return code, out.String(), errOut.String()
}

func TestRunJSONErrorEnvelopes(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		err  error
		out  string
	}{
		{name: "operational", code: ExitError, err: errors.New("failure"), out: jsonOperationalEnvelope},
		{name: "usage", code: ExitUsage, err: &UsageError{Err: errors.New("usage")}, out: jsonUsageEnvelope},
		{name: "recovery", code: ExitRecovery, err: &RecoveryError{Err: errors.New("recover")}, out: jsonRecoveryEnvelope},
		{name: "lock", code: ExitLock, err: lockx.ErrHeld, out: jsonLockEnvelope},
		{name: "product 10", code: 10, err: &ExitCodeError{Code: 10, Err: errors.New("manual")}, out: jsonOperationalEnvelope},
		{name: "product 20", code: 20, err: &ExitCodeError{Code: 20, Err: errors.New("unknown")}, out: jsonOperationalEnvelope},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := execute(t, &fakeApp{runErr: tc.err}, "--json", "run")
			requireExit(t, code, tc.code)
			if out != tc.out || errOut == "" {
				t.Fatalf("out=%q want %q err=%q", out, tc.out, errOut)
			}
			if strings.Contains(out, `"recovery_required"`) && tc.code != ExitRecovery {
				t.Fatalf("product code used reserved recovery envelope: %q", out)
			}
		})
	}
}

func TestRunJSONParseAndCWDErrorsEmitEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "malformed global flag", args: []string{"--json", "--config="}},
		{name: "missing value", args: []string{"--json", "--cwd"}},
		{name: "invalid cwd", args: []string{"--json", "--cwd", filepath.Join(t.TempDir(), "missing"), "run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := execute(t, &fakeApp{}, tc.args...)
			requireExit(t, code, ExitUsage)
			if out != jsonUsageEnvelope || errOut == "" {
				t.Fatalf("out=%q err=%q", out, errOut)
			}
		})
	}
}

func TestRunJSONPreservesProducedResultOnFailure(t *testing.T) {
	app := &fakeApp{
		runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(`{"partial":true}`)) },
		runErr:   &ExitCodeError{Code: 10, Err: errors.New("manual action")},
	}
	code, out, errOut := execute(t, app, "--json", "run")
	requireExit(t, code, 10)
	if out != "{\"partial\":true}\n" || !strings.Contains(errOut, "manual action") || strings.Contains(out, "schema_version") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunJSONFramesBufferedSuccessResult(t *testing.T) {
	for _, payload := range []string{`{"ok":true}`, "{\"ok\":true}\n"} {
		app := &fakeApp{runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(payload)) }}
		code, out, errOut := execute(t, app, "--json", "run")
		requireExit(t, code, ExitOK)
		if out != "{\"ok\":true}\n" || errOut != "" {
			t.Fatalf("payload=%q out=%q err=%q", payload, out, errOut)
		}
	}
}

func TestRunJSONFramesBufferedFailureResult(t *testing.T) {
	for _, payload := range []string{`{"ok":false}`, "{\"ok\":false}\n"} {
		app := &fakeApp{
			runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(payload)) },
			runErr:   &ExitCodeError{Code: 10, Err: errors.New("manual action")},
		}
		code, out, errOut := execute(t, app, "--json", "run")
		requireExit(t, code, 10)
		if out != "{\"ok\":false}\n" || !strings.Contains(errOut, "manual action") || strings.Contains(out, "schema_version") {
			t.Fatalf("payload=%q out=%q err=%q", payload, out, errOut)
		}
	}
}

func TestRunJSONStreamPolicySuppressesEnvelopeAndNull(t *testing.T) {
	for _, tc := range []struct {
		name       string
		streamOnly bool
		runWrite   func(Invocation)
		runErr     error
		wantCode   int
		wantOut    string
		wantErr    string
	}{
		{name: "success empty", streamOnly: true, wantCode: ExitOK},
		{
			name:       "failure",
			streamOnly: true,
			runErr:     &ExitCodeError{Code: 10, Err: errors.New("manual action")},
			wantCode:   10,
			wantErr:    "manual action",
		},
		{
			name:       "buffered success",
			streamOnly: true,
			runWrite:   func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(`{"ok":true}`)) },
			wantCode:   ExitOK,
		},
		{
			name:       "buffered failure",
			streamOnly: true,
			runWrite:   func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(`{"ok":true}`)) },
			runErr:     &ExitCodeError{Code: 10, Err: errors.New("manual action")},
			wantCode:   10,
			wantErr:    "manual action",
		},
		{name: "false success", streamOnly: false, wantCode: ExitOK, wantOut: "null\n"},
		{
			name:       "false failure",
			streamOnly: false,
			runErr:     errors.New("boom"),
			wantCode:   ExitError,
			wantOut:    jsonOperationalEnvelope,
			wantErr:    "boom",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &streamPolicyApp{
				fakeApp:    &fakeApp{runWrite: tc.runWrite, runErr: tc.runErr},
				streamOnly: tc.streamOnly,
			}
			code, out, errOut := executeApp(t, app, "--json", "run")
			requireExit(t, code, tc.wantCode)
			if app.calls != 1 {
				t.Fatalf("policy calls=%d", app.calls)
			}
			if out != tc.wantOut {
				t.Fatalf("out=%q want %q", out, tc.wantOut)
			}
			if tc.wantErr == "" && errOut != "" {
				t.Fatalf("err=%q", errOut)
			}
			if tc.wantErr != "" && !strings.Contains(errOut, tc.wantErr) {
				t.Fatalf("err=%q missing %q", errOut, tc.wantErr)
			}
			if tc.wantOut != "" && strings.Contains(errOut, "schema_version") {
				t.Fatalf("envelope leaked to stderr: %q", errOut)
			}
		})
	}
}

func TestRunJSONMalformedBufferedOutputKeepsMappedExitCode(t *testing.T) {
	app := &fakeApp{
		runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte("not json")) },
		runErr:   &ExitCodeError{Code: 10, Err: errors.New("manual action")},
	}
	code, out, errOut := execute(t, app, "--json", "run")
	requireExit(t, code, 10)
	if out != jsonOperationalEnvelope || !strings.Contains(errOut, "manual action") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunJSONErrorPolicyOverridesProductCode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    int
		kind    string
		message string
		ok      bool
		wantOut string
	}{
		{
			name:    "code 10 custom",
			code:    10,
			kind:    "manual_action",
			message: "manual action required",
			ok:      true,
			wantOut: "{\"schema_version\":1,\"error\":{\"kind\":\"manual_action\",\"message\":\"manual action required\"}}\n",
		},
		{
			name:    "code 20 custom",
			code:    20,
			kind:    "conflict",
			message: "reconcile required",
			ok:      true,
			wantOut: "{\"schema_version\":1,\"error\":{\"kind\":\"conflict\",\"message\":\"reconcile required\"}}\n",
		},
		{
			name:    "policy declines",
			code:    10,
			kind:    "ignored",
			message: "ignored message",
			ok:      false,
			wantOut: jsonOperationalEnvelope,
		},
		{
			name:    "reserved recovery kind rejected",
			code:    10,
			kind:    "recovery_required",
			message: "custom recovery",
			ok:      true,
			wantOut: jsonOperationalEnvelope,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &errorPolicyApp{
				fakeApp: &fakeApp{runErr: &ExitCodeError{Code: tc.code, Err: errors.New("product failure")}},
				kind:    tc.kind,
				message: tc.message,
				ok:      tc.ok,
			}
			code, out, errOut := executeApp(t, app, "--json", "run")
			requireExit(t, code, tc.code)
			if out != tc.wantOut || errOut == "" {
				t.Fatalf("out=%q want %q err=%q", out, tc.wantOut, errOut)
			}
			if len(app.codes) != 1 || app.codes[0] != tc.code {
				t.Fatalf("policy codes=%v", app.codes)
			}
		})
	}
	t.Run("without policy product codes use operational envelope", func(t *testing.T) {
		for _, code := range []int{10, 20} {
			app := &fakeApp{runErr: &ExitCodeError{Code: code, Err: errors.New("product failure")}}
			got, out, errOut := execute(t, app, "--json", "run")
			requireExit(t, got, code)
			if out != jsonOperationalEnvelope || errOut == "" {
				t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
			}
		}
	})
	t.Run("shared codes ignore product overrides", func(t *testing.T) {
		for _, tc := range []struct {
			code int
			err  error
			out  string
		}{
			{code: ExitError, err: errors.New("failure"), out: jsonOperationalEnvelope},
			{code: ExitUsage, err: &UsageError{Err: errors.New("usage")}, out: jsonUsageEnvelope},
			{code: ExitRecovery, err: &RecoveryError{Err: errors.New("recover")}, out: jsonRecoveryEnvelope},
			{code: ExitLock, err: lockx.ErrHeld, out: jsonLockEnvelope},
		} {
			app := &errorPolicyApp{
				fakeApp: &fakeApp{runErr: tc.err},
				kind:    "custom",
				message: "custom message",
				ok:      true,
			}
			code, out, errOut := executeApp(t, app, "--json", "run")
			requireExit(t, code, tc.code)
			if out != tc.out || errOut == "" {
				t.Fatalf("code=%d out=%q want %q err=%q", tc.code, out, tc.out, errOut)
			}
			if len(app.codes) != 0 {
				t.Fatalf("policy consulted for shared code %d: %v", tc.code, app.codes)
			}
		}
	})
}

func TestRunJSONStreamPolicyScope(t *testing.T) {
	t.Run("init", func(t *testing.T) {
		dir := t.TempDir()
		app := &streamPolicyApp{fakeApp: &fakeApp{starter: []byte("version: 1\n")}, streamOnly: true}
		code, out, errOut := executeApp(t, app, "--json", "--cwd", dir, "init")
		requireExit(t, code, ExitOK)
		if errOut != "" || app.calls != 0 {
			t.Fatalf("err=%q calls=%d", errOut, app.calls)
		}
		var got initResult
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		if got.SchemaVersion != 1 || got.Path != filepath.Join(dir, "outflow.yaml") {
			t.Fatalf("init result=%+v", got)
		}
	})
	t.Run("config validate", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		app := &streamPolicyApp{fakeApp: &fakeApp{}, streamOnly: true}
		code, out, errOut := executeApp(t, app, "--json", "--cwd", dir, "config", "validate")
		requireExit(t, code, ExitOK)
		if errOut != "" || app.calls != 0 {
			t.Fatalf("err=%q calls=%d", errOut, app.calls)
		}
		var got validateResult
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		if got.SchemaVersion != 1 || got.Path != filepath.Join(dir, "outflow.yaml") || !got.Valid {
			t.Fatalf("validate result=%+v", got)
		}
	})
	t.Run("doctor", func(t *testing.T) {
		app := &streamPolicyApp{
			fakeApp:    &fakeApp{doctor: Report{Checks: []Check{{Name: "git", Status: "pass"}}}},
			streamOnly: true,
		}
		code, out, errOut := executeApp(t, app, "--json", "doctor")
		requireExit(t, code, ExitOK)
		if errOut != "" || app.calls != 0 {
			t.Fatalf("err=%q calls=%d", errOut, app.calls)
		}
		var got Report
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		if got.SchemaVersion != 1 || len(got.Checks) != 1 || got.Checks[0].Name != "git" {
			t.Fatalf("doctor result=%+v", got)
		}
	})
	t.Run("help and version", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{name: "help", args: []string{"--json", "--help"}, want: "Usage:"},
			{name: "version", args: []string{"--json", "--version"}, want: "v9.9.9\n"},
		} {
			app := &streamPolicyApp{fakeApp: &fakeApp{version: "v9.9.9"}, streamOnly: true}
			code, out, errOut := executeApp(t, app, tc.args...)
			requireExit(t, code, ExitOK)
			if errOut != "" || app.calls != 0 || !strings.Contains(out, tc.want) || strings.Contains(out, `"schema_version"`) {
				t.Fatalf("%s out=%q err=%q calls=%d", tc.name, out, errOut, app.calls)
			}
		}
	})
	t.Run("pre-dispatch failures", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		for _, args := range [][]string{
			{"--json", "--cwd"},
			{"--json", "--cwd", missing, "run"},
		} {
			app := &streamPolicyApp{fakeApp: &fakeApp{}, streamOnly: true}
			code, out, errOut := executeApp(t, app, args...)
			requireExit(t, code, ExitUsage)
			if out != jsonUsageEnvelope || errOut == "" || app.calls != 0 {
				t.Fatalf("args=%v out=%q err=%q calls=%d", args, out, errOut, app.calls)
			}
		}
	})
	t.Run("built-in failures", func(t *testing.T) {
		t.Run("init", func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("existing\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			app := &streamPolicyApp{fakeApp: &fakeApp{starter: []byte("version: 1\n")}, streamOnly: true}
			code, out, errOut := executeApp(t, app, "--json", "--cwd", dir, "init")
			requireExit(t, code, ExitError)
			if out != jsonOperationalEnvelope || errOut == "" || app.calls != 0 {
				t.Fatalf("out=%q err=%q calls=%d", out, errOut, app.calls)
			}
		})
		t.Run("config validate", func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			app := &streamPolicyApp{fakeApp: &fakeApp{validateErr: errors.New("invalid configuration")}, streamOnly: true}
			code, out, errOut := executeApp(t, app, "--json", "--cwd", dir, "config", "validate")
			requireExit(t, code, ExitUsage)
			if out != jsonUsageEnvelope || errOut == "" || app.calls != 0 {
				t.Fatalf("out=%q err=%q calls=%d", out, errOut, app.calls)
			}
		})
		t.Run("doctor", func(t *testing.T) {
			app := &streamPolicyApp{
				fakeApp:    &fakeApp{doctor: Report{Checks: []Check{{Name: "git", Status: "fail"}}}},
				streamOnly: true,
			}
			code, out, errOut := executeApp(t, app, "--json", "doctor")
			requireExit(t, code, ExitError)
			if out != jsonOperationalEnvelope || errOut == "" || app.calls != 0 {
				t.Fatalf("out=%q err=%q calls=%d", out, errOut, app.calls)
			}
		})
	})
}

func TestRunJSONPreDispatchModeUsesSharedScan(t *testing.T) {
	for _, tc := range sharedScanCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jsonRequested(tc.args); got != tc.wantJSON {
				t.Fatalf("jsonRequested(%#v)=%t, want %t", tc.args, got, tc.wantJSON)
			}
			if !tc.wantErr {
				return
			}
			code, out, errOut := execute(t, &fakeApp{}, tc.args...)
			requireExit(t, code, ExitUsage)
			if tc.wantJSON {
				if out != jsonUsageEnvelope || errOut == "" {
					t.Fatalf("args=%#v out=%q err=%q", tc.args, out, errOut)
				}
			} else if out != "" || errOut == "" {
				t.Fatalf("args=%#v out=%q err=%q", tc.args, out, errOut)
			}
		})
	}

	byName := make(map[string]sharedScanCase, len(sharedScanCases))
	for _, tc := range sharedScanCases {
		byName[tc.name] = tc
	}
	oldGetwd := currentWorkingDirectory
	currentWorkingDirectory = func() (string, error) { return "", errors.New("getwd failed") }
	defer func() { currentWorkingDirectory = oldGetwd }()

	for _, name := range []string{
		"json before command",
		"json with suffix is not global",
		"terminator stops global parsing",
	} {
		t.Run("invalid cwd "+name, func(t *testing.T) {
			tc := byName[name]
			code, out, errOut := execute(t, &fakeApp{}, tc.args...)
			requireExit(t, code, ExitUsage)
			if tc.wantJSON {
				if out != jsonUsageEnvelope || !strings.Contains(errOut, "invalid working directory") {
					t.Fatalf("args=%#v out=%q err=%q", tc.args, out, errOut)
				}
			} else if out != "" || !strings.Contains(errOut, "invalid working directory") {
				t.Fatalf("args=%#v out=%q err=%q", tc.args, out, errOut)
			}
		})
	}
}

func TestRunJSONConfigurationErrorRedaction(t *testing.T) {
	for _, form := range []struct {
		name    string
		makeErr func() error
	}{
		{
			name: "direct",
			makeErr: func() error {
				return &config.Error{Path: "secret-path", Err: errors.New("token s3cr3t-value")}
			},
		},
		{
			name: "wrapped",
			makeErr: func() error {
				return fmt.Errorf("context: %w", &config.Error{Path: "secret-path", Err: errors.New("token s3cr3t-value")})
			},
		},
	} {
		t.Run(form.name, func(t *testing.T) {
			requireRedacted := func(t *testing.T, errOut string) {
				t.Helper()
				if errOut != "configuration error\n" || strings.Contains(errOut, "secret-path") || strings.Contains(errOut, "s3cr3t-value") {
					t.Fatalf("err=%q", errOut)
				}
			}
			t.Run("built-in validation json", func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				app := &fakeApp{validateErr: form.makeErr()}
				code, out, errOut := execute(t, app, "--json", "--cwd", dir, "config", "validate")
				requireExit(t, code, ExitUsage)
				if out != jsonUsageEnvelope {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
			t.Run("built-in validation human", func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				app := &fakeApp{validateErr: form.makeErr()}
				code, out, errOut := execute(t, app, "--cwd", dir, "config", "validate")
				requireExit(t, code, ExitUsage)
				if out != "" {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
			t.Run("built-in doctor", func(t *testing.T) {
				app := &fakeApp{doctorErr: form.makeErr()}
				code, out, errOut := execute(t, app, "--json", "doctor")
				requireExit(t, code, ExitError)
				if out != jsonOperationalEnvelope {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
			t.Run("product without result", func(t *testing.T) {
				app := &fakeApp{runErr: form.makeErr()}
				code, out, errOut := execute(t, app, "--json", "run")
				requireExit(t, code, ExitError)
				if out != jsonOperationalEnvelope {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
			t.Run("product with result", func(t *testing.T) {
				app := &fakeApp{
					runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(`{"ok":true}`)) },
					runErr:   form.makeErr(),
				}
				code, out, errOut := execute(t, app, "--json", "run")
				requireExit(t, code, ExitError)
				if out != "{\"ok\":true}\n" {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
			t.Run("product code 10 with result", func(t *testing.T) {
				app := &fakeApp{
					runWrite: func(inv Invocation) { _, _ = inv.Streams.Out.Write([]byte(`{"ok":true}`)) },
					runErr:   &ExitCodeError{Code: 10, Err: form.makeErr()},
				}
				code, out, errOut := execute(t, app, "--json", "run")
				requireExit(t, code, 10)
				if out != "{\"ok\":true}\n" {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
			t.Run("stream-only failure", func(t *testing.T) {
				app := &streamPolicyApp{fakeApp: &fakeApp{runErr: form.makeErr()}, streamOnly: true}
				code, out, errOut := executeApp(t, app, "--json", "run")
				requireExit(t, code, ExitError)
				if out != "" {
					t.Fatalf("out=%q", out)
				}
				requireRedacted(t, errOut)
			})
		})
	}
}

func TestRunConfigValidateRedactsOrdinaryValidatorError(t *testing.T) {
	const secret = "distinctive-secret-value"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &fakeApp{validateErr: errors.New("validator saw " + secret)}
	code, out, errOut := execute(t, app, "--json", "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitUsage)
	if out != jsonUsageEnvelope || errOut != "configuration error\n" || strings.Contains(errOut, secret) {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
	code, out, errOut = execute(t, app, "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitUsage)
	if out != "" || errOut != "configuration error\n" || strings.Contains(errOut, secret) {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunConfigurationErrorExitMapping(t *testing.T) {
	configErr := func() error {
		return &config.Error{Path: "secret-path", Err: errors.New("token s3cr3t-value")}
	}
	t.Run("built-in config validate exits 2 and redacts", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "outflow.yaml"), []byte("version: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		app := &fakeApp{validateErr: configErr()}
		code, out, errOut := execute(t, app, "--cwd", dir, "config", "validate")
		requireExit(t, code, ExitUsage)
		if out != "" || errOut != "configuration error\n" || strings.Contains(errOut, "s3cr3t-value") || strings.Contains(errOut, "secret-path") {
			t.Fatalf("out=%q err=%q", out, errOut)
		}
	})
	t.Run("product usage error wrapping config error exits 2", func(t *testing.T) {
		app := &fakeApp{runErr: &UsageError{Err: fmt.Errorf("context: %w", configErr())}}
		code, out, errOut := execute(t, app, "run")
		requireExit(t, code, ExitUsage)
		if out != "" || errOut != "configuration error\n" || strings.Contains(errOut, "s3cr3t-value") || strings.Contains(errOut, "secret-path") {
			t.Fatalf("out=%q err=%q", out, errOut)
		}
	})
	t.Run("product bare config error exits 1", func(t *testing.T) {
		app := &fakeApp{runErr: configErr()}
		code, out, errOut := execute(t, app, "run")
		requireExit(t, code, ExitError)
		if out != "" || errOut != "configuration error\n" || strings.Contains(errOut, "s3cr3t-value") || strings.Contains(errOut, "secret-path") {
			t.Fatalf("out=%q err=%q", out, errOut)
		}
	})
}

func TestWriteJSONErrorZeroWritesNothing(t *testing.T) {
	var out testBuffer
	writeJSONError(&out, &fakeApp{}, 0)
	if out.String() != "" {
		t.Fatalf("out=%q", out.String())
	}
}

func TestFailResultZeroCodeWritesDiagnosticOnly(t *testing.T) {
	var out, errOut testBuffer
	app := &errorPolicyApp{fakeApp: &fakeApp{}, kind: "custom", message: "custom message", ok: true}
	code := failResult(Streams{Out: &out, Err: &errOut}, app, true, 0, errors.New("diag"))
	if code != 0 || out.String() != "" || errOut.String() != "diag\n" || len(app.codes) != 0 {
		t.Fatalf("code=%d out=%q err=%q codes=%v", code, out.String(), errOut.String(), app.codes)
	}
}
