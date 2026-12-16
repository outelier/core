package gitx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/outelier/core/execx"
)

func TestDiscoverRoot(t *testing.T) {
	repo := newRepositoryFixture(t)
	nested := filepath.Join(repo, "nested", "directory")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	discovered, err := Discover(context.Background(), nested)
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, discovered.Root, repo)
}

func TestDiscoverLinkedWorktree(t *testing.T) {
	mainRepo := newRepositoryFixture(t)
	commitFixture(t, mainRepo)
	gitFixture(t, mainRepo, "branch", "fixture-branch")
	worktree := filepath.Join(t.TempDir(), "linked")
	gitFixture(t, mainRepo, "worktree", "add", worktree, "fixture-branch")

	discovered, err := Discover(context.Background(), worktree)
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, discovered.Root, worktree)
	if !strings.Contains(filepath.ToSlash(discovered.GitDir), "/worktrees/") {
		t.Fatalf("GitDir = %q, want a linked-worktree git directory", discovered.GitDir)
	}
	if !filepath.IsAbs(discovered.IndexPath) {
		t.Fatalf("IndexPath = %q, want absolute path", discovered.IndexPath)
	}
	if _, err := os.Stat(discovered.IndexPath); err != nil {
		t.Fatalf("stat discovered index %q: %v", discovered.IndexPath, err)
	}
}

func TestDiscoverOutsideRepository(t *testing.T) {
	_, err := Discover(context.Background(), t.TempDir())
	if !errors.Is(err, ErrNotRepository) {
		t.Fatalf("error = %v, want ErrNotRepository", err)
	}
}

func TestDiscoverPreservesCancellation(t *testing.T) {
	repo := newRepositoryFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Discover(ctx, repo)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotRepository) {
		t.Fatalf("error = %v, want context cancellation without ErrNotRepository", err)
	}
}

func TestDiscoverEmptyCWD(t *testing.T) {
	_, err := Discover(context.Background(), "")
	if !errors.Is(err, ErrEmptyCWD) {
		t.Fatalf("error = %v, want ErrEmptyCWD", err)
	}
}

func TestRepositoryRunUsesIsolatedEnv(t *testing.T) {
	repo := newRepositoryFixture(t)
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	gitDir, err := discovered.Run(context.Background(), "rev-parse", "--git-dir")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(gitDir), discovered.GitDir)

	index, err := discovered.Run(context.Background(), "rev-parse", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(index), discovered.IndexPath)
}

func TestDiscoverAndRunUseEffectiveIndex(t *testing.T) {
	repo := newRepositoryFixture(t)
	indexDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alternateIndex := filepath.Join(indexDir, "alternate-index")
	t.Setenv("GIT_INDEX_FILE", alternateIndex)

	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, discovered.IndexPath, alternateIndex)

	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "ignored-index"))
	index, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(index), alternateIndex)
}

func TestDiscoverUsesRelativeEffectiveIndexFromWorktree(t *testing.T) {
	repo := newRepositoryFixture(t)
	nested := filepath.Join(repo, "nested")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_INDEX_FILE", "alternate/index")
	discovered, err := Discover(context.Background(), nested)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(discovered.Root, "alternate", "index")
	if discovered.IndexPath != want {
		t.Fatalf("IndexPath = %q, want %q", discovered.IndexPath, want)
	}
}

func TestDiscoverEmptyEffectiveIndexUsesDefault(t *testing.T) {
	repo := newRepositoryFixture(t)
	t.Setenv("GIT_INDEX_FILE", "")
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(discovered.GitDir, "index")
	if discovered.IndexPath != want {
		t.Fatalf("IndexPath = %q, want %q", discovered.IndexPath, want)
	}
}

