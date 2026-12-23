//go:build windows

package experiment

import (
	"errors"
	"os"
)

var errExperimentLockUnavailable = errors.New("experiment lock unavailable")

func openExperimentLockFile(path string) (*os.File, error) {
	return nil, ErrLockUnsupported
}

func lockExperimentFile(f *os.File) error {
	return ErrLockUnsupported
}

func unlockExperimentFile(f *os.File) error {
	return nil
}
