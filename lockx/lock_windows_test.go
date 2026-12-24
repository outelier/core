//go:build windows

package lockx

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestAcquireRejectsInvalidUTF16Path(t *testing.T) {
	closer, err := Acquire("invalid\x00path", "outflow hooks")
	if err == nil || closer != nil {
		t.Fatalf("invalid path result = %v, %v", closer, err)
	}
}

func TestValidateWindowsFileRejectsInvalidHandle(t *testing.T) {
	if err := validateWindowsFile(windows.InvalidHandle, "lease.lock"); err == nil {
		t.Fatal("invalid handle was accepted")
	}
}

func TestValidateWindowsFilePropagatesInformationFailure(t *testing.T) {
	stubSeam(t, &getFileType, func(windows.Handle) (uint32, error) { return windows.FILE_TYPE_DISK, nil })
	stubSeam(t, &getFileInformation, func(windows.Handle, *windows.ByHandleFileInformation) error {
		return windows.ERROR_ACCESS_DENIED
	})
	if err := validateWindowsFile(windows.InvalidHandle, "lease.lock"); err == nil {
		t.Fatal("information failure was not returned")
	}
}

func TestValidateWindowsFileAttributesRejectsReparsePoint(t *testing.T) {
	err := validateWindowsFileAttributes(windows.FILE_TYPE_DISK, windows.FILE_ATTRIBUTE_REPARSE_POINT, "lease.lock")
	if err == nil {
		t.Fatal("reparse point was accepted")
	}
}

func TestValidateWindowsFileAttributesRejectsDirectory(t *testing.T) {
	err := validateWindowsFileAttributes(windows.FILE_TYPE_DISK, windows.FILE_ATTRIBUTE_DIRECTORY, "lease.lock")
	if err == nil {
		t.Fatal("directory was accepted")
	}
}

func TestValidateWindowsFileAttributesRejectsNonregularType(t *testing.T) {
	err := validateWindowsFileAttributes(windows.FILE_TYPE_PIPE, 0, "lease.lock")
	if err == nil {
		t.Fatal("non-disk handle was accepted")
	}
}

func TestWindowsLockErrorMapsContentionOnly(t *testing.T) {
	if err := mapWindowsLockError(windows.ERROR_LOCK_VIOLATION); err != ErrHeld {
		t.Fatalf("contention mapping = %v, want ErrHeld", err)
	}
	other := windows.ERROR_ACCESS_DENIED
	if err := mapWindowsLockError(other); err == ErrHeld || err != other {
		t.Fatalf("non-contention mapping = %v, want %v", err, other)
	}
}

func TestAcquireClosesHandleAfterValidationFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closed := false
	stubSeam(t, &closeHandle, func(handle windows.Handle) error {
		closed = true
		return windows.CloseHandle(handle)
	})
	stubSeam(t, &getFileInformation, func(handle windows.Handle, info *windows.ByHandleFileInformation) error {
		return windows.ERROR_ACCESS_DENIED
	})
	closer, err := Acquire(path, "outflow hooks")
	if err == nil || closer != nil {
		t.Fatalf("validation failure result = %v, %v", closer, err)
	}
	if !closed {
		t.Fatal("validation failure did not close the handle")
	}
}

func TestAcquireReturnsNonContentionLockFailureAndClosesHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	stubSeam(t, &lockFileEx, func(windows.Handle, uint32, uint32, uint32, uint32, *windows.Overlapped) error {
		return windows.ERROR_ACCESS_DENIED
	})
	closer, err := Acquire(path, "outflow hooks")
	if err == nil || closer != nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("lock failure result = %v, %v", closer, err)
	}
}

func TestAcquireWindowsLocksMetadataGuardByte(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	original := lockFileEx
	var (
		calls     int
		flags     uint32
		low, high uint32
		offset    uint32
	)
	restore := stubSeam(t, &lockFileEx, func(handle windows.Handle, gotFlags, reserved, bytesLow, bytesHigh uint32, overlapped *windows.Overlapped) error {
		calls++
		flags = gotFlags
		low = bytesLow
		high = bytesHigh
		offset = overlapped.Offset
		return original(handle, gotFlags, reserved, bytesLow, bytesHigh, overlapped)
	})
	closer, err := Acquire(path, "outflow hooks")
	restore()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("LockFileEx calls = %d, want 1", calls)
	}
	if flags != windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY {
		t.Fatalf("LockFileEx flags = %#x", flags)
	}
	if low != 1 || high != 0 || offset != metadataLimit {
		t.Fatalf("LockFileEx range = offset %d len %d:%d, want offset %d len 1", offset, high, low, metadataLimit)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 1 || info.Size() > metadataLimit {
		t.Fatalf("lock file size while held = %d, want 1..%d", info.Size(), metadataLimit)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("lock file size after close = %d, want 0", info.Size())
	}
}

