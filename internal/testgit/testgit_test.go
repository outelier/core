package testgit

import (
	"os"
	"testing"
)

func unsetEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

func TestIsolateGitEnvironmentClearsInheritedGitEnvironment(t *testing.T) {
	unsetEnv(t, isolatedEnv)
	t.Setenv("GIT_INDEX_FILE", "/disposable/ignored-index")

	if err := IsolateGitEnvironment(); err != nil {
		t.Fatalf("IsolateGitEnvironment: %v", err)
	}
	if _, ok := os.LookupEnv("GIT_INDEX_FILE"); ok {
		t.Fatal("inherited GIT_INDEX_FILE was not cleared")
	}
	if got := os.Getenv(isolatedEnv); got != "1" {
		t.Fatalf("isolated marker = %q, want 1", got)
	}
}

func TestIsolateGitEnvironmentNoopForFixtureReexec(t *testing.T) {
	t.Setenv(isolatedEnv, "1")
	t.Setenv("GIT_INDEX_FILE", "/disposable/fixture-index")

	if err := IsolateGitEnvironment(); err != nil {
		t.Fatalf("IsolateGitEnvironment: %v", err)
	}
	if got := os.Getenv("GIT_INDEX_FILE"); got != "/disposable/fixture-index" {
		t.Fatalf("GIT_INDEX_FILE = %q, want fixture value preserved", got)
	}
}

func TestIsolateGitEnvironmentClearsLocalVariables(t *testing.T) {
	unsetEnv(t, isolatedEnv)
	t.Setenv("GIT_INDEX_FILE", "/disposable/next-index.lock")
	t.Setenv("GIT_DIR", "/disposable/repo/.git")
	t.Setenv("GIT_WORK_TREE", "/disposable/repo")

	if err := IsolateGitEnvironment(); err != nil {
		t.Fatalf("IsolateGitEnvironment: %v", err)
	}
	for _, name := range []string{"GIT_INDEX_FILE", "GIT_DIR", "GIT_WORK_TREE"} {
		if _, ok := os.LookupEnv(name); ok {
			t.Fatalf("%s still set after isolation", name)
		}
	}
	if got := os.Getenv(isolatedEnv); got != "1" {
		t.Fatalf("%s = %q, want 1", isolatedEnv, got)
	}
}

func TestIsolateGitEnvironmentReportsProbeFailure(t *testing.T) {
	unsetEnv(t, isolatedEnv)
	t.Setenv("GIT_INDEX_FILE", "/disposable/next-index.lock")
	t.Setenv("PATH", "")

	err := IsolateGitEnvironment()
	if err == nil {
		t.Fatal("IsolateGitEnvironment ignored a missing git probe")
	}
	if got := os.Getenv("GIT_INDEX_FILE"); got != "/disposable/next-index.lock" {
		t.Fatalf("GIT_INDEX_FILE = %q, want it untouched after probe failure", got)
	}
}