func TestDiscoverPreservesEffectiveIndexSymlink(t *testing.T) {
	repo := newRepositoryFixture(t)
	physical, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(physical, "index")
	if err := os.WriteFile(target, []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(physical, "index-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Setenv("GIT_INDEX_FILE", link)
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if discovered.IndexPath != link {
		t.Fatalf("IndexPath = %q, want symlink path %q", discovered.IndexPath, link)
	}
}

func TestDiscoverRejectsNonAbsoluteQueryOutput(t *testing.T) {
	_, err := discoverWithQuery(context.Background(), t.TempDir(), func(context.Context, string, ...string) (string, error) {
		return "relative/path\n", nil
	})
	if !errors.Is(err, ErrNotRepository) {
		t.Fatalf("error = %v, want ErrNotRepository", err)
	}
	if !strings.HasPrefix(err.Error(), ErrNotRepository.Error()+":") {
		t.Fatalf("error = %v, want wrapped discovery detail", err)
	}
}

func TestStripOneLineEnding(t *testing.T) {
	const filename = "filename\r"
	if got := stripOneLineEnding(filename+"\n", false); got != filename {
		t.Fatalf("stripOneLineEnding(LF, POSIX) = %q, want %q", got, filename)
	}
	if got := stripOneLineEnding(filename+"\r\n", false); got != filename+"\r" {
		t.Fatalf("stripOneLineEnding(CRLF, POSIX) = %q, want %q", got, filename+"\r")
	}
	if got := stripOneLineEnding(filename+"\r\n", true); got != filename {
		t.Fatalf("stripOneLineEnding(CRLF, Windows) = %q, want %q", got, filename)
	}
	if got := stripOneLineEnding(filename, false); got != filename {
		t.Fatalf("stripOneLineEnding(no ending) = %q, want %q", got, filename)
	}
}

func TestRepositoryRunRejectsForeignRepositoryEnvironment(t *testing.T) {
	repo := newRepositoryFixture(t)
	commitFixture(t, repo)
	foreign := newRepositoryFixture(t)
	commitFixture(t, foreign)
	if err := os.WriteFile(filepath.Join(foreign, "foreign.txt"), []byte("foreign\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, foreign, "add", "foreign.txt")
	gitFixture(t, foreign, "commit", "--quiet", "--no-gpg-sign", "-m", "foreign")

	capturedHead := strings.TrimSpace(string(gitFixture(t, repo, "rev-parse", "HEAD")))
	foreignHead := strings.TrimSpace(string(gitFixture(t, foreign, "rev-parse", "HEAD")))
	if capturedHead == foreignHead {
		t.Fatal("fixture commits unexpectedly identical")
	}

	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	redirections := []struct {
		name  string
		key   string
		value string
	}{
		{"common dir", "GIT_COMMON_DIR", filepath.Join(foreign, ".git")},
		{"object directory", "GIT_OBJECT_DIRECTORY", filepath.Join(foreign, ".git", "objects")},
	}
	for _, tc := range redirections {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)

			head, err := discovered.Run(context.Background(), "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(head)) != capturedHead {
				t.Fatalf("HEAD = %q, want captured %q", strings.TrimSpace(string(head)), capturedHead)
			}

			commonDir, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-common-dir")
			if err != nil {
				t.Fatal(err)
			}
			assertSamePath(t, string(commonDir), discovered.GitDir)

			if _, err := discovered.Run(context.Background(), "cat-file", "-e", foreignHead); err == nil {
				t.Fatalf("foreign object %s is reachable through %s", foreignHead, tc.key)
			}
		})
	}
}

func TestRepositoryRunPreservesLinkedWorktreeIndexAndConfig(t *testing.T) {
	mainRepo := newRepositoryFixture(t)
	commitFixture(t, mainRepo)
	gitFixture(t, mainRepo, "branch", "fixture-branch")
	worktree := filepath.Join(t.TempDir(), "linked")
	gitFixture(t, mainRepo, "worktree", "add", worktree, "fixture-branch")
	foreign := newRepositoryFixture(t)

	indexDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(indexDir, "index")
	if err := os.WriteFile(target, []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(indexDir, "index-link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Setenv("GIT_INDEX_FILE", link)

	discovered, err := Discover(context.Background(), worktree)
	if err != nil {
		t.Fatal(err)
	}
	if discovered.IndexPath != link {
		t.Fatalf("IndexPath = %q, want symlink path %q", discovered.IndexPath, link)
	}

	t.Setenv("GIT_COMMON_DIR", filepath.Join(foreign, ".git"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(foreign, ".git", "objects"))
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "ignored-index"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "outelier.gitx.preserved")
	t.Setenv("GIT_CONFIG_VALUE_0", "yes")

	gitDir, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(gitDir), discovered.GitDir)

	commonDir, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(commonDir), filepath.Join(mainRepo, ".git"))

	index, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(index), link)

	config, err := discovered.Run(context.Background(), "config", "--get", "outelier.gitx.preserved")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(config)) != "yes" {
		t.Fatalf("preserved config = %q, want %q", strings.TrimSpace(string(config)), "yes")
	}
}

