package main

import (
	"bytes"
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
	cmd := exec.Command(binary, "collect", "--out", out)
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
