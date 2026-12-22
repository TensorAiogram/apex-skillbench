package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
	"github.com/apex-skillbench/apex-skillbench/internal/skills"
	"github.com/apex-skillbench/apex-skillbench/internal/workspace"
)

// MaxAgentResultBytes bounds agent-result.json reads.
const MaxAgentResultBytes = 4 << 20

// AgentRunOptions configures one explicit agent execution for a prepared run.
type AgentRunOptions struct {
	RunDir              string
	Adapter             agent.Adapter
	AllowAgentExecution bool
	Model               string
	Agent               string
	SkillPaths          []string
	Now                 func() time.Time
}

type skillMount struct {
	ID          string
	ContentHash string
	Source      string
}

// RunAgent executes a task's reproducible agent prompt once, under the run's
// exclusive lock, against submission/. It requires explicit authorization,
// persists running state before starting the adapter, mounts any supplied
// Skills into submission/.opencode/skills/<id>/, and writes a versioned
// agent-result.json. It never runs the benchmark checks or reruns an agent.
func RunAgent(ctx context.Context, opts AgentRunOptions) (*agent.Result, *Run, error) {
	if !opts.AllowAgentExecution {
		return nil, nil, fmt.Errorf("%w: pass --allow-agent-execution to authorize local AI agent execution (this is not a sandbox)", ErrAgentUnauthorized)
	}
	if opts.Adapter == nil || !validIdentifier(opts.Adapter.ID(), benchmark.MaxIDLength) {
		return nil, nil, fmt.Errorf("%w: a valid agent adapter is required", ErrRunInvalid)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	absRunDir, err := resolveRunDirectory(opts.RunDir)
	if err != nil {
		return nil, nil, err
	}

	lock, err := acquireRunLock(absRunDir)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = lock.Release() }()

	r, err := LoadRun(absRunDir)
	if err != nil {
		return nil, nil, err
	}
	if r.Status != StatusReady {
		return nil, nil, fmt.Errorf("%w: run status is %s, expected %s", ErrRunNotReady, r.Status, StatusReady)
	}
	if r.AgentState != nil {
		if r.AgentState.Status == AgentRunning {
			// The lock was acquired, so no active agent process remains. The
			// persisted running state is an interrupted execution.
			return nil, nil, fmt.Errorf("%w: agent execution was interrupted; use apex benchmark recover to close it out: %w", ErrAgentAlreadyRun, ErrAgentInterrupted)
		}
		return nil, nil, fmt.Errorf("%w: run already has an agent execution state (%s)", ErrAgentAlreadyRun, r.AgentState.Status)
	}
	definition, err := LoadDefinition(absRunDir, *r)
	if err != nil {
		return nil, nil, err
	}
	if definition.Task.Agent == nil {
		return nil, nil, fmt.Errorf("%w: task %q has no agent definition", ErrAgentTaskMissing, r.TaskID)
	}
	if r.Submission == nil || r.Submission.Directory != SubmissionDirName {
		return nil, nil, fmt.Errorf("%w: agent task has no submission workspace", ErrRunInvalid)
	}
	if r.Files.AgentResult != AgentResultFileName {
		return nil, nil, fmt.Errorf("%w: run has no canonical agent result file", ErrRunInvalid)
	}
	if _, err := os.Lstat(filepath.Join(absRunDir, r.Files.AgentResult)); err == nil {
		return nil, nil, fmt.Errorf("%w: %s already exists", ErrAgentAlreadyRun, r.Files.AgentResult)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("%w: cannot inspect agent result file: %v", ErrRunInvalid, err)
	}

	// The immutable fixture workspace must still match before anything runs.
	manifest, err := loadRunManifest(absRunDir, *r)
	if err != nil {
		return nil, nil, err
	}
	workspacePath := filepath.Join(absRunDir, WorkspaceDirName)
	if err := workspace.Verify(workspacePath, manifest); err != nil {
		return nil, nil, fmt.Errorf("%w: immutable fixture workspace verification failed: %v", ErrManifestMismatch, err)
	}
	submissionPath := filepath.Join(absRunDir, SubmissionDirName)
	if info, err := os.Lstat(submissionPath); err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil, fmt.Errorf("%w: submission must be a real directory", ErrRunInvalid)
	}
	// The submission must still be the exact initial fixture copy. It is
	// editable by the agent only after execution starts, and later edits are
	// not overwritten or reset by APEX.
	if err := workspace.Verify(submissionPath, manifest); err != nil {
		return nil, nil, fmt.Errorf("%w: submission workspace does not match the prepared fixture: %v", ErrManifestMismatch, err)
	}

	mounts, err := validateSkillMounts(submissionPath, opts.SkillPaths)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyMountedSkills(submissionPath, nil); err != nil {
		return nil, nil, fmt.Errorf("%w: submission contains an unapproved project discovery source: %v", ErrSuiteInvalid, err)
	}
	startedAt := opts.Now().UTC()
	r.Skills = nil
	r.Skill = nil
	r.AgentState = &AgentState{
		Status:     AgentRunning,
		Adapter:    opts.Adapter.ID(),
		StartedAt:  startedAt,
		ResultFile: AgentResultFileName,
	}

	tracer, err := OpenTraceWriter(filepath.Join(absRunDir, r.Files.Trace), opts.Now)
	if err != nil {
		return nil, nil, err
	}
	traceClosed := false
	closeTracer := func() error {
		if traceClosed {
			return nil
		}
		traceClosed = true
		return tracer.Close()
	}
	if err := SaveRun(absRunDir, *r); err != nil {
		_ = closeTracer()
		return nil, nil, err
	}
	// mountedRefs grows only after a Skill copy succeeds, so failures before or
	// during mounting do not claim that every requested Skill became available.
	mountedRefs := make([]agent.SkillRef, 0, len(mounts))
	failBeforeRun := func(code, message string) (*agent.Result, *Run, error) {
		now := opts.Now().UTC()
		res := agent.Result{
			SchemaVersion:  agent.SchemaVersion,
			Adapter:        agent.Identity{ID: opts.Adapter.ID(), Version: "unavailable"},
			Capabilities:   opts.Adapter.Capabilities(),
			Status:         agent.StatusFailed,
			RequestedModel: opts.Model,
			StartedAt:      startedAt,
			CompletedAt:    now,
			Error:          &agent.ErrorInfo{Code: code, Message: agent.SanitizeErrorMessage(message)},
			Skills:         skillAvailability(mountedRefs),
		}
		return persistAgentOutcome(absRunDir, r, tracer, closeTracer, opts.Now, res)
	}

	if err := tracer.Append(TraceEvent{Event: EventAgentStarted, Status: StatusReady, Adapter: opts.Adapter.ID(), AgentStatus: AgentRunning}); err != nil {
		// Persist a terminal failure result so the run cannot remain stuck in
		// the running state because tracing failed.
		return failBeforeRun("trace_error", "cannot append agent start event: "+err.Error())
	}

	for _, m := range mounts {
		if err := mountSkill(submissionPath, m); err != nil {
			return failBeforeRun("skill_mount_failed", err.Error())
		}
		ref := agent.SkillRef{ID: m.ID, ContentHash: m.ContentHash}
		mountedRefs = append(mountedRefs, ref)
		setMountedSkills(r, mountedRefs)
		if err := SaveRun(absRunDir, *r); err != nil {
			return failBeforeRun("run_metadata_error", "cannot persist mounted Skill state: "+err.Error())
		}
	}
	if err := verifyMountedSkills(submissionPath, mountedSkillIdentities(mountedRefs)); err != nil {
		return failBeforeRun("skill_integrity_error", err.Error())
	}
	skillRefs := append([]agent.SkillRef(nil), mountedRefs...)

	req := agent.Request{
		Prompt:         definition.Task.Agent.Prompt,
		WorkingDir:     submissionPath,
		Model:          opts.Model,
		Agent:          opts.Agent,
		Skills:         skillRefs,
		MaxOutputBytes: r.Execution.MaxOutputBytes,
	}
	if err := verifyMountedSkills(submissionPath, mountedSkillIdentities(mountedRefs)); err != nil {
		return failBeforeRun("skill_integrity_error", err.Error())
	}
	taskSeconds := r.Execution.TimeoutSeconds
	if r.Execution.TaskTimeoutSeconds > 0 {
		taskSeconds = r.Execution.TaskTimeoutSeconds
	}
	effectiveSeconds := taskSeconds
	if r.Execution.RunTimeoutSeconds > 0 {
		if started, err := time.Parse(time.RFC3339Nano, r.Execution.RunStartedAt); err == nil {
			now := opts.Now().UTC()
			remaining := time.Duration(r.Execution.RunTimeoutSeconds)*time.Second - now.Sub(started)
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
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(effectiveSeconds)*time.Second)
	res, adapterErr := opts.Adapter.Run(runCtx, req)
	cancel()
	workspaceErr := workspace.Verify(workspacePath, manifest)
	if err := verifyMountedSkills(submissionPath, mountedSkillIdentities(mountedRefs)); err != nil {
		return failBeforeRun("skill_integrity_error", err.Error())
	}
	if workspaceErr != nil {
		return failBeforeRun("fixture_integrity_error", "immutable fixture workspace changed during agent execution: "+workspaceErr.Error())
	}
	if adapterErr != nil {
		return failBeforeRun("adapter_error", adapterErr.Error())
	}
	res, normErr := normalizeAgentResult(res, opts.Adapter, opts.Model, startedAt, opts.Now, skillRefs)
	if normErr != nil {
		return failBeforeRun("invalid_adapter_result", normErr.Error())
	}
	if err := agent.ValidateResult(res); err != nil {
		return failBeforeRun("invalid_adapter_result", err.Error())
	}
	return persistAgentOutcome(absRunDir, r, tracer, closeTracer, opts.Now, res)
}