func TestRepositoryRunReturnsStdout(t *testing.T) {
	repo := newRepositoryFixture(t)
	commitFixture(t, repo)
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	want := strings.TrimSuffix(string(gitFixture(t, repo, "rev-parse", "HEAD")), "\n")
	got, err := discovered.Run(context.Background(), "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want+"\n" {
		t.Fatalf("stdout = %q, want %q", got, want+"\n")
	}
}

func TestRepositoryRunPropagatesFailure(t *testing.T) {
	repo := newRepositoryFixture(t)
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	_, err = discovered.Run(context.Background(), "definitely-not-a-git-command")
	var exitErr *execx.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("error = %T %v, want *execx.ExitError", err, err)
	}
}

func TestRepositoryRunRejectsEmptyArgv(t *testing.T) {
	repo := newRepositoryFixture(t)
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	_, err = discovered.Run(context.Background())
	if !errors.Is(err, ErrEmptyGitArgv) {
		t.Fatalf("error = %v, want ErrEmptyGitArgv", err)
	}
}

func TestRepositoryRunPreservesDiscoveryCommonDir(t *testing.T) {
	t.Run("absolute", func(t *testing.T) {
		repo := newRepositoryFixture(t)
		common := newRepositoryFixture(t)
		commitFileFixture(t, common, "common.txt", "common\n", "common")
		gitFixture(t, common, "config", "outelier.common", "original")
		foreign := newRepositoryFixture(t)
		commitFileFixture(t, foreign, "foreign.txt", "foreign\n", "foreign")
		gitFixture(t, foreign, "config", "outelier.common", "foreign")

		t.Setenv("GIT_COMMON_DIR", filepath.Join(common, ".git"))
		assertCommonDirScenario(t, repo, filepath.Join(foreign, ".git"), filepath.Join(common, ".git"))
	})
	t.Run("relative", func(t *testing.T) {
		repo := newRepositoryFixture(t)
		branch := strings.TrimSpace(string(gitFixture(t, repo, "symbolic-ref", "--short", "HEAD")))
		common := filepath.Join(repo, "common-repo")
		if err := os.MkdirAll(common, 0o755); err != nil {
			t.Fatal(err)
		}
		gitFixture(t, common, "init", "--quiet", "--initial-branch="+branch)
		commitFileFixture(t, common, "common.txt", "common\n", "common")
		gitFixture(t, common, "config", "outelier.common", "original")
		foreign := newRepositoryFixture(t)
		commitFileFixture(t, foreign, "foreign.txt", "foreign\n", "foreign")
		gitFixture(t, foreign, "config", "outelier.common", "foreign")

		t.Setenv("GIT_COMMON_DIR", "common-repo/.git")
		assertCommonDirScenario(t, repo, filepath.Join(foreign, ".git"), filepath.Join(common, ".git"))
	})
}

func assertCommonDirScenario(t *testing.T, repo, foreignCommonDir, wantCommonDir string) {
	t.Helper()
	discovered, err := Discover(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GIT_COMMON_DIR", foreignCommonDir)
	commonDir, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		t.Fatal(err)
	}
	assertSamePath(t, string(commonDir), wantCommonDir)

	config, err := discovered.Run(context.Background(), "config", "--get", "outelier.common")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(config)) != "original" {
		t.Fatalf("common config = %q, want %q", strings.TrimSpace(string(config)), "original")
	}
}

