package orchestrator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var errLockUnavailable = errors.New("lock unavailable")

// lockFileFn is a test seam for simulating lock acquisition failure without
// changing production platform behavior.
var lockFileFn = lockFile

type Lock struct {
	file  *os.File
	state lockState
}

func acquireLock(path string) (*Lock, error) {
	return acquireLockMode(path, true)
}

func acquireExistingLock(path string) (*Lock, error) {
	return acquireLockMode(path, false)
}

func acquireLockMode(path string, create bool) (*Lock, error) {
	if err := ensureNoSymlinkComponents(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, statErr := os.Lstat(path)
	needsDirSync := false
	if statErr == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: lock must be regular", ErrCorrupt)
		}
	} else if errors.Is(statErr, fs.ErrNotExist) {
		if !create {
			return nil, fmt.Errorf("%w: transaction lock missing", ErrIncomplete)
		}
		needsDirSync = true
	} else {
		return nil, statErr
	}
	f, err := openLockFile(path, create)
	if err != nil {
		if !create && errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: transaction lock missing", ErrIncomplete)
		}
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		return nil, closeWithError(f, err)
	}
	if !opened.Mode().IsRegular() {
		return nil, closeWithError(f, fmt.Errorf("%w: lock must be regular", ErrCorrupt))
	}
	if statErr == nil && !os.SameFile(info, opened) {
		return nil, closeWithError(f, fmt.Errorf("%w: lock changed while opening", ErrCorrupt))
	}
	if needsDirSync {
		if err := syncDirectory(filepath.Dir(path)); err != nil {
			return nil, closeWithError(f, err)
		}
	}
	lock := &Lock{file: f}
	if err := lockFileFn(f, &lock.state); err != nil {
		closeErr := f.Close()
		lock.file = nil
		if errors.Is(err, errLockUnavailable) {
			return nil, errors.Join(fmt.Errorf("%w: %s", ErrLocked, path), closeErr)
		}
		return nil, errors.Join(err, closeErr)
	}
	return lock, nil
}

func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	return errors.Join(unlockFile(f, &l.state), f.Close())
}

func closeWithError(f *os.File, err error) error {
	if f == nil {
		return err
	}
	return errors.Join(err, f.Close())
}
