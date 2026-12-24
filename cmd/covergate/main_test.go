package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/outelier/core/internal/covergate"
	"github.com/outelier/core/internal/testgit"
)

func TestMain(m *testing.M) {
	if err := testgit.IsolateGitEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func TestRunUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "usage") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "--timeout") {
		t.Fatalf("collect usage missing --timeout: %q", stderr.String())
	}

	stderr.Reset()
	if code := run([]string{"merge"}, &stdout, &stderr); code != 2 {
		t.Fatalf("merge exit = %d, want 2 before merge is implemented", code)
	}
}

func testExecutablePath(dir, name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, name)
}

func cliCoverageRun(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

const goArgumentRecorderSource = `package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
)

func main() {
	args := os.Args[1:]
	if dir := os.Getenv("COVERGATE_TEST_GO_LOG"); dir != "" {
		data, err := json.Marshal(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		file, err := os.CreateTemp(dir, "call-*.json")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if _, err := file.Write(data); err != nil {
			file.Close()
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := file.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	realGo := os.Getenv("COVERGATE_TEST_REAL_GO")
	if realGo == "" {
		fmt.Fprintln(os.Stderr, "covergate test wrapper: missing real go path")
		os.Exit(1)
	}
	cmd := exec.Command(realGo, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

func installGoArgumentRecorder(t *testing.T) string {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("locate go: %v", err)
	}
	realGo, err = filepath.Abs(realGo)
	if err != nil {
		t.Fatalf("resolve go: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module covergategowrapper\n\ngo 1.27.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(goArgumentRecorderSource), 0o644); err != nil {
		t.Fatal(err)
	}
	binary := testExecutablePath(dir, "go")
	build := exec.Command(realGo, "build", "-o", binary, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go argument recorder: %v\n%s", err, out)
	}
	logDir := t.TempDir()
	t.Setenv("COVERGATE_TEST_GO_LOG", logDir)
	t.Setenv("COVERGATE_TEST_REAL_GO", realGo)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logDir
}

func readRecordedTestTimeouts(t *testing.T, logDir string) (statement, decision []string) {
	t.Helper()
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read go argument log: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("unexpected directory in go argument log: %s", entry.Name())
		}
		data, err := os.ReadFile(filepath.Join(logDir, entry.Name()))
		if err != nil {
			t.Fatalf("read go argument log entry: %v", err)
		}
		var args []string
		if err := json.Unmarshal(data, &args); err != nil {
			t.Fatalf("decode go argument log entry: %v", err)
		}
		if len(args) == 0 || args[0] != "test" {
			continue
		}
		hasStatement := false
		hasDecision := false
		for _, arg := range args {
			if arg == "-covermode=atomic" {
				hasStatement = true
			}
			if strings.HasPrefix(arg, "-overlay=") {
				hasDecision = true
			}
		}
		switch {
		case hasStatement && !hasDecision:
			if statement != nil {
				t.Fatalf("duplicate statement go test call: %v", args)
			}
			statement = args
		case hasDecision && !hasStatement:
			if decision != nil {
				t.Fatalf("duplicate decision go test call: %v", args)
			}
			decision = args
		default:
			t.Fatalf("unexpected go test call: %v", args)
		}
	}
	if statement == nil || decision == nil {
		t.Fatalf("go test calls = statement %v, decision %v; want both", statement, decision)
	}
	return statement, decision
}

func requireSingleTestTimeout(t *testing.T, phase string, args []string, want string) {
	t.Helper()
	count := 0
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if !strings.HasPrefix(lower, "-timeout") &&
			!strings.HasPrefix(lower, "--timeout") &&
			!strings.HasPrefix(lower, "-test.timeout") &&
			!strings.HasPrefix(lower, "--test.timeout") {
			continue
		}
		if !strings.HasPrefix(arg, "-timeout=") {
			t.Fatalf("unexpected %s timeout spelling %q in %v", phase, arg, args)
		}
		count++
		if arg != want {
			t.Fatalf("%s timeout arg = %q, want %q in %v", phase, arg, want, args)
		}
	}
	if count != 1 {
		t.Fatalf("%s timeout args = %d, want 1 in %v", phase, count, args)
	}
}

func TestRunRejectsInvalidCommandsAndArguments(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	outFile := filepath.Join(t.TempDir(), "out-file")
	if err := os.WriteFile(outFile, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()
	tests := []struct {
		name   string
		args   []string
		code   int
		stderr []string
	}{
		{name: "no arguments", args: nil, code: 2, stderr: []string{"usage"}},
		{name: "unknown command", args: []string{"inspect"}, code: 2, stderr: []string{"usage"}},
		{name: "collect missing out", args: []string{"collect"}, code: 2, stderr: []string{"--out"}},
		{name: "collect unknown flag", args: []string{"collect", "--wat"}, code: 2, stderr: []string{"not defined"}},
		{name: "collect extra argument", args: []string{"collect", "--out", emptyDir, "extra"}, code: 2, stderr: []string{"unexpected arguments"}},
		{name: "collect operation rejection", args: []string{"collect", "--out", outFile}, code: 1, stderr: []string{"covergate:", "not a directory"}},
		{name: "merge missing reports", args: []string{"merge"}, code: 2, stderr: []string{"--reports"}},
		{name: "merge unknown flag", args: []string{"merge", "--wat"}, code: 2, stderr: []string{"not defined"}},
		{name: "merge extra argument", args: []string{"merge", "--reports", emptyDir, "extra"}, code: 2, stderr: []string{"unexpected arguments"}},
		{name: "merge operation rejection", args: []string{"merge", "--reports", filepath.Join(t.TempDir(), "missing")}, code: 1, stderr: []string{"covergate:", "GITHUB_SHA"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := cliCoverageRun(tt.args...)
			if code != tt.code {
				t.Fatalf("exit = %d, want %d; stderr = %q", code, tt.code, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			for _, part := range tt.stderr {
				if !strings.Contains(stderr, part) {
					t.Fatalf("stderr = %q, want substring %q", stderr, part)
				}
			}
		})
	}
	info, err := os.Stat(outFile)
	if err != nil {
		t.Fatalf("rejected --out file was replaced: %v", err)
	}
	if info.IsDir() {
		t.Fatal("rejected --out file became a directory")
	}
	entries, err := os.ReadDir(emptyDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected arguments wrote artifacts: %v", entries)
	}

	timeoutCases := []struct {
		name   string
		suffix []string
		stderr string
	}{
		{name: "missing timeout value", suffix: []string{"--timeout"}, stderr: "timeout"},
		{name: "malformed timeout", suffix: []string{"--timeout=bogus"}, stderr: "timeout"},
		{name: "zero timeout", suffix: []string{"--timeout=0s"}, stderr: "--timeout"},
		{name: "bare zero timeout", suffix: []string{"--timeout=0"}, stderr: "--timeout"},
		{name: "negative timeout", suffix: []string{"--timeout=-1s"}, stderr: "--timeout"},
	}
	for _, tc := range timeoutCases {
		for _, target := range []string{"absent", "populated"} {
			t.Run("collect "+tc.name+" "+target, func(t *testing.T) {
				var out string
				known := map[string][]byte{}
				if target == "absent" {
					out = filepath.Join(t.TempDir(), "absent")
				} else {
					out = t.TempDir()
					for name, content := range map[string]string{
						"inventory.json": "known inventory\n",
						"report.json":    "known report\n",
						"failure.json":   "known failure\n",
						"sentinel.txt":   "known sentinel\n",
					} {
						data := []byte(content)
						known[name] = data
						if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
							t.Fatal(err)
						}
					}
				}
				args := append([]string{"collect", "--out", out}, tc.suffix...)
				code, stdout, stderr := cliCoverageRun(args...)
				if code != 2 {
					t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr)
				}
				if stdout != "" {
					t.Fatalf("stdout = %q, want empty", stdout)
				}
				if !strings.Contains(stderr, tc.stderr) {
					t.Fatalf("stderr = %q, want substring %q", stderr, tc.stderr)
				}
				if target == "absent" {
					if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
						t.Fatalf("invalid timeout touched absent --out: %v", statErr)
					}
					entries, readErr := os.ReadDir(filepath.Dir(out))
					if readErr != nil {
						t.Fatal(readErr)
					}
					if len(entries) != 0 {
						t.Fatalf("invalid timeout created entries: %v", entries)
					}
					return
				}
				entries, readErr := os.ReadDir(out)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if len(entries) != len(known) {
					t.Fatalf("--out entries changed: %v", entries)
				}
				for name, want := range known {
					got, readErr := os.ReadFile(filepath.Join(out, name))
					if readErr != nil {
						t.Fatalf("read %s: %v", name, readErr)
					}
					if !bytes.Equal(got, want) {
						t.Fatalf("%s = %q, want %q", name, got, want)
					}
				}
			})
		}
	}
}

func TestRunMergeRequiresReports(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"merge"}, &stdout, &stderr); code != 2 {
		t.Fatalf("merge exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "--reports") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunMergeRejectsMissingReportsDirectory(t *testing.T) {
	var stdout, stderr bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing")
	code := run([]string{"merge", "--reports", missing}, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("merge exit = 0 for missing reports directory")
	}
}

func TestRunRequiresOut(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"collect"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "--out") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestCollectCommandSubprocess(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary := testExecutablePath(t.TempDir(), "covergate")
	build := exec.Command("go", "build", "-o", binary, "./cmd/covergate")
	build.Dir = root
	build.Env = os.Environ()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build covergate: %v\n%s", err, out)
	}

	fixture := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(fixture, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/cli\n\ngo 1.27.5\n")
	write("lib.go", "package cli\n\nfunc Decide(flag bool) bool {\n\tif flag {\n\t\treturn true\n\t}\n\treturn false\n}\n")
	write("lib_test.go", "package cli\n\nimport \"testing\"\n\nfunc TestDecide(t *testing.T) {\n\tif !Decide(true) || Decide(false) {\n\t\tt.Fatal(\"bad decision\")\n\t}\n}\n")

	out := filepath.Join(t.TempDir(), "coverage")
	cmd := exec.Command(binary, "collect", "--out", out, "--timeout=20m")
	cmd.Dir = fixture
	cmd.Env = append(os.Environ(), "GITHUB_SHA=")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("collect subprocess: %v\n%s", err, output)
	}
	for _, name := range []string{"inventory.json", "report.json"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Fatalf("%s missing after successful subprocess: %v", name, err)
		}
	}
}

func TestRunCollectDefaultsTimeout(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := writeCollectFixture(t)
	logDir := installGoArgumentRecorder(t)
	t.Chdir(root)
	out := filepath.Join(t.TempDir(), "coverage")
	code, stdout, stderr := cliCoverageRun("collect", "--out", out)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	for _, name := range []string{"inventory.json", "report.json"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Fatalf("%s missing after omitted --timeout: %v", name, err)
		}
	}
	statement, decision := readRecordedTestTimeouts(t, logDir)
	requireSingleTestTimeout(t, "statement", statement, "-timeout=10m0s")
	requireSingleTestTimeout(t, "decision", decision, "-timeout=10m0s")
}

func TestRunCollectFailureExitsNonzero(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/fail\n\ngo 1.27.5\n")
	write("lib.go", "package fail\n\nfunc Decide(flag bool) bool { return flag }\n")
	write("lib_test.go", `package fail

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDecide(t *testing.T) {
	if out := os.Getenv("COVERGATE_TEST_OUT"); out != "" {
		for _, name := range []string{"inventory.json", "failure.json"} {
			dir := filepath.Join(out, name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "block"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Fatal("forced failure")
}
`)
	t.Chdir(root)
	out := filepath.Join(t.TempDir(), "coverage")
	t.Setenv("COVERGATE_TEST_OUT", out)
	code, stdout, stderr := cliCoverageRun("collect", "--out", out)
	if code == 0 {
		t.Fatalf("collect exit = 0 after failure; stdout = %q", stdout)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "forced failure") {
		t.Fatalf("stderr = %q, want collection failure", stderr)
	}
	if !strings.Contains(stderr, "inventory.json") {
		t.Fatalf("stderr = %q, want cleanup failure", stderr)
	}
	if !strings.Contains(stderr, "failure.json") {
		t.Fatalf("stderr = %q, want failure-record write failure", stderr)
	}
}

func writeCollectFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/defaults\n\ngo 1.27.5\n")
	write("lib.go", "package defaults\n\nfunc Decide(flag bool) bool {\n\tif flag {\n\t\treturn true\n\t}\n\treturn false\n}\n")
	write("lib_test.go", "package defaults\n\nimport \"testing\"\n\nfunc TestDecide(t *testing.T) {\n\tif !Decide(true) || Decide(false) {\n\t\tt.Fatal(\"bad decision\")\n\t}\n}\n")
	return root
}

func TestMergeCommandSubprocess(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary := testExecutablePath(t.TempDir(), "covergate")
	build := exec.Command("go", "build", "-o", binary, "./cmd/covergate")
	build.Dir = root
	build.Env = os.Environ()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build covergate: %v\n%s", err, out)
	}

	fixture := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(fixture, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/cli\n\ngo 1.27.5\n")
	write("lib.go", "package cli\n\nfunc Decide(flag bool) bool {\n\tif flag {\n\t\treturn true\n\t}\n\treturn false\n}\n")
	write("lib_test.go", "package cli\n\nimport \"testing\"\n\nfunc TestDecide(t *testing.T) {\n\tif !Decide(true) || Decide(false) {\n\t\tt.Fatal(\"bad decision\")\n\t}\n}\n")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = fixture
		cmd.Env = os.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "user.email", "cli@example.invalid")
	git("config", "user.name", "CLI")
	git("add", ".")
	git("commit", "-q", "-m", "fixture")
	sha := strings.TrimSpace(git("rev-parse", "HEAD"))
	t.Setenv("GITHUB_SHA", sha)

	collected := filepath.Join(t.TempDir(), "collected")
	if err := covergate.Collect(covergate.Options{Dir: fixture, Out: collected}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	inventory, err := covergate.ReadInventory(filepath.Join(collected, "inventory.json"))
	if err != nil {
		t.Fatalf("ReadInventory: %v", err)
	}
	report, err := covergate.ReadReport(filepath.Join(collected, "report.json"))
	if err != nil {
		t.Fatalf("ReadReport: %v", err)
	}

	platforms := []covergate.Platform{
		{GOOS: "linux", GOARCH: "amd64"},
		{GOOS: "linux", GOARCH: "arm64"},
		{GOOS: "darwin", GOARCH: "amd64"},
		{GOOS: "darwin", GOARCH: "arm64"},
		{GOOS: "windows", GOARCH: "amd64"},
		{GOOS: "windows", GOARCH: "arm64"},
	}
	reports := filepath.Join(t.TempDir(), "reports")
	for _, platform := range platforms {
		dir := filepath.Join(reports, "coverage-"+platform.GOOS+"-"+platform.GOARCH)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create report directory: %v", err)
		}
		inventory.Platform = platform
		report.Platform = platform
		digest, err := covergate.WriteInventory(dir, inventory)
		if err != nil {
			t.Fatalf("WriteInventory: %v", err)
		}
		report.InventorySHA256 = digest
		if err := covergate.WriteReport(dir, report); err != nil {
			t.Fatalf("WriteReport: %v", err)
		}
	}

	cmd := exec.Command(binary, "merge", "--reports", reports)
	cmd.Dir = fixture
	cmd.Env = os.Environ()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("merge subprocess: %v\n%s", err, output)
	}
}