func TestAcquireWindowsWritesMetadataFromOffsetZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	originalWrite := writeFile
	var (
		writes   int
		maxEnd   int64
		firstOff = int64(-1)
	)
	restoreWrite := stubSeam(t, &writeFile, func(handle windows.Handle, p []byte, done *uint32, overlapped *windows.Overlapped) error {
		writes++
		if overlapped == nil {
			t.Fatal("metadata write omitted overlapping offset")
		}
		off := int64(overlapped.Offset) | int64(overlapped.OffsetHigh)<<32
		if firstOff < 0 {
			firstOff = off
		}
		if off < 0 || off+int64(len(p)) > metadataLimit {
			t.Fatalf("metadata write range = [%d,%d), want within 0..%d", off, off+int64(len(p)), metadataLimit)
		}
		if end := off + int64(len(p)); end > maxEnd {
			maxEnd = end
		}
		return originalWrite(handle, p, done, overlapped)
	})
	originalTruncate := truncateLockFile
	var truncated int64
	restoreTruncate := stubSeam(t, &truncateLockFile, func(handle windows.Handle, size int64) error {
		truncated = size
		return originalTruncate(handle, size)
	})
	closer, err := Acquire(path, "outflow hooks")
	restoreWrite()
	restoreTruncate()
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	if writes == 0 || firstOff != 0 {
		t.Fatalf("metadata writes = %d first offset = %d, want first write at 0", writes, firstOff)
	}
	if truncated != maxEnd || truncated <= 0 || truncated > metadataLimit {
		t.Fatalf("truncate size = %d, wrote through %d", truncated, maxEnd)
	}
}

func TestLockxWindowsUsesLockFileEx(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	lock := closer.(*windowsLock)
	overlapped := windows.Overlapped{Offset: metadataLimit}
	err = windows.LockFileEx(lock.handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if err == nil || err != windows.ERROR_LOCK_VIOLATION {
		t.Fatalf("second LockFileEx error = %v, want ERROR_LOCK_VIOLATION", err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsLockPastEOFDoesNotExtendFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startRawHolder(t, path, nil, "hold")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("locked empty file size = %d, want 0", info.Size())
	}
	closer, err := Acquire(path, "outflow run-on-staged")
	if closer != nil || !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire result = %v, %v; want ErrHeld", closer, err)
	}
	var held *HeldError
	if !errors.As(err, &held) || held.Owner != nil {
		t.Fatalf("contending acquire error = %#v, want *HeldError without owner", err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 0 {
		t.Fatalf("locked empty file grew to %d bytes, want 0", info.Size())
	}
	h.release(t)
}

func TestAcquireWindowsContentionReadFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startRawHolder(t, path, []byte(validOwnerJSON), "hold")
	restore := stubSeam(t, &readFile, func(windows.Handle, []byte, *uint32, *windows.Overlapped) error {
		return windows.ERROR_ACCESS_DENIED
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
	h.release(t)
}

func TestAcquireWindowsContentionSizeFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startRawHolder(t, path, []byte(validOwnerJSON), "hold")
	original := getFileInformation
	calls := 0
	restore := stubSeam(t, &getFileInformation, func(handle windows.Handle, info *windows.ByHandleFileInformation) error {
		calls++
		if calls == 1 {
			return original(handle, info)
		}
		return windows.ERROR_ACCESS_DENIED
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
		t.Fatalf("file information calls = %d, want validation and contention size check", calls)
	}
	h.release(t)
}

func TestAcquireWindowsMetadataWriteFailureReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	restore := stubSeam(t, &writeFile, func(windows.Handle, []byte, *uint32, *windows.Overlapped) error {
		return windows.ERROR_ACCESS_DENIED
	})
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

func TestAcquireWindowsMetadataTruncateFailureReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	restore := stubSeam(t, &truncateLockFile, func(windows.Handle, int64) error { return windows.ERROR_ACCESS_DENIED })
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
	return stubSeam(t, &truncateLockFile, func(windows.Handle, int64) error { return fail })
}

func stubLockCloseHook(t *testing.T, hook func()) func() {
	t.Helper()
	original := closeHandle
	inHook := false
	return stubSeam(t, &closeHandle, func(handle windows.Handle) error {
		if inHook {
			return original(handle)
		}
		inHook = true
		defer func() { inHook = false }()
		hook()
		return original(handle)
	})
}

func stubLockClose(t *testing.T, fail error, calls *int) func() {
	t.Helper()
	original := closeHandle
	return stubSeam(t, &closeHandle, func(handle windows.Handle) error {
		if calls != nil {
			*calls = *calls + 1
		}
		if fail != nil {
			return fail
		}
		return original(handle)
	})
}

func rawHoldTestFile(path string, metadata []byte) (io.Closer, error) {
	name, err := utf16Path(path)
	if err != nil {
		return nil, err
	}
	handle, err := createLockFile(
		name,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, err
	}
	lock := &windowsLock{handle: handle}
	if len(metadata) > 0 {
		if err := writeAllAt(lock, metadata); err != nil {
			_ = closeHandle(handle)
			return nil, err
		}
		if err := lock.truncate(int64(len(metadata))); err != nil {
			_ = closeHandle(handle)
			return nil, err
		}
	}
	overlapped := windows.Overlapped{Offset: metadataLimit}
	if err := lockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped); err != nil {
		_ = closeHandle(handle)
		return nil, err
	}
	return lock, nil
}
