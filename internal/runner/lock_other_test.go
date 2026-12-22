//go:build !unix && !windows

package runner

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestUnsupportedPlatformLockImplementationFailsClosed(t *testing.T) {
	runDir := t.TempDir()
	path := filepath.Join(runDir, EvaluationLockFileName)
	f, err := openLockFile(path)
	if err != nil {
		t.Fatalf("openLockFile: %v", err)
	}
	defer f.Close()
	if err := lockFileExclusive(f); !errors.Is(err, ErrLockUnsupported) {
		t.Fatalf("lockFileExclusive = %v, want ErrLockUnsupported", err)
	}
	if err := unlockFile(f); err != nil {
		t.Fatalf("unlockFile = %v, want nil", err)
	}

	if lock, err := acquireRunLock(runDir); lock != nil || !errors.Is(err, ErrLockUnsupported) {
		t.Fatalf("acquireRunLock = %+v, %v; want nil lock and ErrLockUnsupported", lock, err)
	}
}