func normalizeAgentResult(res agent.Result, adapter agent.Adapter, model string, startedAt time.Time, now func() time.Time, skillRefs []agent.SkillRef) (agent.Result, error) {
	if res.SchemaVersion == 0 {
		res.SchemaVersion = agent.SchemaVersion
	}
	if res.Adapter.ID == "" {
		res.Adapter.ID = adapter.ID()
	} else if res.Adapter.ID != adapter.ID() {
		return agent.Result{}, fmt.Errorf("adapter identity %q does not match requested adapter %q", res.Adapter.ID, adapter.ID())
	}
	if res.Adapter.Version == "" {
		res.Adapter.Version = "unavailable"
	}
	if res.Capabilities == (agent.Capabilities{}) {
		res.Capabilities = adapter.Capabilities()
	}
	if res.RequestedModel == "" {
		res.RequestedModel = model
	}
	if res.StartedAt.IsZero() {
		res.StartedAt = startedAt
	}
	if res.CompletedAt.IsZero() {
		res.CompletedAt = now().UTC()
	}
	// Supply and availability come from the validated mount. Discovery and
	// invocation remain adapter evidence and are never inferred from mounting.
	expected := make(map[string]string, len(skillRefs))
	for _, ref := range skillRefs {
		expected[ref.ID] = ref.ContentHash
	}
	reported := make(map[string]agent.SkillResult, len(res.Skills))
	for _, s := range res.Skills {
		hash, ok := expected[s.ID]
		if !ok {
			return agent.Result{}, fmt.Errorf("adapter reported unknown skill %q", s.ID)
		}
		if s.ContentHash != "" && s.ContentHash != hash {
			return agent.Result{}, fmt.Errorf("adapter reported a different content hash for skill %q", s.ID)
		}
		s.ContentHash = hash
		s.Supplied = true
		s.Available = true
		if s.Invocation != agent.InvocationInvoked && s.Invocation != agent.InvocationUnknown {
			return agent.Result{}, fmt.Errorf("adapter reported invalid invocation state for skill %q", s.ID)
		}
		if _, dup := reported[s.ID]; dup {
			return agent.Result{}, fmt.Errorf("adapter reported duplicate skill %q", s.ID)
		}
		reported[s.ID] = s
	}
	if len(skillRefs) > 0 {
		normalized := make([]agent.SkillResult, 0, len(skillRefs))
		for _, ref := range skillRefs {
			s, ok := reported[ref.ID]
			if !ok {
				s = agent.SkillResult{ID: ref.ID, ContentHash: ref.ContentHash, Supplied: true, Available: true, Invocation: agent.InvocationUnknown}
			}
			normalized = append(normalized, s)
		}
		res.Skills = normalized
	} else {
		res.Skills = nil
	}
	res.FinalResponse = agent.RedactSecrets(res.FinalResponse)
	if len(res.FinalResponse) > agent.MaxFinalResponseBytes {
		res.FinalResponse = res.FinalResponse[:agent.MaxFinalResponseBytes]
		res.FinalResponseTruncated = true
	}
	if res.Error != nil {
		res.Error.Message = agent.SanitizeErrorMessage(res.Error.Message)
		if res.Error.Message == "" {
			res.Error.Message = "agent adapter reported an error"
		}
	}
	if err := agent.ValidateResult(res); err != nil {
		return agent.Result{}, err
	}
	return res, nil
}

