package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/outelier/core/config"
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
	path := filepath.Join(dir, "outgit.yaml")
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
		want := "outgit:\n  version: 1\n  name: x\n"
		if string(data) != want {
			t.Fatalf("%s data=%q", name, data)
		}
	}
}

func TestRunInitDryRunDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	app := &fakeApp{starter: []byte("version: 1\n")}
	requireExit(t, executeCode(t, app, "--cwd", dir, "--dry-run", "init"), ExitOK)
	if _, err := os.Stat(filepath.Join(dir, "outgit.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat err=%v", err)
	}
}

func TestRunInitUsesAtomicCreate(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outgit.yaml")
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

func TestRunValidateUsesResolvedSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outgit.yaml")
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
	path := filepath.Join(dir, "outgit.yaml")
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
	if err := os.WriteFile(filepath.Join(dir, "outgit.yaml"), []byte("version: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := execute(t, &fakeApp{validateErr: errors.New("malformed configuration")}, "--json", "--cwd", dir, "config", "validate")
	requireExit(t, code, ExitUsage)
	if out != "" || errOut == "" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunMapsExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{{"nil", nil, ExitOK}, {"usage", &UsageError{Err: errors.New("bad")}, ExitUsage}, {"recovery", &RecoveryError{Err: errors.New("recover")}, ExitRecovery}, {"error", errors.New("fail"), ExitError}} {
		t.Run(tc.name, func(t *testing.T) { requireExit(t, executeCode(t, &fakeApp{runErr: tc.err}, "run"), tc.want) })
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
	if err := os.WriteFile(filepath.Join(dir, "outgit.yaml"), []byte("token: s3cr3t-value\n"), 0o644); err != nil {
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
	if err := os.WriteFile(filepath.Join(dir, "outgit.yaml"), []byte("version: 1\n"), 0o644); err != nil {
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
	if err := os.WriteFile(filepath.Join(dir, "outgit.yaml"), []byte("version: 1\n"), 0o644); err != nil {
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
	if err := os.WriteFile(filepath.Join(dir, "outgit.yaml"), []byte("version: 1\n"), 0o644); err != nil {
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
		if len(got) != 2 || got["schema_version"] != float64(1) || got["path"] != filepath.Join(dir, "outgit.yaml") {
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
	if err := os.WriteFile(filepath.Join(dir, "outgit.yaml"), []byte("version: 1\n"), 0o644); err != nil {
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
