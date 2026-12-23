//go:build windows

package orchestrator

import (
	"errors"
	"os"
	"syscall"
)

const fileWriteEA = 0x00000010

// openFileNoFollow opens a path with FILE_FLAG_OPEN_REPARSE_POINT so symbolic
// links and reparse points are not followed. It mirrors the flag handling of
// syscall.Open while applying the no-follow flag to every open, not only
// O_CREATE|O_EXCL.
func openFileNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	if len(path) == 0 {
		return nil, syscall.ERROR_FILE_NOT_FOUND
	}
	namep, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var access uint32
	switch flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR) {
	case os.O_RDONLY:
		access = syscall.GENERIC_READ
	case os.O_WRONLY:
		access = syscall.GENERIC_WRITE
	case os.O_RDWR:
		access = syscall.GENERIC_READ | syscall.GENERIC_WRITE
	}
	if flag&os.O_CREATE != 0 {
		access |= syscall.GENERIC_WRITE
	}
	if flag&os.O_APPEND != 0 {
		if flag&os.O_TRUNC == 0 {
			access &^= syscall.GENERIC_WRITE
		}
		access |= syscall.FILE_APPEND_DATA | syscall.FILE_WRITE_ATTRIBUTES | fileWriteEA | syscall.STANDARD_RIGHTS_WRITE | syscall.SYNCHRONIZE
	}
	share := uint32(syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE)
	attrs := uint32(syscall.FILE_ATTRIBUTE_NORMAL)
	if perm&0o200 == 0 {
		attrs = syscall.FILE_ATTRIBUTE_READONLY
	}
	if flag&os.O_WRONLY == 0 && flag&os.O_RDWR == 0 {
		attrs |= syscall.FILE_FLAG_BACKUP_SEMANTICS
	}
	attrs |= syscall.FILE_FLAG_OPEN_REPARSE_POINT
	var createmode uint32
	switch {
	case flag&(os.O_CREATE|os.O_EXCL) == (os.O_CREATE | os.O_EXCL):
		createmode = syscall.CREATE_NEW
	case flag&os.O_CREATE == os.O_CREATE:
		createmode = syscall.OPEN_ALWAYS
	default:
		createmode = syscall.OPEN_EXISTING
	}
	h, err := syscall.CreateFile(namep, access, share, nil, createmode, attrs, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		return nil, errors.Join(syscall.EINVAL, syscall.CloseHandle(h))
	}
	if flag&os.O_TRUNC != 0 && createmode != syscall.CREATE_NEW {
		if err := f.Truncate(0); err != nil {
			return nil, closeWithError(f, err)
		}
	}
	return f, nil
}
