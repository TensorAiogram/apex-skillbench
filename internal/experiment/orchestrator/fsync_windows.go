//go:build windows

package orchestrator

import (
	"errors"
	"fmt"
	"syscall"
)

// syncDirectory flushes the directory handle with FlushFileBuffers. Windows
// does not support fsync(2) on directories, and directory flushing depends on
// the underlying filesystem and handle permissions. Any failure is returned to
// the caller; this is never treated as a successful no-op.
func syncDirectory(path string) error {
	namep, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(
		namep,
		syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("open directory for durability sync: %w", err)
	}
	flushErr := syscall.FlushFileBuffers(h)
	closeErr := syscall.CloseHandle(h)
	if flushErr != nil {
		flushErr = fmt.Errorf("flush directory: %w", flushErr)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close directory handle: %w", closeErr)
	}
	return errors.Join(flushErr, closeErr)
}