func skillAvailability(refs []agent.SkillRef) []agent.SkillResult {
	if len(refs) == 0 {
		return nil
	}
	out := make([]agent.SkillResult, 0, len(refs))
	for _, ref := range refs {
		out = append(out, agent.SkillResult{
			ID:          ref.ID,
			ContentHash: ref.ContentHash,
			Supplied:    true,
			Available:   true,
			Invocation:  agent.InvocationUnknown,
		})
	}
	return out
}

func persistAgentOutcome(runDir string, r *Run, tracer *TraceWriter, closeTracer func() error, now func() time.Time, res agent.Result) (*agent.Result, *Run, error) {
	if err := agent.ValidateResult(res); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrRunInvalid, err)
	}
	data, err := marshalJSON(res)
	if err != nil {
		_ = closeTracer()
		return nil, nil, fmt.Errorf("cannot encode agent result: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(runDir, AgentResultFileName), data, 0o644); err != nil {
		_ = closeTracer()
		return nil, nil, fmt.Errorf("cannot write agent result: %w", err)
	}
	digest := sha256.Sum256(data)
	r.AgentState.ResultHash = hex.EncodeToString(digest[:])

	status := agentStatusFromResult(res.Status)
	completed := res.CompletedAt.UTC()
	r.AgentState.Status = status
	r.AgentState.AdapterVersion = res.Adapter.Version
	r.AgentState.CompletedAt = &completed
	if res.Error != nil {
		r.AgentState.Error = &RunError{Code: res.Error.Code, Message: res.Error.Message}
	} else {
		r.AgentState.Error = nil
	}
	resultSkills := make([]agent.SkillRef, 0, len(res.Skills))
	for _, s := range res.Skills {
		resultSkills = append(resultSkills, agent.SkillRef{ID: s.ID, ContentHash: s.ContentHash})
	}
	setMountedSkills(r, resultSkills)
	r.UpdatedAt = now().UTC()

	duration := res.CompletedAt.Sub(res.StartedAt).Milliseconds()
	if duration < 0 {
		duration = 0
	}
	var traceErr error
	if err := tracer.Append(TraceEvent{
		Event:          EventAgentFinished,
		Status:         StatusReady,
		Adapter:        res.Adapter.ID,
		AgentStatus:    status,
		AgentErrorCode: errorCodeOf(res.Error),
		DurationMS:     &duration,
		ExitCode:       res.ExitCode,
	}); err != nil {
		traceErr = err
	}
	// Persist the terminal agent state even if appending the trace event
	// failed, so the completed/failed outcome cannot be mistaken for a still
	// running or interrupted execution.
	if err := SaveRun(runDir, *r); err != nil {
		_ = closeTracer()
		return nil, nil, err
	}
	if err := closeTracer(); err != nil && traceErr == nil {
		traceErr = err
	}
	if traceErr != nil {
		return &res, r, traceErr
	}
	return &res, r, nil
}

