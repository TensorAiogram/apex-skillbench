//go:build windows

package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsTransactionLockIsExclusiveAndReusable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, TransactionLockFileName)
	first, err := acquireLock(path)
	if err != nil {
		t.Fatalf("acquire first lock: %v", err)
	}
	if second, err := acquireLock(path); !errors.Is(err, ErrLocked) {
		if second != nil {
			_ = second.Release()
		}
		t.Fatalf("second lock error = %v, want ErrLocked", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("release first lock: %v", err)
	}
	third, err := acquireLock(path)
	if err != nil {
		t.Fatalf("reacquire released lock: %v", err)
	}
	if err := third.Release(); err != nil {
		t.Fatalf("release reacquired lock: %v", err)
	}
}

func TestWindowsExistingLockDoesNotCreateMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, TransactionLockFileName)
	if lock, err := acquireExistingLock(path); !errors.Is(err, ErrIncomplete) {
		if lock != nil {
			_ = lock.Release()
		}
		t.Fatalf("acquire missing existing lock error = %v, want ErrIncomplete", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("existing-lock acquisition created lock file or failed unexpectedly: %v", err)
	}
	created, err := acquireLock(path)
	if err != nil {
		t.Fatalf("create lock: %v", err)
	}
	if err := created.Release(); err != nil {
		t.Fatalf("release created lock: %v", err)
	}
	existing, err := acquireExistingLock(path)
	if err != nil {
		t.Fatalf("acquire existing lock: %v", err)
	}
	if err := existing.Release(); err != nil {
		t.Fatalf("release existing lock: %v", err)
	}
}
