package runner

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
	"github.com/apex-skillbench/apex-skillbench/internal/config"
	"github.com/apex-skillbench/apex-skillbench/internal/findings"
	"github.com/apex-skillbench/apex-skillbench/internal/workspace"
)

// PrepareOptions configures workspace preparation for one benchmark task.
type PrepareOptions struct {
	// SuitePath is the benchmark suite directory or its suite.yaml file.
	SuitePath string
	// TaskID selects one task from the suite.
	TaskID string
	// RunsDir is the directory that holds run directories, typically .apex/runs.
	RunsDir string
	// Config supplies default timeout and output limits. The zero value uses
	// config.Default().
	Config config.Config
	// Limits bounds fixture copying. The zero value uses workspace.DefaultLimits().
	Limits workspace.Limits
	// RunID overrides generated run IDs, mainly for deterministic tests. An
	// existing run directory is never overwritten.
	RunID string
	// Now and Random are injectable for deterministic tests.
	Now    func() time.Time
	Random io.Reader
}

// NewRunID returns an identifier such as run-20261222t123456z-a1b2c3d4.
func NewRunID(now time.Time, random io.Reader) (string, error) {
	if random == nil {
		random = rand.Reader
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(random, buf); err != nil {
		return "", fmt.Errorf("cannot generate run id: %w", err)
	}
	return "run-" + now.UTC().Format("20060102t150405z") + "-" + hex.EncodeToString(buf), nil
}

// Prepare validates a suite, resolves taskID, creates an independent run
// directory and workspace, writes the manifest and task definition, and
// persists run metadata in READY state.
//
// Prepare never executes benchmark commands. On failure the newly created run
// directory is removed; existing runs and source fixtures are never modified.
func Prepare(opts PrepareOptions) (*Run, error) {
	if opts.SuitePath == "" {
		return nil, fmt.Errorf("%w: suite path is required", ErrSuiteInvalid)
	}
	if opts.TaskID == "" {
		return nil, fmt.Errorf("%w: task id is required", ErrTaskNotFound)
	}
	if opts.RunsDir == "" {
		return nil, fmt.Errorf("runs directory is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Limits == (workspace.Limits{}) {
		opts.Limits = workspace.DefaultLimits()
	}
	if opts.Config == (config.Config{}) {
		opts.Config = config.Default()
	}
	if err := opts.Config.Validate(); err != nil {
		return nil, err
	}

	report := benchmark.Inspect(opts.SuitePath)
	if report.Status == findings.StatusInvalid || report.Suite == nil {
		return nil, fmt.Errorf("%w: %s", ErrSuiteInvalid, suiteIssueSummary(report))
	}
	suite := *report.Suite

	var task *benchmark.Task
	for i := range suite.Tasks {
		if suite.Tasks[i].ID == opts.TaskID {
			t := suite.Tasks[i]
			task = &t
			break
		}
	}
	if task == nil {
		return nil, fmt.Errorf("%w: %q", ErrTaskNotFound, opts.TaskID)
	}

	root, err := resolveSuiteRoot(opts.SuitePath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSuiteInvalid, err)
	}
	fixtureRel := ""
	fixtureAbs := ""
	if task.Workspace != nil {
		fixtureRel = task.Workspace.Fixture
		if !benchmark.IsSafeRelativePath(fixtureRel) {
			return nil, fmt.Errorf("%w: task fixture path %q is not safe", ErrSuiteInvalid, fixtureRel)
		}
		fixtureAbs = filepath.Join(root, filepath.FromSlash(fixtureRel))
	}

	runTimeoutSeconds := opts.Config.Runner.TimeoutSeconds
	taskTimeoutSeconds := task.TimeoutSeconds
	timeoutSeconds := runTimeoutSeconds
	if taskTimeoutSeconds > 0 {
		timeoutSeconds = taskTimeoutSeconds
	}
	now := opts.Now().UTC()

	runID := opts.RunID
	runDir := ""
	generated := runID == ""
	for attempt := 0; attempt < 5; attempt++ {
		id := runID
		if generated {
			id, err = NewRunID(now, opts.Random)
			if err != nil {
				return nil, err
			}
		}
		runDir, err = CreateRunDir(opts.RunsDir, id)
		if err == nil {
			runID = id
			break
		}
		if generated && errors.Is(err, ErrRunExists) {
			continue
		}
		return nil, err
	}
	if runDir == "" {
		return nil, fmt.Errorf("%w: could not allocate a unique run id", ErrRunExists)
	}
	created := true
	fail := func(cause error) (*Run, error) {
		if !created {
			return nil, cause
		}
		if removeErr := os.RemoveAll(runDir); removeErr != nil {
			return nil, errors.Join(cause, fmt.Errorf("cannot remove partial run directory: %w", removeErr))
		}
		created = false
		return nil, cause
	}

	r := Run{
		SchemaVersion: RunSchemaVersion,
		ID:            runID,
		Suite: SuiteIdentity{
			ID:      suite.ID,
			Version: suite.Version,
		},
		TaskID:    task.ID,
		CreatedAt: now,
		UpdatedAt: now,
		Status:    StatusPending,
		Workspace: WorkspaceInfo{
			Directory:     WorkspaceDirName,
			SourceFixture: fixtureRel,
			ManifestFile:  ManifestFileName,
		},
		Execution: ExecutionConfig{
			TimeoutSeconds:     timeoutSeconds,
			TaskTimeoutSeconds: taskTimeoutSeconds,
			RunTimeoutSeconds:  0,
			RunStartedAt:       now.Format(time.RFC3339Nano),
			MaxOutputBytes:     opts.Config.Runner.MaxOutputBytes,
			ContinueOnFailure:  true,
		},
		Files: RunFiles{
			Definition: DefinitionFileName,
			Manifest:   ManifestFileName,
			Results:    ResultsFileName,
			Trace:      TraceFileName,
		},
	}
	if task.Agent != nil {
		r.Files.AgentResult = AgentResultFileName
	}

	tracer, err := OpenTraceWriter(filepath.Join(runDir, r.Files.Trace), opts.Now)
	if err != nil {
		return fail(err)
	}
	traceClosed := false
	closeTracer := func() error {
		if traceClosed {
			return nil
		}
		traceClosed = true
		return tracer.Close()
	}
	failWithTrace := func(cause error) (*Run, error) {
		closeErr := closeTracer()
		if closeErr != nil {
			cause = errors.Join(cause, closeErr)
		}
		return fail(cause)
	}

	if err := tracer.Append(TraceEvent{Event: EventRunCreated, Status: StatusPending}); err != nil {
		return failWithTrace(err)
	}
	if err := transitionTraced(&r, StatusPreparing, tracer, opts.Now); err != nil {
		return failWithTrace(err)
	}

	workspacePath := filepath.Join(runDir, r.Workspace.Directory)
	var manifest workspace.Manifest
	if fixtureRel == "" {
		manifest, err = workspace.PrepareEmpty(workspacePath)
	} else {
		manifest, err = workspace.Prepare(workspacePath, fixtureAbs, opts.Limits)
	}
	if err != nil {
		return failWithTrace(fmt.Errorf("cannot prepare workspace: %w", err))
	}
	if err := workspace.Verify(workspacePath, manifest); err != nil {
		return failWithTrace(fmt.Errorf("workspace verification after preparation failed: %w", err))
	}
	manifestData, err := workspace.MarshalManifest(manifest)
	if err != nil {
		return failWithTrace(err)
	}
	if err := writeFileAtomic(filepath.Join(runDir, r.Files.Manifest), manifestData, 0o644); err != nil {
		return failWithTrace(fmt.Errorf("cannot write manifest: %w", err))
	}

	if task.Agent != nil {
		submissionPath := filepath.Join(runDir, SubmissionDirName)
		var submissionManifest workspace.Manifest
		if fixtureRel == "" {
			submissionManifest, err = workspace.PrepareEmpty(submissionPath)
		} else {
			submissionManifest, err = workspace.Prepare(submissionPath, fixtureAbs, opts.Limits)
		}
		if err != nil {
			return failWithTrace(fmt.Errorf("cannot prepare submission workspace: %w", err))
		}
		if err := workspace.Verify(submissionPath, submissionManifest); err != nil {
			return failWithTrace(fmt.Errorf("submission verification after preparation failed: %w", err))
		}
		if submissionManifest.ContentHash != manifest.ContentHash ||
			submissionManifest.FileCount != manifest.FileCount || submissionManifest.TotalBytes != manifest.TotalBytes {
			return failWithTrace(fmt.Errorf("fixture changed while preparing workspace and submission copies"))
		}
		r.Submission = &SubmissionInfo{
			Directory:           SubmissionDirName,
			SourceFixture:       fixtureRel,
			FileCount:           submissionManifest.FileCount,
			TotalBytes:          submissionManifest.TotalBytes,
			InitialManifestHash: submissionManifest.ContentHash,
		}
	}

	definition := TaskDefinition{
		SchemaVersion: DefinitionSchemaVersion,
		SuiteID:       suite.ID,
		SuiteVersion:  suite.Version,
		Task:          *task,
	}
	definitionHash, err := WriteDefinition(runDir, definition)
	if err != nil {
		return failWithTrace(err)
	}

	r.FixtureManifestHash = manifest.ContentHash
	r.DefinitionHash = definitionHash
	r.Workspace.FileCount = manifest.FileCount
	r.Workspace.TotalBytes = manifest.TotalBytes

	if err := tracer.Append(TraceEvent{
		Event:      EventWorkspacePrepared,
		FileCount:  manifest.FileCount,
		TotalBytes: manifest.TotalBytes,
	}); err != nil {
		return failWithTrace(err)
	}
	if err := transitionTraced(&r, StatusReady, tracer, opts.Now); err != nil {
		return failWithTrace(err)
	}
	if err := closeTracer(); err != nil {
		return fail(err)
	}
	if err := SaveRun(runDir, r); err != nil {
		return fail(err)
	}
	return &r, nil
}

func suiteIssueSummary(report benchmark.Report) string {
	errorCount, _ := report.Counts()
	if errorCount == 0 {
		return "suite could not be loaded"
	}
	for _, f := range report.Findings {
		if f.Severity == findings.SeverityError {
			return fmt.Sprintf("%d error(s); first: %s: %s", errorCount, f.RuleID, f.Message)
		}
	}
	return fmt.Sprintf("%d error(s)", errorCount)
}

func resolveSuiteRoot(location string) (string, error) {
	abs, err := filepath.Abs(location)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	root := abs
	if !info.IsDir() {
		root = filepath.Dir(abs)
	}
	return filepath.EvalSymlinks(root)
}

func transitionTraced(r *Run, to Status, tracer *TraceWriter, now func() time.Time) error {
	from := r.Status
	if err := r.TransitionAt(to, now()); err != nil {
		return err
	}
	return tracer.Append(TraceEvent{
		Event:  EventLifecycleTransition,
		From:   from,
		To:     to,
		Status: to,
	})
}