func errorCodeOf(e *agent.ErrorInfo) string {
	if e == nil {
		return ""
	}
	return e.Code
}

func agentStatusFromResult(status string) AgentStatus {
	switch status {
	case agent.StatusCompleted:
		return AgentCompleted
	case agent.StatusTimedOut:
		return AgentTimedOut
	case agent.StatusCancelled:
		return AgentCancelled
	default:
		return AgentFailed
	}
}

func validateSkillMounts(submissionPath string, paths []string) ([]skillMount, error) {
	seen := make(map[string]bool)
	out := make([]skillMount, 0, len(paths))
	absSubmission, err := filepath.Abs(submissionPath)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve submission path: %w", err)
	}
	absSubmission, err = filepath.EvalSymlinks(absSubmission)
	if err != nil {
		return nil, fmt.Errorf("cannot canonicalize submission path: %w", err)
	}
	for _, raw := range paths {
		if raw == "" {
			return nil, fmt.Errorf("%w: skill path must not be empty", ErrSuiteInvalid)
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: cannot resolve skill path %q: %v", ErrSuiteInvalid, raw, err)
		}
		info, err := os.Lstat(abs)
		if err != nil {
			return nil, fmt.Errorf("%w: skill path %q cannot be accessed: %v", ErrSuiteInvalid, raw, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("%w: skill path %q must be a real directory, not a symlink or special file", ErrSuiteInvalid, raw)
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, fmt.Errorf("%w: cannot canonicalize skill path %q: %v", ErrSuiteInvalid, raw, err)
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			return nil, fmt.Errorf("%w: cannot canonicalize skill path %q: %v", ErrSuiteInvalid, raw, err)
		}
		if withinPath(absSubmission, resolved) {
			return nil, fmt.Errorf("%w: skill source %q resolves inside the submission workspace", ErrSuiteInvalid, raw)
		}
		info, err = os.Lstat(resolved)
		if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("%w: resolved skill path %q is not a real directory", ErrSuiteInvalid, raw)
		}
		report := skills.Inspect(resolved)
		if report.Status == skills.StatusInvalid || report.Skill == nil {
			return nil, fmt.Errorf("%w: skill %q is invalid: %s", ErrSuiteInvalid, raw, skillIssueSummary(report))
		}
		if report.Skill.Directory.Symlinks > 0 {
			return nil, fmt.Errorf("%w: skill %q contains symbolic links, which are not allowed when mounting", ErrSuiteInvalid, raw)
		}
		id := report.Skill.Name
		if !validIdentifier(id, benchmark.MaxIDLength) || !isDigest(report.Skill.ContentHash) {
			return nil, fmt.Errorf("%w: skill %q has an invalid id or content hash", ErrSuiteInvalid, raw)
		}
		if seen[id] {
			return nil, fmt.Errorf("%w: duplicate skill id %q", ErrSuiteInvalid, id)
		}
		seen[id] = true
		if err := checkSkillDestination(submissionPath, id); err != nil {
			return nil, err
		}
		out = append(out, skillMount{ID: id, ContentHash: report.Skill.ContentHash, Source: resolved})
	}
	return out, nil
}

