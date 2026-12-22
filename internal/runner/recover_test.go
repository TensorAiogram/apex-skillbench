package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func markRunEvaluating(t *testing.T, runDir string) *Run {
	t.Helper()
	r, err := LoadRun(runDir)
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if err := r.TransitionAt(StatusEvaluating, time.Now().UTC()); err != nil {
		t.Fatalf("transition to EVALUATING: %v", err)
	}
	if err := SaveRun(runDir, *r); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
	return r
}

func TestEvaluateDetectsInterruptedRunWithoutRerunning(t *testing.T) {
	suite := commandTaskSuite(t, 10)
	_, runDir := prepareTestRun(t, suite, "command-task", PrepareOptions{})
	markRunEvaluating(t, runDir)

	runBefore, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	traceBefore, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}

	_, err = Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
	if !errors.Is(err, ErrRunInterrupted) || !errors.Is(err, ErrRunNotReady) {
		t.Fatalf("Evaluate on interrupted run = %v, want ErrRunInterrupted and ErrRunNotReady", err)
	}
	if _, statErr := os.Stat(filepath.Join(runDir, WorkspaceDirName, "created.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Evaluate reran command checks on interrupted run: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Evaluate created results on interrupted run: %v", statErr)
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
		t.Fatal("Evaluate modified an interrupted run")
	}
	if r, err := LoadRun(runDir); err != nil || r.Status != StatusEvaluating {
		t.Fatalf("interrupted run status = %+v (%v)", r, err)
	}
}

func TestRecoverInterruptedRunPreservesArtifacts(t *testing.T) {
	suite := commandTaskSuite(t, 10)
	_, runDir := prepareTestRun(t, suite, "command-task", PrepareOptions{})
	markRunEvaluating(t, runDir)

	partialResults := []byte(`{"partial": true}`)
	if err := os.WriteFile(filepath.Join(runDir, ResultsFileName), partialResults, 0o644); err != nil {
		t.Fatal(err)
	}
	traceBefore, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}

	fixed := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
	recovered, err := Recover(RecoverOptions{RunDir: runDir, Now: func() time.Time { return fixed }})
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if recovered.Status != StatusFailed || recovered.CompletedAt == nil || !recovered.CompletedAt.Equal(fixed) {
		t.Fatalf("recovered run = %+v", recovered)
	}
	if !hasRunError(recovered.Errors, "evaluation_interrupted") {
		t.Fatalf("recovered errors = %+v", recovered.Errors)
	}
	if _, statErr := os.Stat(filepath.Join(runDir, WorkspaceDirName, "created.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Recover reran command checks: %v", statErr)
	}
	gotResults, err := os.ReadFile(filepath.Join(runDir, ResultsFileName))
	if err != nil {
		t.Fatalf("partial results removed: %v", err)
	}
	if !bytes.Equal(gotResults, partialResults) {
		t.Fatalf("Recover overwrote partial results: %q", gotResults)
	}
	traceAfter, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(traceAfter, traceBefore) {
		t.Fatal("Recover modified existing trace data")
	}
	trace, err := ReadTrace(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatalf("ReadTrace after recover: %v", err)
	}
	last := trace[len(trace)-1]
	if last.Event != EventLifecycleTransition || last.From != StatusEvaluating || last.To != StatusFailed {
		t.Fatalf("last trace event = %+v", last)
	}
	loaded, err := LoadRun(runDir)
	if err != nil || loaded.Status != StatusFailed || !hasRunError(loaded.Errors, "evaluation_interrupted") {
		t.Fatalf("persisted run = %+v (%v)", loaded, err)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true}); !errors.Is(err, ErrRunNotReady) {
		t.Fatalf("recovered run must not be re-evaluated, got %v", err)
	}
	if _, err := Recover(RecoverOptions{RunDir: runDir}); !errors.Is(err, ErrRunNotInterrupted) {
		t.Fatalf("second recover should be refused, got %v", err)
	}
}

func TestRecoverWithCompleteValidResultsPreservesEvidence(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	markRunEvaluating(t, runDir)
	resultsDoc := Results{
		SchemaVersion: ResultsSchemaVersion,
		RunID:         func() string { r, _ := LoadRun(runDir); return r.ID }(),
		Status:        StatusCompleted,
		StartedAt:     time.Now().UTC().Add(-time.Second),
		CompletedAt:   time.Now().UTC(),
		Checks:        []CheckResult{{ID: "stats exists", Name: "stats exists", Type: "file_exists", Status: CheckPassed, DurationMS: 1}},
	}
	resultsDoc.Summary = Summarize(resultsDoc.Checks)
	data, err := marshalJSON(resultsDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, ResultsFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	recovered, err := Recover(RecoverOptions{RunDir: runDir})
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != StatusFailed {
		t.Fatalf("recovered status = %s", recovered.Status)
	}
	if !hasRunError(recovered.Errors, "evaluation_interrupted") {
		t.Fatalf("missing interruption detail: %+v", recovered.Errors)
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); err != nil {
		t.Fatalf("complete results removed: %v", err)
	}
}

func TestRecoverRefusesActiveLockAndNonInterruptedRun(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})

	if _, err := Recover(RecoverOptions{RunDir: runDir}); !errors.Is(err, ErrRunNotInterrupted) {
		t.Fatalf("Recover on READY run = %v, want ErrRunNotInterrupted", err)
	}
	if r, err := LoadRun(runDir); err != nil || r.Status != StatusReady {
		t.Fatalf("READY run changed: %+v (%v)", r, err)
	}

	markRunEvaluating(t, runDir)
	runBefore, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquireRunLock(runDir)
	if err != nil {
		t.Fatalf("acquire test lock: %v", err)
	}
	if _, err := Recover(RecoverOptions{RunDir: runDir}); !errors.Is(err, ErrRunLocked) {
		t.Fatalf("Recover while locked = %v, want ErrRunLocked", err)
	}
	runAfter, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(runBefore, runAfter) {
		t.Fatal("refused Recover modified run.json")
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if recovered, err := Recover(RecoverOptions{RunDir: runDir}); err != nil || recovered.Status != StatusFailed {
		t.Fatalf("Recover after unlock = %+v, %v", recovered, err)
	}
}

func TestRecoverPreservesCorruptTraceAndRecordsTraceError(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	markRunEvaluating(t, runDir)
	tracePath := filepath.Join(runDir, TraceFileName)
	f, err := os.OpenFile(tracePath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{not-json\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := Recover(RecoverOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if recovered.Status != StatusFailed || !hasRunError(recovered.Errors, "evaluation_interrupted") ||
		!hasRunError(recovered.Errors, "recovery_trace_error") {
		t.Fatalf("recovered run = %+v", recovered)
	}
	after, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("Recover modified a corrupt trace")
	}
}
