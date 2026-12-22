package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"
)

// RecoverOptions configures explicit recovery of an interrupted run.
type RecoverOptions struct {
	// RunDir is the run directory left in EVALUATING state by an interrupted
	// evaluation, or left with a running agent state by an interrupted agent
	// execution.
	RunDir string
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

type recoveryKind int

const (
	recoveryNone recoveryKind = iota
	recoveryEvaluation
	recoveryAgent
)

func recoveryKindOf(r Run) recoveryKind {
	if r.Status == StatusEvaluating {
		return recoveryEvaluation
	}
	if r.Status == StatusReady && r.AgentState != nil && r.AgentState.Status == AgentRunning {
		return recoveryAgent
	}
	return recoveryNone
}

// Recover safely closes out an interrupted evaluation or agent execution. It
// acquires the same exclusive OS lock used by Evaluate and AgentRun and
// therefore refuses to act while another operation is running. Once locked, it
// reloads the run, requires either EVALUATING status or a READY run whose agent
// execution state is still running, appends recovery events to a valid trace
// when possible, records a stable error code, and atomically saves the run in
// FAILED state.
//
// Recover never executes checks, never reruns an agent, never transitions the
// run back to READY, and never deletes or overwrites existing results.json,
// agent-result.json, trace data, or partial submission files. If a partial
// results or agent result exists, it is left untouched; run.json is
// authoritative for the failed interrupted state.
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
	if recoveryKindOf(*r) == recoveryNone {
		return nil, fmt.Errorf("%w: run status is %s and no interrupted agent execution was detected", ErrRunNotInterrupted, r.Status)
	}

	lock, err := acquireRunLock(absRunDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	// Reload under the lock so recovery cannot race with a finishing or newly
	// started evaluation or agent execution.
	r, err = LoadRun(absRunDir)
	if err != nil {
		return nil, err
	}
	kind := recoveryKindOf(*r)
	if kind == recoveryNone {
		return nil, fmt.Errorf("%w: run status is %s and no interrupted agent execution was detected", ErrRunNotInterrupted, r.Status)
	}

	now := opts.Now().UTC()
	tracePath := filepath.Join(absRunDir, r.Files.Trace)
	var traceIssue string
	switch kind {
	case recoveryEvaluation:
		resultsPath := filepath.Join(absRunDir, r.Files.Results)
		resultsDetail := "no results artifact was present; interrupted evaluation had no complete results"
		if data, readErr := readRegularFileBounded(resultsPath, MaxRunMetadataBytes); readErr == nil {
			var results Results
			if decErr := decodeStrictJSON(data, &results); decErr != nil {
				resultsDetail = "corrupt or incomplete results artifact was preserved"
			} else if results.RunID != r.ID || results.SchemaVersion != ResultsSchemaVersion || results.Status == StatusEvaluating {
				resultsDetail = "inconsistent results artifact was preserved"
			} else {
				summary := Summarize(results.Checks)
				if summary.Total != len(results.Checks) || results.CompletedAt.Before(results.StartedAt) {
					resultsDetail = "incomplete results artifact was preserved"
				} else {
					resultsDetail = "complete valid results artifact was preserved"
				}
			}
		} else if !errors.Is(readErr, fs.ErrNotExist) {
			resultsDetail = "unreadable results artifact was preserved"
		}
		traceIssue = appendRecoveryTrace(tracePath, opts.Now, TraceEvent{
			Event:  EventLifecycleTransition,
			From:   StatusEvaluating,
			To:     StatusFailed,
			Status: StatusFailed,
		})
		if err := r.TransitionAt(StatusFailed, now); err != nil {
			return nil, err
		}
		r.Errors = append(r.Errors, RunError{
			Code:    "evaluation_interrupted",
			Message: "evaluation was interrupted before completion; " + resultsDetail,
		})
	case recoveryAgent:
		traceIssue = appendRecoveryTrace(tracePath, opts.Now,
			TraceEvent{
				Event:          EventAgentFinished,
				Status:         StatusFailed,
				Adapter:        r.AgentState.Adapter,
				AgentStatus:    AgentFailed,
				AgentErrorCode: "agent_execution_interrupted",
			},
			TraceEvent{
				Event:  EventLifecycleTransition,
				From:   StatusReady,
				To:     StatusFailed,
				Status: StatusFailed,
			},
		)
		r.AgentState.Status = AgentFailed
		completed := now
		r.AgentState.CompletedAt = &completed
		r.AgentState.Error = &RunError{
			Code:    "agent_execution_interrupted",
			Message: "agent execution was interrupted before completion; partial submission and artifacts were preserved",
		}
		if err := r.TransitionAt(StatusFailed, now); err != nil {
			return nil, err
		}
		r.Errors = append(r.Errors, RunError{
			Code:    "agent_execution_interrupted",
			Message: "agent execution was interrupted before completion; partial submission, agent result, and trace data were preserved",
		})
	}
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

func appendRecoveryTrace(tracePath string, now func() time.Time, events ...TraceEvent) string {
	tracer, traceErr := OpenTraceWriter(tracePath, now)
	if traceErr != nil {
		// Preserve a corrupt or oversized trace untouched rather than replacing
		// or truncating it. The run state itself is still recovered.
		return "could not append recovery trace event: " + traceErr.Error()
	}
	var issue string
	for _, ev := range events {
		if err := tracer.Append(ev); err != nil {
			issue = "could not append recovery trace event: " + err.Error()
			break
		}
	}
	if err := tracer.Close(); err != nil && issue == "" {
		issue = "could not close recovery trace: " + err.Error()
	}
	return issue
}
