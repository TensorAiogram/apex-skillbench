package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
	"github.com/apex-skillbench/apex-skillbench/internal/evaluation"
	"github.com/apex-skillbench/apex-skillbench/internal/workspace"
)

// EvaluateOptions configures evaluation of one prepared run.
type EvaluateOptions struct {
	// RunDir is the run directory created by Prepare.
	RunDir string
	// AllowCommands authorizes command checks. Without it, a run containing any
	// command check is refused before anything executes.
	AllowCommands bool
	// Now is injectable for deterministic tests.
	Now func() time.Time
}

// resolveRunDirectory validates that path is a real, non-symlink run directory
// and returns its absolute path.
func resolveRunDirectory(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: run path is required", ErrRunInvalid)
	}
	absRunDir, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve run path: %v", ErrRunInvalid, err)
	}
	info, err := os.Lstat(absRunDir)
	if err != nil {
		return "", fmt.Errorf("%w: cannot access run path: %v", ErrRunInvalid, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("%w: run path must be a real directory", ErrRunInvalid)
	}
	return absRunDir, nil
}

// Evaluate verifies a READY run and its workspace manifest, then evaluates the
// task checks and persists results.json, trace events and the final lifecycle
// state in run.json.
//
// Evaluation continues after a failed check unless the persisted execution
// configuration disables it. Command checks require explicit authorization via
// AllowCommands. Subprocess execution is not a sandbox.
func Evaluate(ctx context.Context, opts EvaluateOptions) (*Results, error) {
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
	if r.Status != StatusReady {
		if r.Status == StatusEvaluating {
			// A second evaluator sees EVALUATING while the active evaluator
			// holds the lock; an interrupted run has no lock holder.
			lock, lockErr := acquireRunLock(absRunDir)
			if lockErr != nil {
				if errors.Is(lockErr, ErrRunLocked) {
					return nil, fmt.Errorf("%w: %s", ErrRunLocked, absRunDir)
				}
				return nil, lockErr
			}
			_ = lock.Release()
			return nil, fmt.Errorf("%w: run status is %s and no active evaluation lock exists; evaluation was interrupted (use apex benchmark recover): %w", ErrRunNotReady, r.Status, ErrRunInterrupted)
		}
		return nil, fmt.Errorf("%w: run status is %s, expected %s", ErrRunNotReady, r.Status, StatusReady)
	}

	lock, err := acquireRunLock(absRunDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	// Reload under the exclusive lock so state decisions are made against the
	// current persisted run, not a snapshot read before locking.
	r, err = LoadRun(absRunDir)
	if err != nil {
		return nil, err
	}
	if r.Status != StatusReady {
		return nil, fmt.Errorf("%w: run status is %s, expected %s", ErrRunNotReady, r.Status, StatusReady)
	}
	if r.Files.Manifest != r.Workspace.ManifestFile {
		return nil, fmt.Errorf("%w: manifest file names disagree", ErrRunInvalid)
	}

	resultsPath := filepath.Join(absRunDir, r.Files.Results)
	if _, err := os.Lstat(resultsPath); err == nil {
		return nil, fmt.Errorf("%w: %s", ErrResultsAlreadyPresent, r.Files.Results)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: cannot inspect results file: %v", ErrRunInvalid, err)
	}

	manifest, err := loadRunManifest(absRunDir, *r)
	if err != nil {
		return nil, err
	}
	workspacePath := filepath.Join(absRunDir, filepath.FromSlash(r.Workspace.Directory))
	if err := workspace.Verify(workspacePath, manifest); err != nil {
		return nil, fmt.Errorf("%w: workspace verification failed: %v", ErrManifestMismatch, err)
	}

	definition, err := LoadDefinition(absRunDir, *r)
	if err != nil {
		return nil, err
	}

	evalWorkspace := workspacePath
	isAgentTask := definition.Task.Agent != nil
	if isAgentTask {
		if r.Submission == nil || r.Submission.Directory != SubmissionDirName {
			return nil, fmt.Errorf("%w: agent task has no submission workspace", ErrRunInvalid)
		}
		if r.AgentState == nil {
			return nil, fmt.Errorf("%w: task %q defines an agent prompt; run apex benchmark agent-run first", ErrAgentNotCompleted, r.TaskID)
		}
		submissionPath := filepath.Join(absRunDir, SubmissionDirName)
		switch r.AgentState.Status {
		case AgentCompleted:
			subInfo, statErr := os.Lstat(submissionPath)
			if statErr != nil || subInfo.Mode()&fs.ModeSymlink != 0 || !subInfo.IsDir() {
				return nil, fmt.Errorf("%w: submission must be a real directory", ErrRunInvalid)
			}
			if err := verifyMountedSkills(submissionPath, r.AgentState.Skills); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrSkillIntegrity, err)
			}
			res, loadErr := LoadAgentResult(absRunDir, *r)
			if loadErr != nil {
				return nil, fmt.Errorf("%w: %v", ErrAgentNotCompleted, loadErr)
			}
			if res.Status != agent.StatusCompleted {
				return nil, fmt.Errorf("%w: agent result status is %s", ErrAgentNotCompleted, res.Status)
			}
		case AgentRunning:
			// We hold the run lock here, so no active agent process remains.
			return nil, fmt.Errorf("%w: agent execution status is running with no active lock holder and was interrupted; use apex benchmark recover: %w", ErrAgentNotCompleted, ErrAgentInterrupted)
		default:
			return nil, fmt.Errorf("%w: agent execution status is %s; no automatic rerun is performed", ErrAgentNotCompleted, r.AgentState.Status)
		}
		evalWorkspace = submissionPath
	}

	checks := definition.Task.Evaluation.Checks
	if hasCommandCheck(checks) && !opts.AllowCommands {
		return nil, fmt.Errorf("%w: task contains command checks; pass --allow-commands to authorize local command execution (this is not a sandbox)", ErrCommandsUnauthorized)
	}

	tracer, err := OpenTraceWriter(filepath.Join(absRunDir, r.Files.Trace), opts.Now)
	if err != nil {
		return nil, err
	}
	tracerClosed := false
	closeTracer := func() error {
		if tracerClosed {
			return nil
		}
		tracerClosed = true
		return tracer.Close()
	}
	abort := func(cause error) (*Results, error) {
		_ = closeTracer()
		return nil, cause
	}

	if err := transitionTraced(r, StatusEvaluating, tracer, opts.Now); err != nil {
		return abort(err)
	}
	if err := SaveRun(absRunDir, *r); err != nil {
		return abort(err)
	}
	if err := tracer.Append(TraceEvent{Event: EventEvaluationStarted}); err != nil {
		return abort(err)
	}

	startedAt := opts.Now().UTC()
	taskSeconds := r.Execution.TimeoutSeconds
	if r.Execution.TaskTimeoutSeconds > 0 {
		taskSeconds = r.Execution.TaskTimeoutSeconds
	}
	effectiveSeconds := taskSeconds
	if r.Execution.RunTimeoutSeconds > 0 {
		if started, err := time.Parse(time.RFC3339Nano, r.Execution.RunStartedAt); err == nil {
			remaining := time.Duration(r.Execution.RunTimeoutSeconds)*time.Second - startedAt.Sub(started)
			if remaining < 0 {
				remaining = 0
			}
			if remaining/time.Second < time.Duration(effectiveSeconds)*time.Second/time.Second {
				effectiveSeconds = int(remaining / time.Second)
				if effectiveSeconds == 0 && remaining > 0 {
					effectiveSeconds = 1
				}
			}
		}
	}
	if effectiveSeconds < 1 {
		effectiveSeconds = 1
	}
	evalCtx, cancel := context.WithTimeout(ctx, time.Duration(effectiveSeconds)*time.Second)
	defer cancel()

	results, evalErr := EvaluateChecks(evalCtx, evalWorkspace, checks, CheckOptions{
		AllowCommands:  opts.AllowCommands,
		MaxOutputBytes: r.Execution.MaxOutputBytes,
		StopOnFailure:  !r.Execution.ContinueOnFailure,
		OnResult: func(res CheckResult) error {
			duration := res.DurationMS
			return tracer.Append(TraceEvent{
				Event:           EventCheckCompleted,
				CheckID:         res.ID,
				CheckType:       res.Type,
				CheckStatus:     res.Status,
				DurationMS:      &duration,
				ExitCode:        res.ExitCode,
				OutputTruncated: res.StdoutTruncated || res.StderrTruncated,
			})
		},
	})
	if results == nil {
		results = []CheckResult{}
	}

	finalStatus, runErrors := classifyOutcome(ctx, evalCtx, results, evalErr)
	finishedAt := opts.Now().UTC()

	resultsDoc := Results{
		SchemaVersion:      ResultsSchemaVersion,
		RunID:              r.ID,
		Status:             finalStatus,
		CommandsAuthorized: opts.AllowCommands,
		StartedAt:          startedAt,
		CompletedAt:        finishedAt,
		Checks:             results,
		Summary:            Summarize(results),
		Errors:             runErrors,
	}
	resultsData, err := marshalJSON(resultsDoc)
	if err != nil {
		return abort(fmt.Errorf("cannot encode results: %w", err))
	}
	if err := writeFileAtomic(resultsPath, resultsData, 0o644); err != nil {
		cause := fmt.Errorf("cannot write results: %w", err)
		r.Errors = append(r.Errors, RunError{Code: "results_write_failed", Message: "cannot write results.json"})
		if transErr := r.TransitionAt(StatusFailed, opts.Now()); transErr == nil {
			_ = tracer.Append(TraceEvent{Event: EventLifecycleTransition, From: StatusEvaluating, To: StatusFailed, Status: StatusFailed})
			_ = SaveRun(absRunDir, *r)
		}
		return abort(cause)
	}

	r.Errors = append(r.Errors, runErrors...)
	if err := transitionTraced(r, finalStatus, tracer, opts.Now); err != nil {
		return abort(err)
	}
	var traceErr error
	summary := resultsDoc.Summary
	if err := tracer.Append(TraceEvent{
		Event:   EventEvaluationFinished,
		Status:  finalStatus,
		Summary: &summary,
	}); err != nil {
		traceErr = err
	}
	if err := SaveRun(absRunDir, *r); err != nil {
		return abort(err)
	}
	if err := closeTracer(); err != nil && traceErr == nil {
		traceErr = err
	}
	if traceErr != nil {
		return &resultsDoc, fmt.Errorf("cannot write trace: %w", traceErr)
	}

	var agentResult *agent.Result
	if r.AgentState != nil {
		loaded, loadErr := LoadAgentResult(absRunDir, *r)
		if loadErr == nil {
			agentResult = &loaded
		}
	}
	checkInputs := make([]evaluation.CheckInput, 0, len(resultsDoc.Checks))
	for _, check := range resultsDoc.Checks {
		checkInputs = append(checkInputs, evaluation.CheckInput{
			ID: check.ID, Name: check.Name, Type: check.Type,
			Status: string(check.Status), DurationMS: check.DurationMS,
			ExitCode: check.ExitCode, Message: check.Message, Error: check.Error,
		})
	}
	skillEvidence := make([]evaluation.SkillEvidence, 0)
	model := ""
	agentIdentity := evaluation.Identity{}
	var agentUsage *agent.Usage
	var agentDuration *int64
	if agentResult != nil {
		agentIdentity = evaluation.Identity{ID: agentResult.Adapter.ID, Version: agentResult.Adapter.Version}
		model = agentResult.RequestedModel
		if agentResult.ResolvedModel != "" {
			model = agentResult.ResolvedModel
		}
		agentUsage = agentResult.Usage
		if !agentResult.CompletedAt.Before(agentResult.StartedAt) {
			d := agentResult.CompletedAt.Sub(agentResult.StartedAt).Milliseconds()
			if d >= 0 {
				agentDuration = &d
			}
		}
		for _, skill := range agentResult.Skills {
			skillEvidence = append(skillEvidence, evaluation.SkillEvidence{ID: skill.ID, ContentHash: skill.ContentHash, Supplied: skill.Supplied, Available: skill.Available, Discovered: skill.Discovered, Invocation: skill.Invocation})
		}
	}
	if agentIdentity.ID == "" && r.AgentState != nil {
		agentIdentity = evaluation.Identity{ID: r.AgentState.Adapter, Version: r.AgentState.AdapterVersion}
	}
	var submissionManifest string
	if r.Submission != nil {
		manifest, snapshotErr := workspace.Snapshot(filepath.Join(absRunDir, r.Submission.Directory), workspace.DefaultLimits())
		if snapshotErr != nil {
			cause := fmt.Errorf("cannot snapshot submission evidence: %w", snapshotErr)
			r.Errors = append(r.Errors, RunError{Code: "submission_snapshot_failed", Message: "cannot snapshot submission workspace integrity evidence"})
			if transErr := r.TransitionAt(StatusFailed, opts.Now()); transErr == nil {
				_ = tracer.Append(TraceEvent{Event: EventLifecycleTransition, From: StatusEvaluating, To: StatusFailed, Status: StatusFailed})
				_ = SaveRun(absRunDir, *r)
			}
			_ = closeTracer()
			return &resultsDoc, cause
		}
		submissionManifest = manifest.ContentHash
	}
	evaluationResult, buildErr := evaluation.Build(evaluation.Options{Now: opts.Now, Input: evaluation.TaskInput{
		BenchmarkID: r.Suite.ID, BenchmarkVersion: r.Suite.Version, TaskID: r.TaskID, DefinitionHash: r.DefinitionHash,
		Category: string(definition.Task.Category), FixtureManifestHash: r.FixtureManifestHash,
		SubmissionManifestHash: submissionManifest, RunStatus: evaluation.RunStatus(r.Status),
		ResultsStatus: string(resultsDoc.Status), RunID: r.ID, Agent: agentIdentity, Model: model,
		StartedAt: resultsDoc.StartedAt, CompletedAt: resultsDoc.CompletedAt,
		Checks: checkInputs, CheckDefinitions: definition.Task.Evaluation.Checks,
		Skills: skillEvidence, AgentDurationMS: agentDuration, AgentUsage: agentUsage,
	}})
	if buildErr != nil {
		cause := fmt.Errorf("cannot build evaluation report: %w", buildErr)
		r.Errors = append(r.Errors, RunError{Code: "evaluation_build_failed", Message: "cannot build evaluation evidence from complete results"})
		if transErr := r.TransitionAt(StatusFailed, opts.Now()); transErr == nil {
			_ = tracer.Append(TraceEvent{Event: EventLifecycleTransition, From: StatusEvaluating, To: StatusFailed, Status: StatusFailed})
			_ = SaveRun(absRunDir, *r)
		}
		_ = closeTracer()
		return &resultsDoc, cause
	}
	if writeErr := evaluation.WriteEvaluationAtomically(absRunDir, evaluationResult); writeErr != nil {
		cause := fmt.Errorf("cannot write evaluation report: %w", writeErr)
		r.Errors = append(r.Errors, RunError{Code: "evaluation_persistence_failed", Message: "cannot persist evaluation evidence and hash"})
		if transErr := r.TransitionAt(StatusFailed, opts.Now()); transErr == nil {
			_ = tracer.Append(TraceEvent{Event: EventLifecycleTransition, From: StatusEvaluating, To: StatusFailed, Status: StatusFailed})
			_ = SaveRun(absRunDir, *r)
		}
		_ = closeTracer()
		return &resultsDoc, cause
	}
	return &resultsDoc, nil
}

