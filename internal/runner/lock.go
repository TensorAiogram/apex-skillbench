package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// EvaluationLockFileName is the OS-lock file kept inside a run directory. The
// file itself may remain after evaluation; the operating system releases the
// exclusive lock when its descriptor is closed or the process exits.
const EvaluationLockFileName = ".evaluation.lock"

// ErrRunLocked reports that another evaluator currently holds the run's
// exclusive evaluation lock.
var ErrRunLocked = errors.New("run is locked by another evaluator")

// ErrLockUnsupported reports that exclusive OS locking is not implemented for
// the current platform. Evaluation and recovery fail closed rather than
// proceeding without mutual exclusion.
var ErrLockUnsupported = errors.New("exclusive evaluation locking is not supported on this platform")

// errLockUnavailable is returned by platform lock implementations when the
// exclusive lock is already held elsewhere. It is translated to ErrRunLocked.
var errLockUnavailable = errors.New("lock is already held")

// RunLock is an exclusive, OS-released lock on one run directory.
type RunLock struct {
	file *os.File
}

// lockFileExclusiveFn is a test seam for simulating a platform on which
// exclusive locking is unavailable. Production behavior always uses the
// platform-specific lockFileExclusive implementation.
var lockFileExclusiveFn = lockFileExclusive

// acquireRunLock takes a non-blocking exclusive OS lock for runDir. It never
// overwrites or deletes the lock file. If another process or goroutine holds
// the lock, acquisition fails with ErrRunLocked.
func acquireRunLock(runDir string) (*RunLock, error) {
	path := filepath.Join(runDir, EvaluationLockFileName)
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: evaluation lock must be a regular file, not a symbolic link or special file", ErrRunInvalid)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("cannot inspect evaluation lock: %w", err)
	}

	f, err := openLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open evaluation lock: %w", err)
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return nil, fmt.Errorf("cannot inspect opened evaluation lock: %w", statErr)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: evaluation lock must be a regular file", ErrRunInvalid)
	}
	if err := lockFileExclusiveFn(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errLockUnavailable) {
			return nil, fmt.Errorf("%w: %s", ErrRunLocked, runDir)
		}
		return nil, fmt.Errorf("cannot acquire evaluation lock: %w", err)
	}
	return &RunLock{file: f}, nil
}

// Release unlocks and closes the lock file. It is safe to call more than once.
// Closing the descriptor releases the OS lock even if an explicit unlock fails.
func (l *RunLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	unlockErr := unlockFile(f)
	closeErr := f.Close()
	return errors.Join(unlockErr, closeErr)
}
