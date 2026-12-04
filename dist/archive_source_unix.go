//go:build unix

package dist

import "syscall"

const archiveSourceFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
