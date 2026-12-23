package experiment

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const LockFileName = ".experiment.lock"

var (
	ErrLocked          = errors.New("experiment is locked by another writer")
	ErrLockUnsupported = errors.New("exclusive experiment locking is not supported")
)

type ExperimentLock struct{ file *os.File }

func acquireExperimentParentLock(apexDir string) (*ExperimentLock, error) {
	if err := ensureNoSymlinkComponents(apexDir); err != nil {
		return nil, err
	}
	parent := filepath.Join(apexDir, ExperimentsDirName)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	if err := ensureNoSymlinkComponents(parent); err != nil {
		return nil, err
	}
	return acquireExperimentLockAt(parent)
}

func acquireExperimentLock(root string) (*ExperimentLock, error) {
	if err := ensureNoSymlinkComponents(root); err != nil {
		return nil, err
	}
	return acquireExperimentLockAt(root)
}

func acquireExperimentLockAt(root string) (*ExperimentLock, error) {
	path := filepath.Join(root, LockFileName)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("experiment lock must be a regular file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	f, err := openExperimentLockFile(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("experiment lock must be a regular file")
	}
	if err := lockExperimentFile(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errExperimentLockUnavailable) {
			return nil, fmt.Errorf("%w: %s", ErrLocked, root)
		}
		return nil, err
	}
	return &ExperimentLock{file: f}, nil
}

func (l *ExperimentLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	return errors.Join(unlockExperimentFile(f), f.Close())
}
