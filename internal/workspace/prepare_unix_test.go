//go:build unix

package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestPrepareRejectsSpecialFiles(t *testing.T) {
	source := t.TempDir()
	fifo := filepath.Join(source, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo is not supported here: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "ws")
	_, err := Prepare(dest, source, DefaultLimits())
	if !errors.Is(err, ErrUnsafe) {
		t.Fatalf("expected ErrUnsafe for FIFO, got %v", err)
	}
	if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial workspace left behind: %v", statErr)
	}
}
