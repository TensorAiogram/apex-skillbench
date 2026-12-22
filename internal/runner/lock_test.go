package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForRunUnlock(t *testing.T, runDir string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		lock, err := acquireRunLock(runDir)
		if err == nil {
			if releaseErr := lock.Release(); releaseErr != nil {
				t.Fatalf("release lock: %v", releaseErr)
			}
			return
		}
		if !errors.Is(err, ErrRunLocked) {
			t.Fatalf("acquire lock after termination: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("evaluation lock was not released")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestEvaluateRejectsSecondEvaluatorWhileLockHeld(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")
	argv := helperArgv(t, "waitfile", started, release)
	suite := writeSuite(t, `  - id: wait-task
    name: Wait task
    category: bug_fix
    timeout_seconds: 10
    input:
      instructions: Wait for release.
    expected:
      outcomes:
        - released
    evaluation:
      checks:
        - name: wait
          type: command
          argv:
`+yamlArgv(t, argv))
	r, runDir := prepareTestRun(t, suite, "wait-task", PrepareOptions{})

	type outcome struct {
		results *Results
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
		done <- outcome{results: results, err: err}
	}()
	waitForFile(t, started, 5*time.Second)

	runBefore, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceBefore, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := LoadRun(runDir); err != nil || r.Status != StatusEvaluating {
		t.Fatalf("active evaluator did not move run to EVALUATING: %+v (%v)", r, err)
	}

	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true}); !errors.Is(err, ErrRunLocked) {
		t.Fatalf("second evaluator error = %v, want ErrRunLocked", err)
	}
	runAfter, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceAfter, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(runBefore, runAfter) {
		t.Fatal("rejected second evaluator modified run.json")
	}
	if !bytes.Equal(traceBefore, traceAfter) {
		t.Fatal("rejected second evaluator modified trace.jsonl")
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected second evaluator created results.json: %v", err)
	}

	if err := os.WriteFile(release, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := <-done
	if first.err != nil {
		t.Fatalf("first evaluator: %v", first.err)
	}
	if first.results.Status != StatusCompleted || first.results.Summary.Passed != 1 {
		t.Fatalf("first results = %+v", first.results)
	}
	if r.ID == "" {
		t.Fatal("missing run id")
	}
	waitForRunUnlock(t, runDir)
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true}); !errors.Is(err, ErrRunNotReady) {
		t.Fatalf("completed run should not be re-evaluated, got %v", err)
	}
}

func TestConcurrentEvaluateOnlyOneSucceeds(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})

	const goroutines = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	successes := 0
	var mu sync.Mutex
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
			if err == nil && results.Status == StatusCompleted {
				mu.Lock()
				successes++
				mu.Unlock()
				errs <- nil
				return
			}
			if err == nil {
				errs <- errors.New("unexpected completed results")
				return
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	if successes != 1 {
		t.Fatalf("successful concurrent evaluations = %d, want 1", successes)
	}
	failures := 0
	for err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrRunLocked) && !errors.Is(err, ErrRunNotReady) {
			t.Errorf("unexpected concurrent evaluation error: %v", err)
		}
		failures++
	}
	if failures != goroutines-1 {
		t.Fatalf("failed concurrent evaluations = %d, want %d", failures, goroutines-1)
	}
	r, err := LoadRun(runDir)
	if err != nil || r.Status != StatusCompleted {
		t.Fatalf("final run = %+v (%v)", r, err)
	}
	waitForRunUnlock(t, runDir)
}

func TestEvaluationLockReleasedAfterCompletionAndErrors(t *testing.T) {
	t.Run("normal completion", func(t *testing.T) {
		suite := fileTaskSuite(t)
		_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
		if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		waitForRunUnlock(t, runDir)
	})

	t.Run("verification error", func(t *testing.T) {
		suite := fileTaskSuite(t)
		_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
		writeTestFile(t, runDir, "workspace/stats.py", "tampered\n")
		if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrManifestMismatch) {
			t.Fatalf("expected ErrManifestMismatch, got %v", err)
		}
		waitForRunUnlock(t, runDir)
	})

	t.Run("authorization refusal", func(t *testing.T) {
		suite := commandTaskSuite(t, 10)
		_, runDir := prepareTestRun(t, suite, "command-task", PrepareOptions{})
		if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrCommandsUnauthorized) {
			t.Fatalf("expected ErrCommandsUnauthorized, got %v", err)
		}
		waitForRunUnlock(t, runDir)
	})

	t.Run("execution error", func(t *testing.T) {
		suite := missingExecutableSuite(t)
		_, runDir := prepareTestRun(t, suite, "error-task", PrepareOptions{})
		results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
		if err != nil || results.Status != StatusFailed {
			t.Fatalf("Evaluate = %+v, %v", results, err)
		}
		waitForRunUnlock(t, runDir)
	})
}

func TestEvaluationLockReleasedOnProcessTermination(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	ready := filepath.Join(t.TempDir(), "lock-ready")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := exec.Command(exe, "-test.run=TestHelperProcess", "--", "lockhold", runDir, ready)
	var stderr bytes.Buffer
	helper.Stderr = &stderr
	if err := helper.Start(); err != nil {
		t.Fatalf("start lock helper: %v", err)
	}
	defer func() {
		if helper.Process != nil {
			_ = helper.Process.Kill()
			_ = helper.Wait()
		}
	}()
	waitForFile(t, ready, 5*time.Second)

	if _, err := acquireRunLock(runDir); !errors.Is(err, ErrRunLocked) {
		t.Fatalf("expected helper to hold lock, got %v (stderr=%s)", err, stderr.String())
	}
	if err := helper.Process.Kill(); err != nil {
		t.Fatalf("kill lock helper: %v", err)
	}
	if err := helper.Wait(); err == nil {
		t.Fatal("expected killed helper to return an error")
	}
	waitForRunUnlock(t, runDir)
}