func TestRepositoryRunPreservesDiscoveryObjectDirectory(t *testing.T) {
	for _, tc := range []struct {
		name     string
		relative bool
	}{
		{"absolute", false},
		{"relative", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepositoryFixture(t)
			commitFileFixture(t, repo, "captured.txt", "captured\n", "captured")
			capturedHead := strings.TrimSpace(string(gitFixture(t, repo, "rev-parse", "HEAD")))
			foreign := newRepositoryFixture(t)
			commitFileFixture(t, foreign, "foreign.txt", "foreign\n", "foreign")
			foreignHead := strings.TrimSpace(string(gitFixture(t, foreign, "rev-parse", "HEAD")))

			var customObjects, configured string
			if tc.relative {
				customObjects = filepath.Join(repo, "custom-objects")
				configured = "custom-objects"
			} else {
				customObjects = filepath.Join(t.TempDir(), "objects")
				configured = customObjects
			}
			if err := os.Rename(filepath.Join(repo, ".git", "objects"), customObjects); err != nil {
				t.Fatal(err)
			}

			t.Setenv("GIT_OBJECT_DIRECTORY", configured)
			discovered, err := Discover(context.Background(), repo)
			if err != nil {
				t.Fatal(err)
			}

			t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(foreign, ".git", "objects"))
			objects, err := discovered.Run(context.Background(), "rev-parse", "--path-format=absolute", "--git-path", "objects")
			if err != nil {
				t.Fatal(err)
			}
			assertSamePath(t, string(objects), customObjects)

			if _, err := discovered.Run(context.Background(), "cat-file", "-e", capturedHead); err != nil {
				t.Fatalf("captured object %s is unreachable: %v", capturedHead, err)
			}
			if _, err := discovered.Run(context.Background(), "cat-file", "-e", foreignHead); err == nil {
				t.Fatalf("foreign object %s is reachable through GIT_OBJECT_DIRECTORY", foreignHead)
			}
		})
	}
}

func newRepositoryFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	globalConfig := filepath.Join(t.TempDir(), "empty-gitconfig")
	if err := os.WriteFile(globalConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_COMMITTER_NAME", "Fixture Committer")
	t.Setenv("GIT_COMMITTER_EMAIL", "fixture@example.invalid")
	t.Setenv("GIT_AUTHOR_NAME", "Fixture Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "fixture@example.invalid")
	t.Setenv("GIT_CONFIG_KEY_0", "")
	t.Setenv("GIT_CONFIG_VALUE_0", "")
	unsetEnv(t, "GIT_INDEX_FILE")
	unsetEnv(t, "GIT_COMMON_DIR")
	unsetEnv(t, "GIT_OBJECT_DIRECTORY")
	gitFixture(t, repo, "init", "--quiet")
	gitFixture(t, repo, "config", "commit.gpgSign", "false")
	gitFixture(t, repo, "config", "user.name", "Fixture Author")
	gitFixture(t, repo, "config", "user.email", "fixture@example.invalid")
	return repo
}

func unsetEnv(t *testing.T, key string) {
	t.Helper()
	value, hadValue := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if hadValue {
			_ = os.Setenv(key, value)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func commitFixture(t *testing.T, repo string) {
	t.Helper()
	commitFileFixture(t, repo, "fixture.txt", "fixture\n", "fixture")
}

func commitFileFixture(t *testing.T, repo, name, content, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, repo, "add", name)
	gitFixture(t, repo, "commit", "--quiet", "--no-gpg-sign", "-m", message)
}

func gitFixture(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_COMMITTER_NAME=Fixture Committer", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_AUTHOR_NAME=Fixture Author", "GIT_AUTHOR_EMAIL=fixture@example.invalid")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return output
}

func assertSamePath(t *testing.T, got, want string) {
	t.Helper()
	got = canonicalPath(t, got)
	want = canonicalPath(t, want)
	if runtime.GOOS == "windows" {
		got = strings.ToLower(got)
		want = strings.ToLower(want)
	}
	if got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

func canonicalPath(t *testing.T, path string) string {
	t.Helper()
	path = strings.TrimSuffix(path, "\n")
	absolute, err := filepath.Abs(filepath.FromSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = resolved
	}
	return filepath.Clean(absolute)
}
