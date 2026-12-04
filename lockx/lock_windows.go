//go:build windows

package lockx

import (
	"errors"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/windows"
)

type windowsLock struct {
	handle windows.Handle
}

var (
	utf16Path          = windows.UTF16PtrFromString
	createLockFile     = windows.CreateFile
	closeHandle        = windows.CloseHandle
	getFileType        = windows.GetFileType
	getFileInformation = windows.GetFileInformationByHandle
	lockFileEx         = windows.LockFileEx
)

func acquire(path string) (*windowsLock, error) {
	if path == "" {
		return nil, errors.New("lock path is empty")
	}
	path = filepath.Clean(path)
	name, err := utf16Path(path)
	if err != nil {
		return nil, fmt.Errorf("lock path %q: %w", path, err)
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
		return nil, fmt.Errorf("open lock %q: %w", path, err)
	}
	if err := validateWindowsFile(handle, path); err != nil {
		_ = closeHandle(handle)
		return nil, err
	}
	var overlapped windows.Overlapped
	err = lockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if err != nil {
		_ = closeHandle(handle)
		err = mapWindowsLockError(err)
		if err == ErrHeld {
			return nil, ErrHeld
		}
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	return &windowsLock{handle: handle}, nil
}

func validateWindowsFile(handle windows.Handle, path string) error {
	fileType, err := getFileType(handle)
	if err != nil {
		return fmt.Errorf("stat lock %q: %w", path, err)
	}
	var info windows.ByHandleFileInformation
	if err := getFileInformation(handle, &info); err != nil {
		return fmt.Errorf("stat lock %q: %w", path, err)
	}
	if err := validateWindowsFileAttributes(fileType, info.FileAttributes, path); err != nil {
		return err
	}
	return nil
}

func validateWindowsFileAttributes(fileType, attributes uint32, path string) error {
	if fileType != windows.FILE_TYPE_DISK {
		return fmt.Errorf("lock %q is not a regular file", path)
	}
	if attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return fmt.Errorf("lock %q is not a regular file", path)
	}
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("lock %q is a reparse point", path)
	}
	return nil
}

func mapWindowsLockError(err error) error {
	if err == windows.ERROR_LOCK_VIOLATION {
		return ErrHeld
	}
	return err
}

func (l *windowsLock) Close() error {
	return closeHandle(l.handle)
}