func loadRunManifest(runDir string, r Run) (workspace.Manifest, error) {
	path := filepath.Join(runDir, r.Files.Manifest)
	data, err := readRegularFileBounded(path, workspace.MaxManifestBytes)
	if err != nil {
		return workspace.Manifest{}, fmt.Errorf("%w: cannot read manifest: %v", ErrManifestMismatch, err)
	}
	var m workspace.Manifest
	if err := decodeStrictJSON(data, &m); err != nil {
		return workspace.Manifest{}, fmt.Errorf("%w: cannot decode manifest: %v", workspace.ErrManifest, err)
	}
	if err := workspace.ValidateManifest(m); err != nil {
		return workspace.Manifest{}, err
	}
	if m.ContentHash != r.FixtureManifestHash {
		return workspace.Manifest{}, fmt.Errorf("%w: manifest content hash differs from run metadata", ErrManifestMismatch)
	}
	if m.FileCount != r.Workspace.FileCount || m.TotalBytes != r.Workspace.TotalBytes {
		return workspace.Manifest{}, fmt.Errorf("%w: manifest totals differ from run metadata", ErrManifestMismatch)
	}
	return m, nil
}

func hasCommandCheck(checks []benchmark.Check) bool {
	for _, c := range checks {
		if c.Type == benchmark.CheckCommand {
			return true
		}
	}
	return false
}

