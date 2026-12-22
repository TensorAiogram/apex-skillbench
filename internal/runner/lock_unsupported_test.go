package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func withUnsupportedLocking(t *testing.T) {
	t.Helper()
	previous := lockFileExclusiveFn
	lockFileExclusiveFn = func(*os.File) error { return ErrLockUnsupported }
	t.Cleanup(func() { lockFileExclusiveFn = previous })
}

func TestAcquireRunLockFailsClosedWhenLockingUnsupported(t *testing.T) {
	runDir := t.TempDir()
	withUnsupportedLocking(t)

	lock, err := acquireRunLock(runDir)
	if err == nil || lock != nil {
		t.Fatalf("acquireRunLock = %+v, %v; want nil lock and ErrLockUnsupported", lock, err)
	}
	if !errors.Is(err, ErrLockUnsupported) {
		t.Fatalf("acquireRunLock error = %v, want ErrLockUnsupported", err)
	}
	// The failed acquisition must close the lock file so no descriptor leaks.
	if _, err := os.Stat(filepath.Join(runDir, EvaluationLockFileName)); err != nil {
		t.Fatalf("stat lock file: %v", err)
	}
}

func TestEvaluateAndRecoverFailClosedWhenLockingUnsupported(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	withUnsupportedLocking(t)

	runBefore, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceBefore, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrLockUnsupported) {
		t.Fatalf("Evaluate without supported lock = %v, want ErrLockUnsupported", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Evaluate without supported lock created results.json: %v", err)
	}
	runAfter, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceAfter, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(runBefore, runAfter) || !bytes.Equal(traceBefore, traceAfter) {
		t.Fatal("Evaluate without supported lock modified run files")
	}
	if r, err := LoadRun(runDir); err != nil || r.Status != StatusReady {
		t.Fatalf("run after refused Evaluate = %+v (%v)", r, err)
	}

	markRunEvaluating(t, runDir)
	partialResults := []byte(`{"partial": true}`)
	if err := os.WriteFile(filepath.Join(runDir, ResultsFileName), partialResults, 0o644); err != nil {
		t.Fatal(err)
	}
	runBefore, err = os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceBefore, err = os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrLockUnsupported) {
		t.Fatalf("Evaluate on EVALUATING run without supported lock = %v, want ErrLockUnsupported", err)
	} else if errors.Is(err, ErrRunInterrupted) {
		t.Fatalf("Evaluate without supported lock misclassified run as interrupted: %v", err)
	}
	if _, err := Recover(RecoverOptions{RunDir: runDir}); !errors.Is(err, ErrLockUnsupported) {
		t.Fatalf("Recover without supported lock = %v, want ErrLockUnsupported", err)
	}
	runAfter, err = os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceAfter, err = os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(runBefore, runAfter) || !bytes.Equal(traceBefore, traceAfter) {
		t.Fatal("Evaluate or Recover without supported lock modified run files")
	}
	gotResults, err := os.ReadFile(filepath.Join(runDir, ResultsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotResults, partialResults) {
		t.Fatalf("Recover without supported lock changed partial results: %q", gotResults)
	}
	if r, err := LoadRun(runDir); err != nil || r.Status != StatusEvaluating {
		t.Fatalf("run after refused Recover = %+v (%v)", r, err)
	}
}
