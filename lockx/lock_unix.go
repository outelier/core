//go:build !windows

package lockx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type unixLock struct {
	file *os.File
}

var (
	statLockFile     = func(file *os.File) (os.FileInfo, error) { return file.Stat() }
	flockLock        = syscall.Flock
	readLockFileAt   = (*os.File).ReadAt
	writeLockFileAt  = (*os.File).WriteAt
	truncateLockFile = (*os.File).Truncate
	closeLockFile    = (*os.File).Close
)

func (l *unixLock) size() (int64, error) {
	info, err := statLockFile(l.file)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (l *unixLock) readAt(p []byte, offset int64) (int, error) {
	return readLockFileAt(l.file, p, offset)
}

func (l *unixLock) writeAt(p []byte, offset int64) (int, error) {
	return writeLockFileAt(l.file, p, offset)
}

func (l *unixLock) truncate(size int64) error {
	return truncateLockFile(l.file, size)
}

func acquire(path, command string) (*unixLock, error) {
	if path == "" {
		return nil, errors.New("lock path is empty")
	}
	path = filepath.Clean(path)
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("open lock %q: %w", path, err)
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := statLockFile(file)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("stat lock %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("lock %q is not a regular file", path)
	}
	lock := &unixLock{file: file}
	if err := flockLock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		err = mapUnixLockError(err)
		if err == ErrHeld {
			owner := readOwnerOnContention(lock)
			_ = file.Close()
			return nil, &HeldError{Owner: owner}
		}
		_ = file.Close()
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	if err := writeOwnerMetadata(lock, command); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("write lock metadata %q: %w", path, err)
	}
	return lock, nil
}

func mapUnixLockError(err error) error {
	if errors.Is(err, syscall.EAGAIN) {
		return ErrHeld
	}
	return err
}

func (l *unixLock) Close() error {
	clearErr := clearOwnerMetadata(l)
	closeErr := closeLockFile(l.file)
	if clearErr != nil && closeErr != nil {
		return errors.Join(clearErr, closeErr)
	}
	if clearErr != nil {
		return clearErr
	}
	return closeErr
}