func classifyOutcome(parent, evalCtx context.Context, results []CheckResult, evalErr error) (Status, []RunError) {
	var errorsOut []RunError
	if parent.Err() != nil && errors.Is(parent.Err(), context.Canceled) {
		errorsOut = append(errorsOut, RunError{Code: "evaluation_cancelled", Message: "evaluation was cancelled"})
		return StatusCancelled, errorsOut
	}
	timedOut := false
	hasError := evalErr != nil
	for _, res := range results {
		switch res.Status {
		case CheckTimedOut:
			timedOut = true
		case CheckError:
			hasError = true
			msg := res.Error
			if msg == "" {
				msg = res.Message
			}
			errorsOut = append(errorsOut, RunError{Code: "check_error", Message: fmt.Sprintf("check %q: %s", res.ID, msg)})
		}
	}
	if timedOut || errors.Is(parent.Err(), context.DeadlineExceeded) || errors.Is(evalCtx.Err(), context.DeadlineExceeded) {
		errorsOut = append([]RunError{{Code: "evaluation_timed_out", Message: "evaluation exceeded its timeout or a command check timed out"}}, errorsOut...)
		return StatusTimedOut, errorsOut
	}
	if hasError {
		if evalErr != nil {
			errorsOut = append(errorsOut, RunError{Code: "evaluation_error", Message: evalErr.Error()})
		}
		return StatusFailed, errorsOut
	}
	return StatusCompleted, nil
}
