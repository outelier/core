//go:build !windows

package lockx

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLockxUnixUsesFlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startHolder(t, path, "hold", "outflow hooks")
	closer, err := Acquire(path, "outflow run-on-staged")
	if !errors.Is(err, ErrHeld) || closer != nil {
		t.Fatalf("contending acquire result = %v, %v", closer, err)
	}
	h.release(t)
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
	stubSeam(t, &statLockFile, func(*os.File) (os.FileInfo, error) { return nil, syscall.EIO })
	closer, err := Acquire(filepath.Join(t.TempDir(), "lease.lock"), "outflow hooks")
	if err == nil || closer != nil {
		t.Fatalf("stat failure acquire result = %v, %v", closer, err)
	}
}

func TestLockxUnixRejectsLockFailure(t *testing.T) {
	stubSeam(t, &flockLock, func(int, int) error { return syscall.EINVAL })
	closer, err := Acquire(filepath.Join(t.TempDir(), "lease.lock"), "outflow hooks")
	if err == nil || closer != nil {
		t.Fatalf("lock failure acquire result = %v, %v", closer, err)
	}
}

func TestLockxUnixRejectsOpenFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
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
	closer, err := Acquire(path, "outflow hooks")
	if err == nil || closer != nil {
		t.Fatalf("fifo acquire result = %v, %v", closer, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestLockxUnixContentionSizeFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startRawHolder(t, path, []byte(validOwnerJSON), "hold")
	original := statLockFile
	calls := 0
	restore := stubSeam(t, &statLockFile, func(file *os.File) (os.FileInfo, error) {
		calls++
		if calls == 1 {
			return original(file)
		}
		return nil, syscall.EIO
	})
	closer, err := Acquire(path, "outflow run-on-staged")
	restore()
	if closer != nil {
		t.Fatalf("contending acquire returned closer %v", closer)
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire error = %v, want ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) || held.Owner != nil {
		t.Fatalf("contending acquire error = %#v, want *HeldError without owner", err)
	}
	if calls < 2 {
		t.Fatalf("stat calls = %d, want validation and contention size check", calls)
	}
	h.release(t)
}

func TestLockxUnixContentionReadFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startRawHolder(t, path, []byte(validOwnerJSON), "hold")
	restore := stubSeam(t, &readLockFileAt, func(*os.File, []byte, int64) (int, error) { return 0, syscall.EIO })
	closer, err := Acquire(path, "outflow run-on-staged")
	restore()
	if closer != nil {
		t.Fatalf("contending acquire returned closer %v", closer)
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire error = %v, want ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) || held.Owner != nil {
		t.Fatalf("contending acquire error = %#v, want *HeldError without owner", err)
	}
	h.release(t)
}

func TestLockxUnixMetadataWriteFailureReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	restore := stubSeam(t, &writeLockFileAt, func(*os.File, []byte, int64) (int, error) { return 0, syscall.EIO })
	closer, err := Acquire(path, "outflow hooks")
	restore()
	if err == nil || closer != nil {
		t.Fatalf("write failure acquire result = %v, %v", closer, err)
	}
	if errors.Is(err, ErrHeld) {
		t.Fatalf("write failure acquire error = %v, want operational error", err)
	}
	reacquired, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatalf("reacquire after write failure = %v", err)
	}
	if err := reacquired.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxUnixMetadataTruncateFailureReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	restore := stubSeam(t, &truncateLockFile, func(*os.File, int64) error { return syscall.EIO })
	closer, err := Acquire(path, "outflow hooks")
	restore()
	if err == nil || closer != nil {
		t.Fatalf("truncate failure acquire result = %v, %v", closer, err)
	}
	if errors.Is(err, ErrHeld) {
		t.Fatalf("truncate failure acquire error = %v, want operational error", err)
	}
	reacquired, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatalf("reacquire after truncate failure = %v", err)
	}
	if err := reacquired.Close(); err != nil {
		t.Fatal(err)
	}
}

func stubLockClear(t *testing.T, fail error) func() {
	t.Helper()
	return stubSeam(t, &truncateLockFile, func(*os.File, int64) error { return fail })
}

func stubLockCloseHook(t *testing.T, hook func()) func() {
	t.Helper()
	original := closeLockFile
	inHook := false
	return stubSeam(t, &closeLockFile, func(file *os.File) error {
		if inHook {
			return original(file)
		}
		inHook = true
		defer func() { inHook = false }()
		hook()
		return original(file)
	})
}

func stubLockClose(t *testing.T, fail error, calls *int) func() {
	t.Helper()
	original := closeLockFile
	return stubSeam(t, &closeLockFile, func(file *os.File) error {
		if calls != nil {
			*calls = *calls + 1
		}
		if fail != nil {
			return fail
		}
		return original(file)
	})
}

func rawHoldTestFile(path string, metadata []byte) (io.Closer, error) {
	flags := os.O_RDWR | os.O_CREATE
	if len(metadata) > 0 {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	if len(metadata) > 0 {
		if _, err := file.WriteAt(metadata, 0); err != nil {
			_ = file.Close()
			return nil, err
		}
		if err := file.Truncate(int64(len(metadata))); err != nil {
			_ = file.Close()
			return nil, err
		}
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
