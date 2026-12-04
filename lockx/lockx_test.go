package lockx

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("LOCKX_HELPER") != "" {
		if err := helper(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestLockxSecondAcquireReturnsErrHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	cmd := helperCommand(t, path, "hold")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("helper readiness = %q, %v", line, err)
	}

	second, err := Acquire(path)
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("second acquire error = %v, want ErrHeld", err)
	}
	if second != nil {
		t.Fatal("second acquire returned a closer")
	}
	if _, err := stdin.Write([]byte("release\n")); err != nil {
		t.Fatal(err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}

	third, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := third.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxReleasesOnProcessDeath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	cmd := helperCommand(t, path, "exit")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("helper readiness = %q, %v", line, err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}

	closer, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxKeepsLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("lock mode = %s, want regular file", info.Mode())
	}
	closer, err = Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxRejectsUnsafePath(t *testing.T) {
	if closer, err := Acquire(""); err == nil || closer != nil {
		t.Fatalf("empty path result = %v, %v", closer, err)
	}
	dir := t.TempDir()
	if closer, err := Acquire(dir); err == nil || closer != nil {
		t.Fatalf("directory result = %v, %v", closer, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unsafe acquire created %d entries", len(entries))
	}
}

func TestLockxRejectsFinalSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "lease.lock")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink fixture: %v", err)
	}
	closer, err := Acquire(link)
	if err == nil || closer != nil {
		t.Fatalf("symlink acquire result = %v, %v", closer, err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

func helperCommand(t *testing.T, path, action string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestLockxHelper", "--")
	cmd.Env = append(os.Environ(), "LOCKX_HELPER=1", "LOCKX_PATH="+path, "LOCKX_ACTION="+action)
	return cmd
}

func helper() error {
	path := os.Getenv("LOCKX_PATH")
	closer, err := Acquire(path)
	if err != nil {
		return err
	}
	fmt.Println("ready")

	if os.Getenv("LOCKX_ACTION") == "hold" {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			return fmt.Errorf("read helper release: %w", err)
		}
	}
	if os.Getenv("LOCKX_ACTION") == "exit" {
		return nil
	}
	return closer.Close()
}

func TestLockxHelper(t *testing.T) {
	if runtime.GOOS == "windows" && strings.Contains(os.Getenv("LOCKX_PATH"), "/") {
		t.Skip("helper dispatch guard")
	}
}
