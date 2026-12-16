package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			switch os.Args[i+1] {
			case "argv":
				for _, value := range os.Args[i+2:] {
					fmt.Fprintln(os.Stdout, value)
				}
			case "cwd":
				wd, err := os.Getwd()
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				fmt.Fprintln(os.Stdout, wd)
			case "env":
				for _, key := range os.Args[i+2:] {
					fmt.Fprintf(os.Stdout, "%s=%s\n", key, os.Getenv(key))
				}
			case "env-list":
				for _, entry := range os.Environ() {
					key, value, _ := strings.Cut(entry, "=")
					if strings.EqualFold(key, os.Args[i+2]) {
						fmt.Fprintln(os.Stdout, value)
					}
				}
			case "stdin":
				input, err := io.ReadAll(os.Stdin)
				if err != nil {
					os.Exit(1)
				}
				fmt.Fprint(os.Stdout, string(input))
			case "streams":
				fmt.Fprint(os.Stdout, "stdout")
				fmt.Fprint(os.Stderr, "stderr")
			case "exit":
				fmt.Fprintln(os.Stderr, "child failure")
				os.Exit(7)
			case "sleep":
				fmt.Fprintln(os.Stdout, "READY")
				time.Sleep(10 * time.Second)
			case "ready-sleep":
				if err := os.WriteFile(os.Args[i+2], []byte("ready"), 0600); err != nil {
					os.Exit(1)
				}
				time.Sleep(10 * time.Second)
			}
		}
	}
	os.Exit(0)
}

func helperCommand(mode string, args ...string) Command {
	argv := []string{os.Args[0], "-test.run=TestHelperProcess", "--", mode}
	argv = append(argv, args...)
	return Command{Argv: argv, Env: []string{"GO_WANT_HELPER_PROCESS=1"}}
}

func TestRunExecutesArgvWithoutShell(t *testing.T) {
	var out bytes.Buffer
	cmd := helperCommand("argv", "a b", `quote"inside`, "semi;echo injected")
	if err := Run(context.Background(), cmd, Streams{Out: &out}); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "a b\nquote\"inside\nsemi;echo injected\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestRunRejectsEmptyArgv(t *testing.T) {
	if err := Run(context.Background(), Command{}, Streams{}); !errors.Is(err, ErrEmptyArgv) {
		t.Fatalf("error = %v, want ErrEmptyArgv", err)
	}
}

func TestRunHonorsDir(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	cmd := helperCommand("cwd")
	cmd.Dir = dir
	if err := Run(context.Background(), cmd, Streams{Out: &out}); err != nil {
		t.Fatal(err)
	}
	got, err := filepath.EvalSymlinks(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
}

func TestOverlayEnvKeyMatching(t *testing.T) {
	for _, tt := range []struct {
		name            string
		caseInsensitive bool
		want            []string
	}{
		{"case-sensitive", false, []string{"Path=old", "OTHER=kept", "PATH=new"}},
		{"case-insensitive", true, []string{"PATH=new", "OTHER=kept"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := overlayEnv([]string{"Path=old", "OTHER=kept"}, []string{"PATH=new"}, tt.caseInsensitive)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("environment = %#v, error = %v; want %#v", got, err, tt.want)
			}
		})
	}
}

func TestOverlayEnvReplacesDuplicateInheritedKeys(t *testing.T) {
	got, err := overlayEnv([]string{"PATH=first", "Path=second"}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Path=second"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("environment = %#v, want %#v", got, want)
	}
}

