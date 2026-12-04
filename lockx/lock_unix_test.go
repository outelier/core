//go:build !windows

package lockx

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLockxUnixUsesFlock(t *testing.T) {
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
	closer, err := Acquire(path)
	if !errors.Is(err, ErrHeld) || closer != nil {
		t.Fatalf("contending acquire result = %v, %v", closer, err)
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
}

func TestMapUnixLockError(t *testing.T) {
	if err := mapUnixLockError(syscall.EAGAIN); err != ErrHeld {
		t.Fatalf("EAGAIN mapping = %v, want ErrHeld", err)
	}
	if err := mapUnixLockError(syscall.EINVAL); err != syscall.EINVAL {
		t.Fatalf("other mapping = %v, want EINVAL", err)
	}
}

func TestLockxUnixRejectsStatFailure(t *testing.T) {
	original := statLockFile
	statLockFile = func(*os.File) (os.FileInfo, error) { return nil, syscall.EIO }
	t.Cleanup(func() { statLockFile = original })
	closer, err := Acquire(filepath.Join(t.TempDir(), "lease.lock"))
	if err == nil || closer != nil {
		t.Fatalf("stat failure acquire result = %v, %v", closer, err)
	}
}

func TestLockxUnixRejectsLockFailure(t *testing.T) {
	original := flockLock
	flockLock = func(int, int) error { return syscall.EINVAL }
	t.Cleanup(func() { flockLock = original })
	closer, err := Acquire(filepath.Join(t.TempDir(), "lease.lock"))
	if err == nil || closer != nil {
		t.Fatalf("lock failure acquire result = %v, %v", closer, err)
	}
}

func TestLockxUnixRejectsOpenFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "lease.lock")
	closer, err := Acquire(path)
	if err == nil || closer != nil {
		t.Fatalf("missing parent acquire result = %v, %v", closer, err)
	}
}

func TestLockxUnixRejectsNonregularFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	closer, err := Acquire(path)
	if err == nil || closer != nil {
		t.Fatalf("fifo acquire result = %v, %v", closer, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