func setMountedSkills(r *Run, refs []agent.SkillRef) {
	identities := mountedSkillIdentities(refs)
	r.Skills = append([]SkillIdentity(nil), identities...)
	r.Skill = nil
	if len(identities) == 1 {
		s := identities[0]
		r.Skill = &s
	}
	if r.AgentState != nil {
		r.AgentState.Skills = append([]SkillIdentity(nil), identities...)
	}
}

func mountedSkillIdentities(refs []agent.SkillRef) []SkillIdentity {
	if len(refs) == 0 {
		return nil
	}
	out := make([]SkillIdentity, 0, len(refs))
	for _, ref := range refs {
		out = append(out, SkillIdentity{ID: ref.ID, ContentHash: ref.ContentHash})
	}
	return out
}

func verifyMountedSkills(submissionPath string, expected []SkillIdentity) error {
	if err := agent.VerifyNoProjectInstructions(submissionPath); err != nil {
		return err
	}
	for _, name := range []string{".opencode", ".agents", ".claude"} {
		path := filepath.Join(submissionPath, name)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect Skill discovery root %q: %w", name, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("Skill discovery root %q is not a real directory", name)
		}
	}
	for _, rel := range []string{
		filepath.Join(".opencode", "skill"),
		filepath.Join(".opencode", "plugins"), filepath.Join(".opencode", "instructions"),
		filepath.Join(".opencode", "agents"), filepath.Join(".opencode", "tools"), filepath.Join(".opencode", "commands"),
		filepath.Join(".opencode", "opencode.json"), filepath.Join(".opencode", "opencode.jsonc"),
		filepath.Join(".agents", "skills"), filepath.Join(".claude", "skills"),
	} {
		if _, err := os.Lstat(filepath.Join(submissionPath, rel)); err == nil {
			return fmt.Errorf("unapproved project discovery source %q appeared in submission", rel)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot inspect project discovery source %q: %w", rel, err)
		}
	}
	root := filepath.Join(submissionPath, ".opencode", "skills")
	info, err := os.Lstat(root)
	if errors.Is(err, fs.ErrNotExist) {
		if len(expected) != 0 {
			return fmt.Errorf("mounted Skill directory is missing")
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot inspect mounted Skill directory: %w", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("mounted Skill root is not a real directory")
	}
	wanted := make(map[string]string, len(expected))
	for _, item := range expected {
		wanted[item.ID] = item.ContentHash
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("cannot enumerate mounted Skills: %w", err)
	}
	if len(entries) != len(wanted) {
		return fmt.Errorf("mounted Skill set changed: found %d entries, expected %d", len(entries), len(wanted))
	}
	for _, entry := range entries {
		wantHash, ok := wanted[entry.Name()]
		if !ok || !entry.IsDir() {
			return fmt.Errorf("unlisted or invalid mounted Skill %q", entry.Name())
		}
		path := filepath.Join(root, entry.Name())
		fileInfo, statErr := os.Lstat(path)
		if statErr != nil || fileInfo.Mode()&fs.ModeSymlink != 0 || !fileInfo.IsDir() {
			return fmt.Errorf("mounted Skill %q is not a real directory", entry.Name())
		}
		report := skills.Inspect(path)
		if report.Status == skills.StatusInvalid || report.Skill == nil || report.Skill.ContentHash != wantHash {
			return fmt.Errorf("mounted Skill %q failed content hash verification", entry.Name())
		}
	}
	return nil
}

