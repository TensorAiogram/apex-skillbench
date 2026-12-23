//go:build unix

package orchestrator

import (
	"errors"
	"fmt"
	"syscall"
)

func syncDirectory(path string) error {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	syncErr := syscall.Fsync(fd)
	closeErr := syscall.Close(fd)
	if syncErr != nil {
		syncErr = fmt.Errorf("sync directory: %w", syncErr)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close directory: %w", closeErr)
	}
	return errors.Join(syncErr, closeErr)
}
