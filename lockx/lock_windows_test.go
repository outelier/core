//go:build windows

package lockx

import (
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestAcquireRejectsInvalidUTF16Path(t *testing.T) {
	closer, err := Acquire("invalid\x00path")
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
	originalType := getFileType
	getFileType = func(windows.Handle) (uint32, error) { return windows.FILE_TYPE_DISK, nil }
	t.Cleanup(func() { getFileType = originalType })
	original := getFileInformation
	getFileInformation = func(windows.Handle, *windows.ByHandleFileInformation) error {
		return windows.ERROR_ACCESS_DENIED
	}
	t.Cleanup(func() { getFileInformation = original })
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
	original := closeHandle
	closeHandle = func(handle windows.Handle) error {
		closed = true
		return windows.CloseHandle(handle)
	}
	t.Cleanup(func() { closeHandle = original })
	originalInfo := getFileInformation
	getFileInformation = func(handle windows.Handle, info *windows.ByHandleFileInformation) error {
		return windows.ERROR_ACCESS_DENIED
	}
	t.Cleanup(func() { getFileInformation = originalInfo })
	closer, err := Acquire(path)
	if err == nil || closer != nil {
		t.Fatalf("validation failure result = %v, %v", closer, err)
	}
	if !closed {
		t.Fatal("validation failure did not close the handle")
	}
}

func TestAcquireReturnsNonContentionLockFailureAndClosesHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	originalLock := lockFileEx
	lockFileEx = func(windows.Handle, uint32, uint32, uint32, uint32, *windows.Overlapped) error {
		return windows.ERROR_ACCESS_DENIED
	}
	t.Cleanup(func() { lockFileEx = originalLock })
	closer, err := Acquire(path)
	if err == nil || closer != nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("lock failure result = %v, %v", closer, err)
	}
}

func TestLockxWindowsUsesLockFileEx(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	lock := closer.(*windowsLock)
	var overlapped windows.Overlapped
	err = windows.LockFileEx(lock.handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if err == nil || err != windows.ERROR_LOCK_VIOLATION {
		t.Fatalf("second LockFileEx error = %v, want ERROR_LOCK_VIOLATION", err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}