func skillIssueSummary(report skills.Report) string {
	errorCount, _ := report.Counts()
	for _, f := range report.Findings {
		if f.Severity == skills.SeverityError {
			return fmt.Sprintf("%d error(s); first: %s: %s", errorCount, f.RuleID, f.Message)
		}
	}
	return fmt.Sprintf("%d error(s)", errorCount)
}

func checkSkillDestination(submissionPath, id string) error {
	cur := submissionPath
	for _, part := range []string{".opencode", "skills"} {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot inspect skill destination: %w", err)
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%w: skill destination component %q is not a real directory", ErrSuiteInvalid, part)
		}
	}
	target := filepath.Join(cur, id)
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("%w: skill destination for %q already exists; conflicting skill id", ErrSuiteInvalid, id)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot inspect skill destination: %w", err)
	}
	return nil
}

func mountSkill(submissionPath string, m skillMount) error {
	cur := submissionPath
	for _, part := range []string{".opencode", "skills"} {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return fmt.Errorf("cannot create skill directory: %w", err)
			}
		case err != nil:
			return fmt.Errorf("cannot inspect skill directory: %w", err)
		case info.Mode()&fs.ModeSymlink != 0 || !info.IsDir():
			return fmt.Errorf("skill destination component %q is not a real directory", part)
		}
	}
	dest := filepath.Join(cur, m.ID)
	limits := workspace.Limits{
		MaxFiles:      skills.MaxFiles,
		MaxFileBytes:  skills.MaxFileBytes,
		MaxTotalBytes: 64 << 20,
		MaxDepth:      skills.MaxDepth,
	}
	if _, err := workspace.Prepare(dest, m.Source, limits); err != nil {
		return fmt.Errorf("cannot copy skill %q: %w", m.ID, err)
	}
	report := skills.Inspect(dest)
	if report.Status == skills.StatusInvalid || report.Skill == nil || report.Skill.ContentHash != m.ContentHash {
		return fmt.Errorf("copied skill %q failed validation or content hash verification", m.ID)
	}
	return nil
}

