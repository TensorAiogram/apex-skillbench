package runner

import (
	"fmt"
	"path/filepath"
	"time"
)

// RecoverOptions configures explicit recovery of an interrupted run.
type RecoverOptions struct {
	// RunDir is the run directory left in EVALUATING state by an interrupted
	// evaluation.
	RunDir string
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

// Recover safely closes out an interrupted evaluation. It acquires the same
// exclusive OS lock used by Evaluate and therefore refuses to act while another
// evaluator is running. Once locked, it reloads the run, requires status
// EVALUATING, appends a recovery lifecycle event to a valid trace when possible,
// records the stable error code evaluation_interrupted, and atomically saves the
// run in FAILED state.
//
// Recover never executes checks, never transitions the run back to READY, and
// never deletes or overwrites existing results.json or trace data. If a partial
// results.json exists, it is left untouched; run.json is authoritative for the
// failed interrupted state.
func Recover(opts RecoverOptions) (*Run, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	absRunDir, err := resolveRunDirectory(opts.RunDir)
	if err != nil {
		return nil, err
	}
	r, err := LoadRun(absRunDir)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusEvaluating {
		return nil, fmt.Errorf("%w: run status is %s, expected %s", ErrRunNotInterrupted, r.Status, StatusEvaluating)
	}

	lock, err := acquireRunLock(absRunDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	// Reload under the lock so recovery cannot race with a finishing or newly
	// started evaluation.
	r, err = LoadRun(absRunDir)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusEvaluating {
		return nil, fmt.Errorf("%w: run status is %s, expected %s", ErrRunNotInterrupted, r.Status, StatusEvaluating)
	}

	tracePath := filepath.Join(absRunDir, r.Files.Trace)
	var traceIssue string
	tracer, traceErr := OpenTraceWriter(tracePath, opts.Now)
	if traceErr != nil {
		// Preserve a corrupt or oversized trace untouched rather than replacing
		// or truncating it. The run state itself is still recovered.
		traceIssue = "could not append recovery trace event: " + traceErr.Error()
	} else {
		if err := tracer.Append(TraceEvent{
			Event:  EventLifecycleTransition,
			From:   StatusEvaluating,
			To:     StatusFailed,
			Status: StatusFailed,
		}); err != nil {
			traceIssue = "could not append recovery trace event: " + err.Error()
		}
		if err := tracer.Close(); err != nil && traceIssue == "" {
			traceIssue = "could not close recovery trace: " + err.Error()
		}
	}

	if err := r.TransitionAt(StatusFailed, opts.Now()); err != nil {
		return nil, err
	}
	r.Errors = append(r.Errors, RunError{
		Code:    "evaluation_interrupted",
		Message: "evaluation was interrupted before completion; partial results and trace data were preserved",
	})
	if traceIssue != "" {
		r.Errors = append(r.Errors, RunError{
			Code:    "recovery_trace_error",
			Message: traceIssue,
		})
	}
	if err := SaveRun(absRunDir, *r); err != nil {
		return nil, err
	}
	return r, nil
}
