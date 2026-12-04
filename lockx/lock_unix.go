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
	statLockFile = func(file *os.File) (os.FileInfo, error) { return file.Stat() }
	flockLock    = syscall.Flock
)

func acquire(path string) (*unixLock, error) {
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
	if err := flockLock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		err = mapUnixLockError(err)
		if err == ErrHeld {
			return nil, ErrHeld
		}
		return nil, fmt.Errorf("lock %q: %w", path, err)
	}
	return &unixLock{file: file}, nil
}

func mapUnixLockError(err error) error {
	if errors.Is(err, syscall.EAGAIN) {
		return ErrHeld
	}
	return err
}

func (l *unixLock) Close() error {
	return l.file.Close()
}
