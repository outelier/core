package dist

import "syscall"

const archiveSourceFlags = syscall.O_RDONLY | syscall.FILE_FLAG_OPEN_REPARSE_POINT