func TestOverlayEnvPreservesInheritedWindowsEntries(t *testing.T) {
	got, err := overlayEnv([]string{"=C:=C:\\work", "Path=old"}, []string{"PATH=new"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"=C:=C:\\work", "PATH=new"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("environment = %#v, want %#v", got, want)
	}
}

func TestOverlayEnvRejectsMalformedAndNULOverrides(t *testing.T) {
	for _, override := range []string{"BROKEN", "KEY=value\x00hidden"} {
		if _, err := overlayEnv(nil, []string{override}, true); !errors.Is(err, ErrInvalidEnv) {
			t.Fatalf("override %q error = %v, want ErrInvalidEnv", override, err)
		}
	}
}

func TestRunMergesEnv(t *testing.T) {
	key := "EXECX_INHERITED_TEST"
	t.Setenv(key, "inherited")
	var out bytes.Buffer
	cmd := helperCommand("env", key)
	cmd.Env = append(cmd.Env, key+"=overridden")
	if err := Run(context.Background(), cmd, Streams{Out: &out}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != key+"=overridden" {
		t.Fatalf("environment = %q", got)
	}
}

func TestRunUnsetsInheritedEnvBeforeOverrides(t *testing.T) {
	t.Setenv("EXECX_REMOVE_TEST", "inherited")
	var out bytes.Buffer
	cmd := helperCommand("env-list", "EXECX_REMOVE_TEST")
	cmd.UnsetEnv = []string{"EXECX_REMOVE_TEST"}
	if err := Run(context.Background(), cmd, Streams{Out: &out}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "" {
		t.Fatalf("removed environment entry = %q", out.String())
	}
	cmd.Env = append(cmd.Env, "EXECX_REMOVE_TEST=override")
	if err := Run(context.Background(), cmd, Streams{Out: &out}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "override\n" {
		t.Fatalf("overridden environment entry = %q", out.String())
	}
}

func TestWithoutEnvKeyMatching(t *testing.T) {
	inherited := []string{"Path=old", "OTHER=kept", "=C:=C:\\work", "MALFORMED"}
	for _, tt := range []struct {
		name            string
		caseInsensitive bool
		want            []string
	}{
		{"case-sensitive", false, inherited},
		{"case-insensitive", true, []string{"OTHER=kept", "=C:=C:\\work", "MALFORMED"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := withoutEnv(inherited, []string{"PATH"}, tt.caseInsensitive)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("environment = %#v, error = %v; want %#v", got, err, tt.want)
			}
		})
	}
	for _, name := range []string{"", "BAD=KEY", "BAD\x00KEY"} {
		if _, err := withoutEnv(inherited, []string{name}, false); !errors.Is(err, ErrInvalidEnv) {
			t.Fatalf("name %q error = %v, want ErrInvalidEnv", name, err)
		}
	}
}

func TestRunMergesEnvCaseInsensitiveWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows environment semantics")
	}
	t.Setenv("Path", "inherited")
	var out bytes.Buffer
	cmd := helperCommand("env-list", "PATH")
	cmd.Env = append(cmd.Env, "PATH=overridden")
	if err := Run(context.Background(), cmd, Streams{Out: &out}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "overridden\n" {
		t.Fatalf("PATH entries = %q, want exactly one override", got)
	}
}

func TestRunRejectsInvalidEnv(t *testing.T) {
	if err := Run(context.Background(), Command{Argv: []string{"not-used"}, Env: []string{"BROKEN"}}, Streams{}); !errors.Is(err, ErrInvalidEnv) {
		t.Fatalf("error = %v, want ErrInvalidEnv", err)
	}
	if err := Run(context.Background(), Command{Argv: []string{"not-used"}, UnsetEnv: []string{"BAD=NAME"}}, Streams{}); !errors.Is(err, ErrInvalidEnv) {
		t.Fatalf("invalid removal error = %v, want ErrInvalidEnv", err)
	}
}

func TestRunUsesExplicitInput(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), helperCommand("stdin"), Streams{In: strings.NewReader("input"), Out: &out}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "input" {
		t.Fatalf("stdout = %q, want input", got)
	}
}

func TestRunSeparatesStreams(t *testing.T) {
	var out, stderr bytes.Buffer
	if err := Run(context.Background(), helperCommand("streams"), Streams{Out: &out, Err: &stderr}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "stdout" || stderr.String() != "stderr" {
		t.Fatalf("stdout = %q, stderr = %q", out.String(), stderr.String())
	}
}

func TestExitErrorError(t *testing.T) {
	if got := (&ExitError{Code: 7}).Error(); got != "command exited with status 7" {
		t.Fatalf("error = %q", got)
	}
	if got := (&ExitError{Code: 7, Stderr: "failure"}).Error(); got != "command exited with status 7: failure" {
		t.Fatalf("error = %q", got)
	}
}

func TestRunReturnsExitError(t *testing.T) {
	var stderr bytes.Buffer
	var exitErr *ExitError
	err := Run(context.Background(), helperCommand("exit"), Streams{Err: &stderr})
	if !errors.As(err, &exitErr) {
		t.Fatalf("error = %T %v, want *ExitError", err, err)
	}
	if exitErr.Code != 7 || exitErr.Stderr != "child failure" {
		t.Fatalf("exit error = %#v", exitErr)
	}
}

func TestRunCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	readyPath := filepath.Join(t.TempDir(), "ready")
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, helperCommand("ready-sleep", readyPath), Streams{})
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("helper did not report readiness")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestRunMissingExecutable(t *testing.T) {
	err := Run(context.Background(), Command{Argv: []string{"execx-no-such-executable"}}, Streams{})
	if err == nil || errors.Is(err, ErrEmptyArgv) || !strings.Contains(err.Error(), "execx-no-such-executable") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunNilStreams(t *testing.T) {
	if err := Run(context.Background(), helperCommand("argv", "done"), Streams{}); err != nil {
		t.Fatal(err)
	}
}