func withinPath(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func sameAgentErrors(runErr *RunError, resultErr *agent.ErrorInfo) bool {
	if runErr == nil || resultErr == nil {
		return runErr == nil && resultErr == nil
	}
	return runErr.Code == resultErr.Code && runErr.Message == resultErr.Message
}

// LoadAgentResult reads and validates agent-result.json for run r.
func LoadAgentResult(runDir string, r Run) (agent.Result, error) {
	if r.Files.AgentResult != AgentResultFileName || r.AgentState == nil || r.AgentState.ResultFile != AgentResultFileName {
		return agent.Result{}, fmt.Errorf("%w: run has no canonical agent result state", ErrRunInvalid)
	}
	path := filepath.Join(runDir, r.Files.AgentResult)
	data, err := readRegularFileBounded(path, MaxAgentResultBytes)
	if err != nil {
		return agent.Result{}, fmt.Errorf("%w: cannot read agent result: %v", ErrRunInvalid, err)
	}
	digest := sha256.Sum256(data)
	if r.AgentState.ResultHash == "" || hex.EncodeToString(digest[:]) != r.AgentState.ResultHash {
		return agent.Result{}, fmt.Errorf("%w: agent result content hash does not match run metadata", ErrRunInvalid)
	}
	var res agent.Result
	if err := decodeStrictJSON(data, &res); err != nil {
		return agent.Result{}, fmt.Errorf("%w: cannot decode agent result: %v", ErrRunInvalid, err)
	}
	if err := agent.ValidateResult(res); err != nil {
		return agent.Result{}, fmt.Errorf("%w: %v", ErrRunInvalid, err)
	}
	if res.Adapter.ID != r.AgentState.Adapter {
		return agent.Result{}, fmt.Errorf("%w: agent result adapter ID does not match run state", ErrRunInvalid)
	}
	if r.AgentState.AdapterVersion != "" && res.Adapter.Version != r.AgentState.AdapterVersion {
		return agent.Result{}, fmt.Errorf("%w: agent result adapter version does not match run state", ErrRunInvalid)
	}
	if agentStatusFromResult(res.Status) != r.AgentState.Status {
		return agent.Result{}, fmt.Errorf("%w: agent result status does not match run state", ErrRunInvalid)
	}
	if r.AgentState.CompletedAt == nil || !r.AgentState.CompletedAt.Equal(res.CompletedAt) {
		return agent.Result{}, fmt.Errorf("%w: agent result completion time does not match run state", ErrRunInvalid)
	}
	if !sameAgentErrors(r.AgentState.Error, res.Error) {
		return agent.Result{}, fmt.Errorf("%w: agent result error does not match run state", ErrRunInvalid)
	}
	if !sameSkillIdentities(r.Skills, r.AgentState.Skills) || len(res.Skills) != len(r.AgentState.Skills) {
		return agent.Result{}, fmt.Errorf("%w: persisted Skill identities do not match agent result", ErrRunInvalid)
	}
	for i, identity := range r.AgentState.Skills {
		resultSkill := res.Skills[i]
		if resultSkill.ID != identity.ID || resultSkill.ContentHash != identity.ContentHash || !resultSkill.Supplied || !resultSkill.Available {
			return agent.Result{}, fmt.Errorf("%w: agent result Skill identity does not match run state", ErrRunInvalid)
		}
	}
	return res, nil
}
