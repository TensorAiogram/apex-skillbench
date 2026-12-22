//go:build !unix && !windows

package runner

import "os"

func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

func lockFileExclusive(_ *os.File) error {
	return ErrLockUnsupported
}

func unlockFile(_ *os.File) error {
	return nil
}
