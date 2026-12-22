package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/skills"
)

func agentTaskSuite(t *testing.T, timeoutSeconds int, includeCommand bool) string {
	t.Helper()
	checks := `        - name: starter fixed
          type: file_contains
          path: starter.py
          text: fixed
`
	if includeCommand {
		argv := helperArgv(t, "write", "checked.txt", "ok")
		checks += fmt.Sprintf(`        - name: command check
          type: command
          argv:
%s        - name: checked exists
          type: file_exists
          path: checked.txt
`, yamlArgv(t, argv))
	}
	suite := writeSuite(t, fmt.Sprintf(`  - id: agent-task
    name: Agent task
    category: bug_fix
    timeout_seconds: %d
    input:
      instructions: Fix starter.py.
    workspace:
      fixture: fixtures/agent-task
    agent:
      prompt: |
        Fix starter.py so it contains the word fixed.
        Do not touch anything outside the submission.
    expected:
      outcomes:
        - starter.py contains fixed
    evaluation:
      checks:
%s`, timeoutSeconds, checks))
	writeTestFile(t, suite, "fixtures/agent-task/starter.py", "broken\n")
	return suite
}

type fakeAgentAdapter struct {
	id      string
	version string
	calls   int
	run     func(context.Context, agent.Request) (agent.Result, error)
}

func newFakeAgentAdapter(run func(context.Context, agent.Request) (agent.Result, error)) *fakeAgentAdapter {
	return &fakeAgentAdapter{
		id:      "fake-agent",
		version: "1.0.0",
		run:     run,
	}
}

func (f *fakeAgentAdapter) ID() string {
	if f.id == "" {
		return "fake-agent"
	}
	return f.id
}

func (f *fakeAgentAdapter) Capabilities() agent.Capabilities {
	return agent.Capabilities{
		PromptExecution:  true,
		WorkingDirectory: true,
		Timeout:          true,
		Cancellation:     true,
		BoundedOutput:    true,
		SkillMounting:    true,
	}
}

func (f *fakeAgentAdapter) Run(ctx context.Context, req agent.Request) (agent.Result, error) {
	f.calls++
	if f.run == nil {
		return fakeCompletedResult(f.ID(), f.version, req, "done"), nil
	}
	return f.run(ctx, req)
}

func fakeCompletedResult(adapterID, version string, req agent.Request, final string) agent.Result {
	return agent.Result{
		SchemaVersion:  agent.SchemaVersion,
		Adapter:        agent.Identity{ID: adapterID, Version: version},
		Status:         agent.StatusCompleted,
		RequestedModel: req.Model,
		FinalResponse:  final,
	}
}

func fakeFailedResult(adapterID, version, status, code, message string) agent.Result {
	return agent.Result{
		SchemaVersion: agent.SchemaVersion,
		Adapter:       agent.Identity{ID: adapterID, Version: version},
		Status:        status,
		Error:         &agent.ErrorInfo{Code: code, Message: message},
	}
}

func fixedWriteStarter(req agent.Request) (agent.Result, error) {
	if err := os.WriteFile(filepath.Join(req.WorkingDir, "starter.py"), []byte("fixed\n"), 0o644); err != nil {
		return agent.Result{}, err
	}
	return fakeCompletedResult("fake-agent", "1.0.0", req, "fixed starter"), nil
}

func makeTestSkill(t *testing.T, parent, id string) string {
	t.Helper()
	dir := filepath.Join(parent, id)
	writeTestFile(t, dir, "SKILL.md", "---\nname: "+id+"\ndescription: Test skill for agent mounting.\n---\n\nUse this skill.\n")
	writeTestFile(t, dir, "references/guide.md", "reference guide\n")
	writeTestFile(t, dir, "scripts/run.sh", "#!/bin/sh\necho should-not-run\n")
	writeTestFile(t, dir, "assets/data.txt", "asset data\n")
	return dir
}

func agentRunOptions(runDir string, adapter agent.Adapter) AgentRunOptions {
	return AgentRunOptions{
		RunDir:              runDir,
		Adapter:             adapter,
		AllowAgentExecution: true,
	}
}

func TestPrepareAgentTaskCreatesFixtureAndSubmission(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	fixturePath := filepath.Join(suite, "fixtures", "agent-task")
	fixtureBefore := snapshotDir(t, fixturePath)
	r, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	if r.Submission == nil {
		t.Fatal("agent task run has no submission info")
	}
	if r.Submission.Directory != SubmissionDirName || r.Submission.SourceFixture != "fixtures/agent-task" {
		t.Fatalf("submission info = %+v", r.Submission)
	}
	if r.Files.AgentResult != AgentResultFileName {
		t.Fatalf("agent result file field = %q", r.Files.AgentResult)
	}
	manifest, err := loadRunManifest(runDir, *r)
	if err != nil {
		t.Fatal(err)
	}
	if r.Submission.InitialManifestHash != manifest.ContentHash {
		t.Fatalf("submission hash = %q, manifest = %q", r.Submission.InitialManifestHash, manifest.ContentHash)
	}
	if r.Submission.FileCount != manifest.FileCount || r.Submission.TotalBytes != manifest.TotalBytes {
		t.Fatalf("submission totals = %+v, manifest = %+v", r.Submission, manifest)
	}
	workspaceSnap := snapshotDir(t, filepath.Join(runDir, WorkspaceDirName))
	submissionSnap := snapshotDir(t, filepath.Join(runDir, SubmissionDirName))
	if !equalStringMaps(workspaceSnap, fixtureBefore) {
		t.Fatalf("workspace differs from fixture:\nworkspace=%v\nfixture=%v", workspaceSnap, fixtureBefore)
	}
	if !equalStringMaps(submissionSnap, fixtureBefore) {
		t.Fatalf("submission differs from fixture:\nsubmission=%v\nfixture=%v", submissionSnap, fixtureBefore)
	}
	if fixtureAfter := snapshotDir(t, fixturePath); !equalStringMaps(fixtureBefore, fixtureAfter) {
		t.Fatalf("source fixture changed during prepare: before=%v after=%v", fixtureBefore, fixtureAfter)
	}
}

func TestCommandOnlyPrepareAndAgentRefusal(t *testing.T) {
	suite := commandTaskSuite(t, 10)
	r, runDir := prepareTestRun(t, suite, "command-task", PrepareOptions{})
	if r.Submission != nil || r.Files.AgentResult != "" || r.AgentState != nil {
		t.Fatalf("command-only run gained agent fields: %+v", r)
	}
	adapter := newFakeAgentAdapter(nil)
	res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if !errors.Is(err, ErrAgentTaskMissing) {
		t.Fatalf("RunAgent on command-only task = %v, want ErrAgentTaskMissing", err)
	}
	if res != nil || run != nil || adapter.calls != 0 {
		t.Fatalf("refused RunAgent returned res=%v run=%v calls=%d", res, run, adapter.calls)
	}
	if _, err := os.Stat(filepath.Join(runDir, AgentResultFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused RunAgent wrote agent result: %v", err)
	}
	// Existing command-only evaluation still requires explicit authorization.
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrCommandsUnauthorized) {
		t.Fatalf("command-only evaluate without authorization = %v", err)
	}
}

func TestRunAgentRequiresExplicitAuthorization(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(nil)
	res, run, err := RunAgent(context.Background(), AgentRunOptions{RunDir: runDir, Adapter: adapter})
	if !errors.Is(err, ErrAgentUnauthorized) {
		t.Fatalf("RunAgent without authorization = %v, want ErrAgentUnauthorized", err)
	}
	if res != nil || run != nil || adapter.calls != 0 {
		t.Fatalf("unauthorized RunAgent returned res=%v run=%v calls=%d", res, run, adapter.calls)
	}
	loaded, err := LoadRun(runDir)
	if err != nil || loaded.AgentState != nil {
		t.Fatalf("run changed: %+v (%v)", loaded, err)
	}
	if _, err := os.Stat(filepath.Join(runDir, AgentResultFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized RunAgent wrote result: %v", err)
	}
}

func TestRunAgentRejectsInvalidSkillMounts(t *testing.T) {
	base := t.TempDir()
	good := makeTestSkill(t, base, "good-skill")
	duplicateRoot := filepath.Join(t.TempDir(), "other")
	duplicate := makeTestSkill(t, duplicateRoot, "good-skill")
	invalidDir := filepath.Join(t.TempDir(), "invalid-skill")
	writeTestFile(t, invalidDir, "SKILL.md", "no frontmatter\n")

	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})

	cases := []struct {
		name   string
		skills []string
	}{
		{"missing skill", []string{filepath.Join(t.TempDir(), "absent")}},
		{"invalid skill", []string{invalidDir}},
		{"duplicate ids", []string{good, duplicate}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adapter := newFakeAgentAdapter(nil)
			_, _, err := RunAgent(context.Background(), AgentRunOptions{
				RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: tc.skills,
			})
			if !errors.Is(err, ErrSuiteInvalid) {
				t.Fatalf("RunAgent error = %v, want ErrSuiteInvalid", err)
			}
			if adapter.calls != 0 {
				t.Fatalf("adapter ran despite invalid skill: calls=%d", adapter.calls)
			}
			loaded, _ := LoadRun(runDir)
			if loaded.AgentState != nil {
				t.Fatalf("invalid skill persisted agent state: %+v", loaded.AgentState)
			}
		})
	}

	t.Run("symlink skill root", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation is not reliable on Windows")
		}
		link := filepath.Join(t.TempDir(), "linked-skill")
		if err := os.Symlink(good, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		adapter := newFakeAgentAdapter(nil)
		_, _, err := RunAgent(context.Background(), AgentRunOptions{
			RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{link},
		})
		if !errors.Is(err, ErrSuiteInvalid) {
			t.Fatalf("RunAgent symlink skill = %v, want ErrSuiteInvalid", err)
		}
		if adapter.calls != 0 {
			t.Fatalf("adapter ran despite symlink skill")
		}
	})

	t.Run("symlink inside skill", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation is not reliable on Windows")
		}
		dir := makeTestSkill(t, t.TempDir(), "linked-inside")
		if err := os.Symlink("guide.md", filepath.Join(dir, "references", "link.md")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		adapter := newFakeAgentAdapter(nil)
		_, _, err := RunAgent(context.Background(), AgentRunOptions{
			RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{dir},
		})
		if !errors.Is(err, ErrSuiteInvalid) || !strings.Contains(err.Error(), "symbolic links") {
			t.Fatalf("RunAgent skill with internal symlink = %v", err)
		}
		if adapter.calls != 0 {
			t.Fatalf("adapter ran despite internal symlink")
		}
	})

	t.Run("skill source inside submission", func(t *testing.T) {
		insideSuite := writeSuite(t, `  - id: inside-task
    name: Inside task
    category: bug_fix
    timeout_seconds: 30
    input:
      instructions: Fix starter.py.
    workspace:
      fixture: fixtures/inside-task
    agent:
      prompt: Fix starter.py.
    expected:
      outcomes:
        - fixed
    evaluation:
      checks:
        - name: fixed
          type: file_contains
          path: starter.py
          text: fixed
`)
		writeTestFile(t, insideSuite, "fixtures/inside-task/starter.py", "broken\n")
		writeTestFile(t, insideSuite, "fixtures/inside-task/nested-skill/SKILL.md", "---\nname: nested-skill\ndescription: Nested.\n---\nbody\n")
		_, insideRunDir := prepareTestRun(t, insideSuite, "inside-task", PrepareOptions{})
		adapter := newFakeAgentAdapter(nil)
		_, _, err := RunAgent(context.Background(), AgentRunOptions{
			RunDir: insideRunDir, Adapter: adapter, AllowAgentExecution: true,
			SkillPaths: []string{filepath.Join(insideRunDir, SubmissionDirName, "nested-skill")},
		})
		if !errors.Is(err, ErrSuiteInvalid) || !strings.Contains(err.Error(), "inside the submission") {
			t.Fatalf("RunAgent skill inside submission = %v", err)
		}
		if adapter.calls != 0 {
			t.Fatalf("adapter ran despite skill inside submission")
		}
	})

	t.Run("conflicting destination in fixture", func(t *testing.T) {
		conflictSuite := writeSuite(t, `  - id: conflict-task
    name: Conflict task
    category: bug_fix
    timeout_seconds: 30
    input:
      instructions: Fix starter.py.
    workspace:
      fixture: fixtures/conflict-task
    agent:
      prompt: Fix starter.py.
    expected:
      outcomes:
        - fixed
    evaluation:
      checks:
        - name: fixed
          type: file_contains
          path: starter.py
          text: fixed
`)
		writeTestFile(t, conflictSuite, "fixtures/conflict-task/starter.py", "broken\n")
		writeTestFile(t, conflictSuite, "fixtures/conflict-task/.opencode/skills/conflict-skill/SKILL.md",
			"---\nname: conflict-skill\ndescription: Existing skill.\n---\nbody\n")
		_, conflictRunDir := prepareTestRun(t, conflictSuite, "conflict-task", PrepareOptions{})
		source := makeTestSkill(t, t.TempDir(), "conflict-skill")
		adapter := newFakeAgentAdapter(nil)
		_, _, err := RunAgent(context.Background(), AgentRunOptions{
			RunDir: conflictRunDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{source},
		})
		if !errors.Is(err, ErrSuiteInvalid) || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("RunAgent conflicting skill destination = %v", err)
		}
		if adapter.calls != 0 {
			t.Fatalf("adapter ran despite conflicting skill destination")
		}
	})
}

func TestValidateSkillMountsResolvesSymlinkedAncestorsForContainment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation is not reliable on Windows")
	}
	submission := t.TempDir()
	inside := makeTestSkill(t, submission, "inside-skill")
	outside := t.TempDir()
	alias := filepath.Join(outside, "alias")
	if err := os.Symlink(submission, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	indirect := filepath.Join(alias, "inside-skill")
	if _, err := validateSkillMounts(submission, []string{indirect}); !errors.Is(err, ErrSuiteInvalid) {
		t.Fatalf("symlinked ancestor bypassed submission containment: %v", err)
	}
	if _, err := os.Stat(inside); err != nil {
		t.Fatal(err)
	}
}

func TestRunAgentMountsSkillPersistsHashAndInvocation(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	source := makeTestSkill(t, t.TempDir(), "helper-skill")
	report := skills.Inspect(source)
	if report.Skill == nil || report.Skill.ContentHash == "" {
		t.Fatalf("test skill invalid: %+v", report)
	}
	wantHash := report.Skill.ContentHash
	var gotPrompt, gotModel, gotAgent, gotDir string
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		gotPrompt = req.Prompt
		gotModel = req.Model
		gotAgent = req.Agent
		gotDir = req.WorkingDir
		res, err := fixedWriteStarter(req)
		if err != nil {
			return res, err
		}
		discovered := true
		res.Skills = []agent.SkillResult{{
			ID:          "helper-skill",
			ContentHash: wantHash,
			Discovered:  &discovered,
			Invocation:  agent.InvocationInvoked,
		}}
		return res, nil
	})
	res, run, err := RunAgent(context.Background(), AgentRunOptions{
		RunDir:              runDir,
		Adapter:             adapter,
		AllowAgentExecution: true,
		Model:               "fake/model",
		Agent:               "custom-profile",
		SkillPaths:          []string{source},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if res.Status != agent.StatusCompleted || run.AgentState == nil || run.AgentState.Status != AgentCompleted {
		t.Fatalf("result = %+v run agent state = %+v", res, run.AgentState)
	}
	if !strings.Contains(gotPrompt, "Fix starter.py") || gotModel != "fake/model" || gotAgent != "custom-profile" {
		t.Fatalf("request = prompt=%q model=%q agent=%q", gotPrompt, gotModel, gotAgent)
	}
	if gotDir != filepath.Join(runDir, SubmissionDirName) {
		t.Fatalf("adapter working dir = %q", gotDir)
	}
	if len(res.Skills) != 1 || res.Skills[0].ID != "helper-skill" || res.Skills[0].ContentHash != wantHash ||
		!res.Skills[0].Available || res.Skills[0].Invocation != agent.InvocationInvoked {
		t.Fatalf("result skills = %+v", res.Skills)
	}
	if len(run.Skills) != 1 || run.Skills[0].ContentHash != wantHash || run.Skill == nil || run.Skill.ID != "helper-skill" {
		t.Fatalf("run skills = %+v legacy=%+v", run.Skills, run.Skill)
	}
	dest := filepath.Join(runDir, SubmissionDirName, ".opencode", "skills", "helper-skill")
	for _, rel := range []string{"SKILL.md", "references/guide.md", "scripts/run.sh", "assets/data.txt"} {
		srcData, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read source %s: %v", rel, err)
		}
		destData, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("mounted skill missing %s: %v", rel, err)
		}
		if !bytes.Equal(srcData, destData) {
			t.Fatalf("mounted skill %s differs", rel)
		}
	}
	if copied := skills.Inspect(dest); copied.Skill == nil || copied.Skill.ContentHash != wantHash {
		t.Fatalf("mounted skill hash changed: %+v", copied)
	}
	loaded, err := LoadAgentResult(runDir, *run)
	if err != nil {
		t.Fatalf("LoadAgentResult: %v", err)
	}
	if loaded.Status != agent.StatusCompleted || len(loaded.Skills) != 1 || loaded.Skills[0].ContentHash != wantHash {
		t.Fatalf("persisted result = %+v", loaded)
	}
	wrongVersion := *run
	wrongVersionState := *run.AgentState
	wrongVersion.AgentState = &wrongVersionState
	wrongVersion.AgentState.AdapterVersion = "9.9.9"
	if _, err := LoadAgentResult(runDir, wrongVersion); err == nil {
		t.Fatal("result with mismatched adapter version was accepted")
	}
	wrongCompletedAt := *run
	wrongCompletedAtState := *run.AgentState
	wrongCompletedAt.AgentState = &wrongCompletedAtState
	mismatchedCompletion := wrongCompletedAt.AgentState.CompletedAt.Add(time.Second)
	wrongCompletedAt.AgentState.CompletedAt = &mismatchedCompletion
	if _, err := LoadAgentResult(runDir, wrongCompletedAt); err == nil {
		t.Fatal("result with mismatched completed_at was accepted")
	}
	wrongCompletionError := *run
	wrongCompletionErrorState := *run.AgentState
	wrongCompletionError.AgentState = &wrongCompletionErrorState
	wrongCompletionError.AgentState.Error = &RunError{Code: "provider_error", Message: "unexpected"}
	if _, err := LoadAgentResult(runDir, wrongCompletionError); err == nil {
		t.Fatal("completed result with non-nil AgentState error was accepted")
	}
	wrongSkills := *run
	wrongSkillsState := *run.AgentState
	wrongSkills.AgentState = &wrongSkillsState
	wrongIdentity := wrongSkills.AgentState.Skills[0]
	wrongIdentity.ContentHash = strings.Repeat("c", 64)
	wrongSkills.AgentState.Skills = []SkillIdentity{wrongIdentity}
	wrongSkills.Skills = []SkillIdentity{wrongIdentity}
	if _, err := LoadAgentResult(runDir, wrongSkills); err == nil {
		t.Fatal("result with mismatched mounted Skill identity was accepted")
	}
	trace, err := ReadTrace(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatalf("ReadTrace: %v", err)
	}
	var sawStarted, sawFinished bool
	for _, ev := range trace {
		if ev.Event == EventAgentStarted {
			sawStarted = true
		}
		if ev.Event == EventAgentFinished {
			sawFinished = true
			if ev.AgentStatus != AgentCompleted || ev.Adapter != "fake-agent" || ev.AgentErrorCode != "" {
				t.Fatalf("agent_finished event = %+v", ev)
			}
		}
	}
	if !sawStarted || !sawFinished {
		t.Fatalf("agent trace events missing: %+v", trace)
	}
}

func TestRunAgentPersistsOnlyCompletelyMountedSkills(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	sources := t.TempDir()
	first := makeTestSkill(t, sources, "first-skill")
	second := makeTestSkill(t, sources, "second-skill")
	firstHash := skills.Inspect(first).Skill.ContentHash
	calls := 0
	now := func() time.Time {
		calls++
		if calls == 1 {
			// RunAgent calls Now only after validating all requested sources.
			// Change the second source before its copy to emulate a failed
			// partial mount after the first Skill has already been persisted.
			if err := os.WriteFile(filepath.Join(second, "references", "guide.md"), []byte("changed after preflight\\n"), 0o644); err != nil {
				t.Fatalf("mutate second source: %v", err)
			}
		}
		return time.Date(2026, 12, 22, 12, 0, calls, 0, time.UTC)
	}
	adapter := newFakeAgentAdapter(nil)
	res, run, err := RunAgent(context.Background(), AgentRunOptions{
		RunDir: runDir, Adapter: adapter, AllowAgentExecution: true,
		SkillPaths: []string{first, second}, Now: now,
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "skill_mount_failed" {
		t.Fatalf("partial mount result = %+v", res)
	}
	if adapter.calls != 0 {
		t.Fatal("adapter invoked after failed Skill mount")
	}
	if len(run.Skills) != 1 || run.Skills[0].ID != "first-skill" || len(run.AgentState.Skills) != 1 || run.AgentState.Skills[0].ID != "first-skill" {
		t.Fatalf("persisted mounted Skill set = run:%+v state:%+v", run.Skills, run.AgentState.Skills)
	}
	if run.Skill == nil || run.Skill.ID != "first-skill" || run.Skills[0].ContentHash != firstHash {
		t.Fatalf("legacy/singular Skill state = %+v / %+v", run.Skill, run.Skills)
	}
	if len(res.Skills) != 1 || res.Skills[0].ID != "first-skill" {
		t.Fatalf("result claims incomplete Skill as available: %+v", res.Skills)
	}
	partial := filepath.Join(runDir, SubmissionDirName, ".opencode", "skills", "second-skill")
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("partial copied Skill was unexpectedly removed: %v", err)
	}
	loaded, err := LoadRun(runDir)
	if err != nil || len(loaded.Skills) != 1 || loaded.AgentState.Skills[0].ID != "first-skill" {
		t.Fatalf("persisted partial mount metadata = %+v (%v)", loaded, err)
	}
}

func TestRunAgentRejectsFixtureInstructionFilesBeforeExecution(t *testing.T) {
	cases := []string{
		"AGENTS.md",
		"CLAUDE.md",
		filepath.Join("nested", "AGENTS.md"),
		filepath.Join("nested", "CLAUDE.md"),
		filepath.Join("nested", "agents.MD"),
		filepath.Join("nested", "claude.md"),
	}
	for _, rel := range cases {
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			suite := agentTaskSuite(t, 30, false)
			writeTestFile(t, suite, filepath.Join("fixtures", "agent-task", rel), "implicit instruction")
			_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
			adapter := newFakeAgentAdapter(nil)
			if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); !errors.Is(err, ErrSuiteInvalid) {
				t.Fatalf("RunAgent with fixture instruction %q = %v, want ErrSuiteInvalid", rel, err)
			}
			if adapter.calls != 0 {
				t.Fatal("adapter invoked with project instruction file")
			}
			loaded, err := LoadRun(runDir)
			if err != nil || loaded.AgentState != nil {
				t.Fatalf("run state changed before refusal: %+v (%v)", loaded, err)
			}
		})
	}
}

func TestRunAgentRejectsLegacySkillDirectoryBeforeExecution(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	writeTestFile(t, suite, "fixtures/agent-task/.opencode/skill/legacy/SKILL.md", "legacy ambient skill")
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(nil)
	if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); !errors.Is(err, ErrSuiteInvalid) {
		t.Fatalf("RunAgent with legacy project Skill directory = %v, want ErrSuiteInvalid", err)
	}
	if adapter.calls != 0 {
		t.Fatal("adapter invoked with legacy project Skill discovery directory")
	}
	loaded, err := LoadRun(runDir)
	if err != nil || loaded.AgentState != nil {
		t.Fatalf("run state changed before fail-closed refusal: %+v (%v)", loaded, err)
	}
}

func TestRunAgentRejectsDiscoverySourcesCreatedDuringExecution(t *testing.T) {
	sources := []string{
		filepath.Join(".opencode", "plugins", "late.js"),
		filepath.Join(".opencode", "instructions", "late.md"),
		filepath.Join(".opencode", "agents", "late.md"),
		filepath.Join(".opencode", "tools", "late.ts"),
		filepath.Join(".opencode", "commands", "late.md"),
		filepath.Join(".opencode", "opencode.json"),
		filepath.Join(".opencode", "opencode.jsonc"),
		filepath.Join(".agents", "skills", "late", "SKILL.md"),
		filepath.Join(".claude", "skills", "late", "SKILL.md"),
		filepath.Join(".opencode", "skill", "legacy", "SKILL.md"),
	}
	for _, source := range sources {
		t.Run(filepath.ToSlash(source), func(t *testing.T) {
			suite := agentTaskSuite(t, 30, false)
			_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
			adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
				res, err := fixedWriteStarter(req)
				if err != nil {
					return res, err
				}
				path := filepath.Join(req.WorkingDir, source)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return agent.Result{}, err
				}
				if err := os.WriteFile(path, []byte("late discovery source"), 0o644); err != nil {
					return agent.Result{}, err
				}
				return res, nil
			})
			res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
			if err != nil {
				t.Fatalf("RunAgent: %v", err)
			}
			if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "skill_integrity_error" || run.AgentState.Status != AgentFailed {
				t.Fatalf("late discovery source accepted: result=%+v state=%+v", res, run.AgentState)
			}
		})
	}
}

func TestRunAgentRejectsInstructionFilesCreatedDuringExecution(t *testing.T) {
	cases := []string{
		"AGENTS.md",
		"CLAUDE.md",
		filepath.Join("nested", "AGENTS.md"),
		filepath.Join("nested", "CLAUDE.md"),
		filepath.Join("nested", "agents.MD"),
		filepath.Join("nested", "claude.md"),
	}
	for _, rel := range cases {
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			suite := agentTaskSuite(t, 30, false)
			_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
			adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
				res, err := fixedWriteStarter(req)
				if err != nil {
					return res, err
				}
				writeTestFile(t, req.WorkingDir, rel, "created by agent")
				return res, nil
			})
			res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
			if err != nil {
				t.Fatalf("RunAgent: %v", err)
			}
			if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "skill_integrity_error" {
				t.Fatalf("instruction file accepted: result=%+v state=%+v", res, run.AgentState)
			}
			if !strings.Contains(res.Error.Message, filepath.ToSlash(rel)) {
				t.Fatalf("error %q does not identify relative instruction path %q", res.Error.Message, rel)
			}
		})
	}
}

func TestRunAgentRejectsInstructionSymlinkCreatedDuringExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges on Windows")
	}
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "AGENTS.md"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		res, err := fixedWriteStarter(req)
		if err != nil {
			return res, err
		}
		if err := os.Symlink(outside, filepath.Join(req.WorkingDir, "linked-instructions")); err != nil {
			return agent.Result{}, err
		}
		return res, nil
	})
	res, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "skill_integrity_error" || !strings.Contains(res.Error.Message, "linked-instructions") {
		t.Fatalf("instruction symlink was not rejected with path: %+v", res)
	}
}

func TestEvaluateRejectsInstructionFilesAddedAfterAgent(t *testing.T) {
	cases := []string{
		"AGENTS.md",
		"CLAUDE.md",
		filepath.Join("nested", "AGENTS.md"),
		filepath.Join("nested", "CLAUDE.md"),
		filepath.Join("nested", "agents.MD"),
		filepath.Join("nested", "claude.md"),
	}
	for _, rel := range cases {
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			suite := agentTaskSuite(t, 30, false)
			_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
			adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
				return fixedWriteStarter(req)
			})
			if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); err != nil {
				t.Fatalf("RunAgent: %v", err)
			}
			writeTestFile(t, filepath.Join(runDir, SubmissionDirName), rel, "added after execution")
			if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrSkillIntegrity) {
				t.Fatalf("Evaluate with late instruction %q = %v, want ErrSkillIntegrity", rel, err)
			}
			loaded, err := LoadRun(runDir)
			if err != nil || loaded.Status != StatusReady {
				t.Fatalf("evaluation refusal changed lifecycle: %+v (%v)", loaded, err)
			}
		})
	}
}

func TestEvaluateRejectsLegacySkillDirectoryAddedAfterAgent(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		return fixedWriteStarter(req)
	})
	if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	legacySkill := filepath.Join(runDir, SubmissionDirName, ".opencode", "skill", "late", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(legacySkill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacySkill, []byte("late legacy skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrSkillIntegrity) {
		t.Fatalf("Evaluate with late legacy Skill directory = %v, want ErrSkillIntegrity", err)
	}
	loaded, err := LoadRun(runDir)
	if err != nil || loaded.Status != StatusReady {
		t.Fatalf("failed discovery check changed lifecycle: %+v (%v)", loaded, err)
	}
}

func TestRunAgentDetectsMountedSkillMutationAfterExecution(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	source := makeTestSkill(t, t.TempDir(), "mutable-skill")
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		res, err := fixedWriteStarter(req)
		if err != nil {
			return res, err
		}
		mounted := filepath.Join(req.WorkingDir, ".opencode", "skills", "mutable-skill", "references", "guide.md")
		if err := os.WriteFile(mounted, []byte("modified by agent\\n"), 0o644); err != nil {
			return agent.Result{}, err
		}
		return res, nil
	})
	res, run, err := RunAgent(context.Background(), AgentRunOptions{
		RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{source},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "skill_integrity_error" || run.AgentState.Status != AgentFailed {
		t.Fatalf("skill mutation outcome = result:%+v state:%+v", res, run.AgentState)
	}
}

func TestEvaluateDetectsMountedSkillMutationBeforeChecks(t *testing.T) {
	suite := agentTaskSuite(t, 30, true)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	source := makeTestSkill(t, t.TempDir(), "eval-skill")
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		return fixedWriteStarter(req)
	})
	agentResult, agentRun, err := RunAgent(context.Background(), AgentRunOptions{
		RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{source},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if agentResult.Status != agent.StatusCompleted || agentRun.AgentState.Status != AgentCompleted {
		t.Fatalf("unexpected Agent result: status=%s error=%+v state=%+v", agentResult.Status, agentResult.Error, agentRun.AgentState)
	}
	guide := filepath.Join(runDir, SubmissionDirName, ".opencode", "skills", "eval-skill", "references", "guide.md")
	if err := os.WriteFile(guide, []byte("tampered before evaluate\\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true}); !errors.Is(err, ErrSkillIntegrity) {
		t.Fatalf("Evaluate after Skill mutation = %v, want ErrSkillIntegrity", err)
	}
	loaded, err := LoadRun(runDir)
	if err != nil || loaded.Status != StatusReady {
		t.Fatalf("refused evaluation changed lifecycle: %+v (%v)", loaded, err)
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checks ran or results were written after Skill integrity failure: %v", err)
	}
}

func TestRunAgentSkillAvailabilityWithoutInvocationEvidence(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	source := makeTestSkill(t, t.TempDir(), "quiet-skill")
	wantHash := skills.Inspect(source).Skill.ContentHash
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		return fixedWriteStarter(req)
	})
	res, _, err := RunAgent(context.Background(), AgentRunOptions{
		RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{source},
	})
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(res.Skills) != 1 || res.Skills[0].ID != "quiet-skill" || res.Skills[0].ContentHash != wantHash ||
		!res.Skills[0].Available || res.Skills[0].Invocation != agent.InvocationUnknown {
		t.Fatalf("skills = %+v", res.Skills)
	}
}

func TestRunAgentInvalidAdapterSkillReports(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	source := makeTestSkill(t, t.TempDir(), "helper-skill")
	wantHash := skills.Inspect(source).Skill.ContentHash
	cases := map[string][]agent.SkillResult{
		"unknown skill": {{ID: "other-skill", ContentHash: wantHash, Invocation: agent.InvocationInvoked}},
		"hash mismatch": {{ID: "helper-skill", ContentHash: strings.Repeat("b", 64), Invocation: agent.InvocationInvoked}},
		"duplicate skill": {
			{ID: "helper-skill", ContentHash: wantHash, Invocation: agent.InvocationInvoked},
			{ID: "helper-skill", ContentHash: wantHash, Invocation: agent.InvocationInvoked},
		},
		"invalid invocation": {{ID: "helper-skill", ContentHash: wantHash, Invocation: "maybe"}},
	}
	for name, reported := range cases {
		t.Run(name, func(t *testing.T) {
			freshSuite := agentTaskSuite(t, 30, false)
			_, freshRunDir := prepareTestRun(t, freshSuite, "agent-task", PrepareOptions{})
			adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
				res, err := fixedWriteStarter(req)
				if err != nil {
					return res, err
				}
				res.Skills = reported
				return res, nil
			})
			res, run, err := RunAgent(context.Background(), AgentRunOptions{
				RunDir: freshRunDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{source},
			})
			if err != nil {
				t.Fatalf("RunAgent returned error: %v", err)
			}
			if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "invalid_adapter_result" {
				t.Fatalf("result = %+v", res)
			}
			if run.AgentState.Status != AgentFailed {
				t.Fatalf("agent state = %+v", run.AgentState)
			}
		})
	}
	_ = runDir
}

func TestRunAgentSuccessPersistsAndEvaluateUsesSubmission(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	fixtureBefore := snapshotDir(t, filepath.Join(suite, "fixtures", "agent-task"))
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		return fixedWriteStarter(req)
	})
	res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if res.Status != agent.StatusCompleted || run.AgentState == nil || run.AgentState.Status != AgentCompleted {
		t.Fatalf("result = %+v agent state = %+v", res, run.AgentState)
	}
	if run.AgentState.ResultFile != AgentResultFileName || run.AgentState.AdapterVersion != "1.0.0" || run.AgentState.CompletedAt == nil {
		t.Fatalf("agent state = %+v", run.AgentState)
	}
	submissionData, err := os.ReadFile(filepath.Join(runDir, SubmissionDirName, "starter.py"))
	if err != nil || string(submissionData) != "fixed\n" {
		t.Fatalf("submission starter = %q (%v)", submissionData, err)
	}
	workspaceData, err := os.ReadFile(filepath.Join(runDir, WorkspaceDirName, "starter.py"))
	if err != nil || string(workspaceData) != "broken\n" {
		t.Fatalf("immutable workspace starter = %q (%v)", workspaceData, err)
	}
	if fixtureAfter := snapshotDir(t, filepath.Join(suite, "fixtures", "agent-task")); !equalStringMaps(fixtureBefore, fixtureAfter) {
		t.Fatalf("source fixture changed during agent run")
	}

	// No automatic rerun.
	res2, run2, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if !errors.Is(err, ErrAgentAlreadyRun) {
		t.Fatalf("second RunAgent = %v, want ErrAgentAlreadyRun", err)
	}
	if res2 != nil || run2 != nil || adapter.calls != 1 {
		t.Fatalf("second RunAgent returned res=%v run=%v calls=%d", res2, run2, adapter.calls)
	}

	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusCompleted || results.Summary.Passed != 1 || results.Summary.Failed != 0 {
		t.Fatalf("results = %+v", results)
	}
	loaded, err := LoadRun(runDir)
	if err != nil || loaded.Status != StatusCompleted || loaded.AgentState.Status != AgentCompleted {
		t.Fatalf("final run = %+v (%v)", loaded, err)
	}
	// Evaluation also sees modifications the agent made in submission.
	if _, err := os.Stat(filepath.Join(runDir, SubmissionDirName, "starter.py")); err != nil {
		t.Fatalf("submission starter missing: %v", err)
	}
	if results.Checks[0].Status != CheckPassed {
		t.Fatalf("check result = %+v", results.Checks[0])
	}
}

func TestEvaluateAgentTaskRequiresCommandAuthorization(t *testing.T) {
	suite := agentTaskSuite(t, 30, true)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		return fixedWriteStarter(req)
	})
	if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrCommandsUnauthorized) {
		t.Fatalf("Evaluate without --allow-commands = %v, want ErrCommandsUnauthorized", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, SubmissionDirName, "checked.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized evaluation ran command: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized evaluation wrote results: %v", err)
	}
	loaded, _ := LoadRun(runDir)
	if loaded.Status != StatusReady || loaded.AgentState.Status != AgentCompleted {
		t.Fatalf("run changed after refused evaluation: %+v", loaded)
	}
	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
	if err != nil {
		t.Fatalf("Evaluate authorized: %v", err)
	}
	if results.Status != StatusCompleted || results.Summary.Total != 3 || results.Summary.Passed != 3 {
		t.Fatalf("results = %+v", results)
	}
	if _, err := os.Stat(filepath.Join(runDir, SubmissionDirName, "checked.txt")); err != nil {
		t.Fatalf("command did not run in submission: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, WorkspaceDirName, "checked.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command modified immutable workspace: %v", err)
	}
}

func TestRunAgentPersistsAdapterFailures(t *testing.T) {
	cases := []struct {
		name       string
		run        func(context.Context, agent.Request) (agent.Result, error)
		wantStatus AgentStatus
		wantCode   string
	}{
		{
			name: "failed result",
			run: func(_ context.Context, req agent.Request) (agent.Result, error) {
				return fakeFailedResult("fake-agent", "1.0.0", agent.StatusFailed, "provider_auth_error", "invalid key"), nil
			},
			wantStatus: AgentFailed,
			wantCode:   "provider_auth_error",
		},
		{
			name: "adapter error",
			run: func(context.Context, agent.Request) (agent.Result, error) {
				return agent.Result{}, errors.New("adapter crashed with sk-1234567890")
			},
			wantStatus: AgentFailed,
			wantCode:   "adapter_error",
		},
		{
			name: "completed with error is invalid",
			run: func(_ context.Context, req agent.Request) (agent.Result, error) {
				res := fakeCompletedResult("fake-agent", "1.0.0", req, "done")
				res.Error = &agent.ErrorInfo{Code: "provider_error", Message: "contradiction"}
				return res, nil
			},
			wantStatus: AgentFailed,
			wantCode:   "invalid_adapter_result",
		},
		{
			name: "wrong adapter identity",
			run: func(_ context.Context, req agent.Request) (agent.Result, error) {
				return fakeCompletedResult("other-adapter", "1.0.0", req, "done"), nil
			},
			wantStatus: AgentFailed,
			wantCode:   "invalid_adapter_result",
		},
		{
			name: "timed out",
			run: func(_ context.Context, req agent.Request) (agent.Result, error) {
				return fakeFailedResult("fake-agent", "1.0.0", agent.StatusTimedOut, "agent_timeout", "timed out"), nil
			},
			wantStatus: AgentTimedOut,
			wantCode:   "agent_timeout",
		},
		{
			name: "cancelled",
			run: func(_ context.Context, req agent.Request) (agent.Result, error) {
				return fakeFailedResult("fake-agent", "1.0.0", agent.StatusCancelled, "agent_cancelled", "cancelled"), nil
			},
			wantStatus: AgentCancelled,
			wantCode:   "agent_cancelled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			suite := agentTaskSuite(t, 30, false)
			_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
			adapter := newFakeAgentAdapter(tc.run)
			res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
			if err != nil {
				t.Fatalf("RunAgent returned error: %v", err)
			}
			if res.Status != agent.StatusFailed && tc.wantStatus != AgentTimedOut && tc.wantStatus != AgentCancelled {
				t.Fatalf("result status = %q", res.Status)
			}
			if res.Error == nil || res.Error.Code != tc.wantCode {
				t.Fatalf("result error = %+v, want code %q", res.Error, tc.wantCode)
			}
			if run.AgentState == nil || run.AgentState.Status != tc.wantStatus || run.AgentState.CompletedAt == nil {
				t.Fatalf("agent state = %+v", run.AgentState)
			}
			if run.AgentState.Error == nil || run.AgentState.Error.Code != tc.wantCode {
				t.Fatalf("agent state error = %+v", run.AgentState.Error)
			}
			loaded, err := LoadAgentResult(runDir, *run)
			if err != nil {
				t.Fatalf("LoadAgentResult: %v", err)
			}
			if loaded.Error == nil || loaded.Error.Code != tc.wantCode {
				t.Fatalf("persisted result = %+v", loaded)
			}
			if strings.Contains(loaded.Error.Message, "sk-1234567890") {
				t.Fatalf("adapter error leaked credential-looking token: %q", loaded.Error.Message)
			}
			if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); !errors.Is(err, ErrAgentAlreadyRun) {
				t.Fatalf("rerun after failure = %v, want ErrAgentAlreadyRun", err)
			}
			if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrAgentNotCompleted) {
				t.Fatalf("Evaluate after failed agent = %v, want ErrAgentNotCompleted", err)
			}
			if adapter.calls != 1 {
				t.Fatalf("adapter calls = %d, want 1", adapter.calls)
			}
		})
	}
}

func TestRunAgentDetectsFixtureModification(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	fixtureBefore := snapshotDir(t, filepath.Join(suite, "fixtures", "agent-task"))
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	workspaceStarter := filepath.Join(runDir, WorkspaceDirName, "starter.py")
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		if err := os.WriteFile(workspaceStarter, []byte("tampered\n"), 0o644); err != nil {
			return agent.Result{}, err
		}
		return fixedWriteStarter(req)
	})
	res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent returned error: %v", err)
	}
	if res.Status != agent.StatusFailed || res.Error == nil || res.Error.Code != "fixture_integrity_error" {
		t.Fatalf("result = %+v", res)
	}
	if run.AgentState.Status != AgentFailed || run.AgentState.Error.Code != "fixture_integrity_error" {
		t.Fatalf("agent state = %+v", run.AgentState)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); err == nil {
		t.Fatal("evaluation accepted a run whose immutable fixture was modified")
	}
	if fixtureAfter := snapshotDir(t, filepath.Join(suite, "fixtures", "agent-task")); !equalStringMaps(fixtureBefore, fixtureAfter) {
		t.Fatal("source fixture was modified")
	}
}

func TestRunAgentVerifiesFixtureEvenWhenAdapterReturnsError(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	workspaceStarter := filepath.Join(runDir, WorkspaceDirName, "starter.py")
	adapter := newFakeAgentAdapter(func(_ context.Context, _ agent.Request) (agent.Result, error) {
		if err := os.WriteFile(workspaceStarter, []byte("tampered on failure\\n"), 0o644); err != nil {
			return agent.Result{}, err
		}
		return agent.Result{}, errors.New("adapter failed")
	})
	res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if res.Error == nil || res.Error.Code != "fixture_integrity_error" || run.AgentState.Error.Code != "fixture_integrity_error" {
		t.Fatalf("result = %+v state=%+v", res, run.AgentState)
	}
}

func TestRunAgentRejectsModifiedSubmissionBeforeRun(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	writeTestFile(t, filepath.Join(runDir, SubmissionDirName), "starter.py", "pre-edited\n")
	traceBefore, err := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	adapter := newFakeAgentAdapter(nil)
	_, _, err = RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if !errors.Is(err, ErrManifestMismatch) || !strings.Contains(err.Error(), "submission") {
		t.Fatalf("RunAgent on modified submission = %v, want ErrManifestMismatch", err)
	}
	if adapter.calls != 0 {
		t.Fatalf("adapter ran on modified submission")
	}
	loaded, _ := LoadRun(runDir)
	if loaded.AgentState != nil {
		t.Fatalf("modified submission persisted agent state: %+v", loaded.AgentState)
	}
	traceAfter, _ := os.ReadFile(filepath.Join(runDir, TraceFileName))
	if !bytes.Equal(traceBefore, traceAfter) {
		t.Fatal("refused agent run modified trace")
	}
	if _, err := os.Stat(filepath.Join(runDir, AgentResultFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused agent run wrote result: %v", err)
	}
}

func TestRunAgentAndEvaluateRecoverShareExclusiveLock(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})

	t.Run("held lock refuses all operations", func(t *testing.T) {
		lock, err := acquireRunLock(runDir)
		if err != nil {
			t.Fatalf("acquireRunLock: %v", err)
		}
		adapter := newFakeAgentAdapter(nil)
		if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); !errors.Is(err, ErrRunLocked) {
			t.Fatalf("RunAgent while locked = %v, want ErrRunLocked", err)
		}
		if adapter.calls != 0 {
			t.Fatalf("adapter ran while run locked")
		}
		if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrRunLocked) {
			t.Fatalf("Evaluate while locked = %v, want ErrRunLocked", err)
		}
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("concurrent evaluate and recover refused while agent runs", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		releaseAgent := func() { once.Do(func() { close(release) }) }
		defer releaseAgent()
		adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
			close(started)
			<-release
			return fixedWriteStarter(req)
		})
		type outcome struct {
			res *agent.Result
			run *Run
			err error
		}
		done := make(chan outcome, 1)
		go func() {
			res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
			done <- outcome{res, run, err}
		}()
		<-started
		loaded, err := LoadRun(runDir)
		if err != nil || loaded.AgentState == nil || loaded.AgentState.Status != AgentRunning {
			t.Fatalf("running state not persisted: %+v (%v)", loaded, err)
		}
		if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); !errors.Is(err, ErrRunLocked) {
			t.Fatalf("second RunAgent while running = %v, want ErrRunLocked", err)
		}
		if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrRunLocked) {
			t.Fatalf("Evaluate while agent running = %v, want ErrRunLocked", err)
		}
		if _, err := Recover(RecoverOptions{RunDir: runDir}); !errors.Is(err, ErrRunLocked) {
			t.Fatalf("Recover while agent running = %v, want ErrRunLocked", err)
		}
		releaseAgent()
		select {
		case got := <-done:
			if got.err != nil || got.res == nil || got.res.Status != agent.StatusCompleted {
				t.Fatalf("active RunAgent outcome = %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("active RunAgent did not finish")
		}
		if adapter.calls != 1 {
			t.Fatalf("adapter calls = %d, want 1", adapter.calls)
		}
	})
}

func markAgentRunning(t *testing.T, runDir string) *Run {
	t.Helper()
	r, err := LoadRun(runDir)
	if err != nil {
		t.Fatal(err)
	}
	r.AgentState = &AgentState{
		Status:     AgentRunning,
		Adapter:    "fake-agent",
		StartedAt:  time.Now().UTC(),
		ResultFile: AgentResultFileName,
	}
	if err := SaveRun(runDir, *r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInterruptedAgentExecutionDetectionAndRecovery(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	markAgentRunning(t, runDir)
	tracer, err := OpenTraceWriter(filepath.Join(runDir, TraceFileName), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracer.Append(TraceEvent{Event: EventAgentStarted, Status: StatusReady, Adapter: "fake-agent", AgentStatus: AgentRunning}); err != nil {
		t.Fatal(err)
	}
	if err := tracer.Close(); err != nil {
		t.Fatal(err)
	}
	partialSubmission := []byte("partial work\n")
	if err := os.WriteFile(filepath.Join(runDir, SubmissionDirName, "partial.txt"), partialSubmission, 0o644); err != nil {
		t.Fatal(err)
	}
	partialResult := []byte(`{"partial":`)
	if err := os.WriteFile(filepath.Join(runDir, AgentResultFileName), partialResult, 0o644); err != nil {
		t.Fatal(err)
	}
	runBefore, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}

	adapter := newFakeAgentAdapter(nil)
	if _, _, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter)); !errors.Is(err, ErrAgentAlreadyRun) || !errors.Is(err, ErrAgentInterrupted) {
		t.Fatalf("RunAgent on interrupted state = %v, want ErrAgentAlreadyRun and ErrAgentInterrupted", err)
	}
	if adapter.calls != 0 {
		t.Fatalf("interrupted state was rerun")
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrAgentNotCompleted) || !errors.Is(err, ErrAgentInterrupted) {
		t.Fatalf("Evaluate on interrupted state = %v, want ErrAgentNotCompleted and ErrAgentInterrupted", err)
	}
	runAfterRefusals, _ := os.ReadFile(filepath.Join(runDir, RunFileName))
	if !bytes.Equal(runBefore, runAfterRefusals) {
		t.Fatal("refusals modified the interrupted run")
	}

	recovered, err := Recover(RecoverOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if recovered.Status != StatusFailed || recovered.CompletedAt == nil {
		t.Fatalf("recovered run = %+v", recovered)
	}
	if recovered.AgentState == nil || recovered.AgentState.Status != AgentFailed || recovered.AgentState.CompletedAt == nil {
		t.Fatalf("recovered agent state = %+v", recovered.AgentState)
	}
	if recovered.AgentState.Error == nil || recovered.AgentState.Error.Code != "agent_execution_interrupted" {
		t.Fatalf("recovered agent state error = %+v", recovered.AgentState.Error)
	}
	if !hasRunError(recovered.Errors, "agent_execution_interrupted") {
		t.Fatalf("recovered errors = %+v", recovered.Errors)
	}
	gotSubmission, err := os.ReadFile(filepath.Join(runDir, SubmissionDirName, "partial.txt"))
	if err != nil || !bytes.Equal(gotSubmission, partialSubmission) {
		t.Fatalf("partial submission not preserved: %q (%v)", gotSubmission, err)
	}
	gotResult, err := os.ReadFile(filepath.Join(runDir, AgentResultFileName))
	if err != nil || !bytes.Equal(gotResult, partialResult) {
		t.Fatalf("partial agent result not preserved: %q (%v)", gotResult, err)
	}
	trace, err := ReadTrace(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatalf("ReadTrace after recover: %v", err)
	}
	if len(trace) < 2 {
		t.Fatalf("trace too short: %+v", trace)
	}
	finished := trace[len(trace)-2]
	transition := trace[len(trace)-1]
	if finished.Event != EventAgentFinished || finished.AgentStatus != AgentFailed || finished.AgentErrorCode != "agent_execution_interrupted" {
		t.Fatalf("agent_finished recovery event = %+v", finished)
	}
	if transition.Event != EventLifecycleTransition || transition.From != StatusReady || transition.To != StatusFailed {
		t.Fatalf("lifecycle recovery event = %+v", transition)
	}
	if _, err := Recover(RecoverOptions{RunDir: runDir}); !errors.Is(err, ErrRunNotInterrupted) {
		t.Fatalf("second Recover = %v, want ErrRunNotInterrupted", err)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrRunNotReady) {
		t.Fatalf("Evaluate after recover = %v, want ErrRunNotReady", err)
	}
}

func TestRecoverPreservesPartialSkillMountAndOnlyRecordedMountedSet(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	run := markAgentRunning(t, runDir)
	source := makeTestSkill(t, t.TempDir(), "mounted-skill")
	hash := skills.Inspect(source).Skill.ContentHash
	if err := mountSkill(filepath.Join(runDir, SubmissionDirName), skillMount{ID: "mounted-skill", ContentHash: hash, Source: source}); err != nil {
		t.Fatal(err)
	}
	setMountedSkills(run, []agent.SkillRef{{ID: "mounted-skill", ContentHash: hash}})
	if err := SaveRun(runDir, *run); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(runDir, SubmissionDirName, ".opencode", "skills", "not-mounted-yet")
	if err := os.Mkdir(partial, 0o755); err != nil {
		t.Fatal(err)
	}
	partialFile := filepath.Join(partial, "partial-copy.txt")
	if err := os.WriteFile(partialFile, []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}

	recovered, err := Recover(RecoverOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if recovered.AgentState.Status != AgentFailed || len(recovered.AgentState.Skills) != 1 || recovered.AgentState.Skills[0].ID != "mounted-skill" {
		t.Fatalf("recovered mounted set = %+v", recovered.AgentState)
	}
	if len(recovered.Skills) != 1 || recovered.Skill == nil || recovered.Skill.ID != "mounted-skill" {
		t.Fatalf("recovered run Skills = %+v, legacy=%+v", recovered.Skills, recovered.Skill)
	}
	if got, err := os.ReadFile(partialFile); err != nil || string(got) != "partial" {
		t.Fatalf("partial Skill copy was not preserved: %q (%v)", got, err)
	}
}

func TestRecoverInterruptedAgentPreservesCorruptTrace(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	markAgentRunning(t, runDir)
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
	if recovered.Status != StatusFailed || recovered.AgentState.Status != AgentFailed {
		t.Fatalf("recovered run = %+v", recovered)
	}
	if !hasRunError(recovered.Errors, "agent_execution_interrupted") || !hasRunError(recovered.Errors, "recovery_trace_error") {
		t.Fatalf("recovered errors = %+v", recovered.Errors)
	}
	after, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("Recover modified a corrupt trace")
	}
}

func TestRunAgentTaskTimeoutCancelsAdapter(t *testing.T) {
	suite := agentTaskSuite(t, 1, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(func(ctx context.Context, _ agent.Request) (agent.Result, error) {
		<-ctx.Done()
		return fakeFailedResult("fake-agent", "1.0.0", agent.StatusTimedOut, "agent_timeout", "timed out"), nil
	})
	start := time.Now()
	res, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("task timeout took too long: %v", elapsed)
	}
	if res.Status != agent.StatusTimedOut || run.AgentState.Status != AgentTimedOut {
		t.Fatalf("result = %+v agent state = %+v", res, run.AgentState)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrAgentNotCompleted) {
		t.Fatalf("Evaluate after timeout = %v, want ErrAgentNotCompleted", err)
	}
}

func TestEvaluateRefusesAgentTaskBeforeAgentRun(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrAgentNotCompleted) {
		t.Fatalf("Evaluate before agent run = %v, want ErrAgentNotCompleted", err)
	}
	loaded, _ := LoadRun(runDir)
	if loaded.Status != StatusReady || loaded.AgentState != nil {
		t.Fatalf("refused evaluation changed run: %+v", loaded)
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused evaluation wrote results: %v", err)
	}
}

func TestLoadAgentResultRejectsAgentErrorMismatch(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		res, err := fixedWriteStarter(req)
		if err != nil {
			return res, err
		}
		return fakeFailedResult("fake-agent", "1.0.0", agent.StatusFailed, "provider_error", "provider failed"), nil
	})
	_, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if _, err := LoadAgentResult(runDir, *run); err != nil {
		t.Fatalf("consistent failed result rejected: %v", err)
	}
	for name, mutate := range map[string]func(*RunError){
		"nil state error": func(e *RunError) { _ = e },
		"different code":  func(e *RunError) { e.Code = "other_error" },
		"different message": func(e *RunError) {
			e.Message = "different message"
		},
	} {
		t.Run(name, func(t *testing.T) {
			copy := *run
			state := *run.AgentState
			copy.AgentState = &state
			if name == "nil state error" {
				copy.AgentState.Error = nil
			} else {
				changed := *copy.AgentState.Error
				mutate(&changed)
				copy.AgentState.Error = &changed
			}
			if _, err := LoadAgentResult(runDir, copy); err == nil {
				t.Fatal("mismatched AgentState error was accepted")
			}
		})
	}
}

func TestEvaluateRefusesTamperedAgentResult(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	adapter := newFakeAgentAdapter(func(_ context.Context, req agent.Request) (agent.Result, error) {
		return fixedWriteStarter(req)
	})
	_, run, err := RunAgent(context.Background(), agentRunOptions(runDir, adapter))
	if err != nil {
		t.Fatalf("RunAgent: %v", err)
	}
	if len(run.AgentState.ResultHash) != 64 {
		t.Fatalf("agent result hash = %q", run.AgentState.ResultHash)
	}
	if _, err := LoadAgentResult(runDir, *run); err != nil {
		t.Fatalf("LoadAgentResult before tampering: %v", err)
	}
	wrongAdapter := *run
	wrongAdapterState := *run.AgentState
	wrongAdapter.AgentState = &wrongAdapterState
	wrongAdapter.AgentState.Adapter = "other-adapter"
	if _, err := LoadAgentResult(runDir, wrongAdapter); err == nil {
		t.Fatal("result with mismatched AgentState adapter was accepted")
	}
	wrongStatus := *run
	wrongStatusState := *run.AgentState
	wrongStatus.AgentState = &wrongStatusState
	wrongStatus.AgentState.Status = AgentFailed
	if _, err := LoadAgentResult(runDir, wrongStatus); err == nil {
		t.Fatal("result with mismatched AgentState status was accepted")
	}
	path := filepath.Join(runDir, AgentResultFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(data, []byte(`"status": "completed"`), []byte(`"status": "failed"`), 1)
	if bytes.Equal(tampered, data) {
		t.Fatalf("test could not tamper result: %s", data)
	}
	if err := os.WriteFile(path, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrAgentNotCompleted) {
		t.Fatalf("Evaluate with tampered agent result = %v, want ErrAgentNotCompleted", err)
	}
}

func TestNormalizeAgentResultPreservesAdapterSkillDiscoveryEvidence(t *testing.T) {
	adapter := newFakeAgentAdapter(nil)
	started := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return started.Add(time.Second) }
	ref := agent.SkillRef{ID: "observed-skill", ContentHash: strings.Repeat("a", 64)}
	for name, discovery := range map[string]*bool{
		"nil":   nil,
		"false": boolPointer(false),
		"true":  boolPointer(true),
	} {
		t.Run("unknown invocation with "+name+" discovery", func(t *testing.T) {
			res := fakeCompletedResult(adapter.ID(), adapter.version, agent.Request{}, "ok")
			res.Skills = []agent.SkillResult{{
				ID: ref.ID, ContentHash: ref.ContentHash, Invocation: agent.InvocationUnknown, Discovered: discovery,
			}}
			normalized, err := normalizeAgentResult(res, adapter, "", started, now, []agent.SkillRef{ref})
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			got := normalized.Skills[0].Discovered
			if discovery == nil {
				if got != nil {
					t.Fatalf("discovery inferred from availability: %v", *got)
				}
			} else if got == nil || *got != *discovery {
				t.Fatalf("discovery changed: got %v, want %v", got, *discovery)
			}
			if normalized.Skills[0].Invocation != agent.InvocationUnknown {
				t.Fatalf("invocation inferred: %q", normalized.Skills[0].Invocation)
			}
		})
	}
	for name, discovery := range map[string]*bool{
		"nil":   nil,
		"false": boolPointer(false),
	} {
		t.Run("invoked without positive discovery "+name, func(t *testing.T) {
			res := fakeCompletedResult(adapter.ID(), adapter.version, agent.Request{}, "ok")
			res.Skills = []agent.SkillResult{{
				ID: ref.ID, ContentHash: ref.ContentHash, Invocation: agent.InvocationInvoked, Discovered: discovery,
			}}
			if _, err := normalizeAgentResult(res, adapter, "", started, now, []agent.SkillRef{ref}); err == nil {
				t.Fatal("invocation without explicit positive discovery was accepted")
			}
		})
	}
	res := fakeCompletedResult(adapter.ID(), adapter.version, agent.Request{}, "ok")
	res.Skills = []agent.SkillResult{{
		ID: ref.ID, ContentHash: ref.ContentHash, Invocation: agent.InvocationInvoked, Discovered: boolPointer(true),
	}}
	if _, err := normalizeAgentResult(res, adapter, "", started, now, []agent.SkillRef{ref}); err != nil {
		t.Fatalf("explicit positive discovery plus invocation rejected: %v", err)
	}
}

func boolPointer(value bool) *bool {
	return &value
}

func TestNormalizeAgentResultSanitizesAllAdaptersAndRejectsBadUsage(t *testing.T) {
	adapter := newFakeAgentAdapter(nil)
	started := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return started.Add(time.Second) }
	res := fakeCompletedResult(adapter.ID(), adapter.version, agent.Request{}, "api_key=common-secret https://user:pass@provider.invalid/?token=url-secret")
	normalized, err := normalizeAgentResult(res, adapter, "", started, now, nil)
	if err != nil {
		t.Fatalf("normalizeAgentResult: %v", err)
	}
	for _, secret := range []string{"common-secret", "user:pass", "url-secret"} {
		if strings.Contains(normalized.FinalResponse, secret) {
			t.Fatalf("secret %q remained in final response: %q", secret, normalized.FinalResponse)
		}
	}
	tooLong := fakeCompletedResult(adapter.ID(), adapter.version, agent.Request{}, strings.Repeat("x", agent.MaxFinalResponseBytes+10))
	tooLong.FinalResponseTruncated = true
	normalized, err = normalizeAgentResult(tooLong, adapter, "", started, now, nil)
	if err != nil || len(normalized.FinalResponse) != agent.MaxFinalResponseBytes || !normalized.FinalResponseTruncated {
		t.Fatalf("bounded response = len %d truncated=%v err=%v", len(normalized.FinalResponse), normalized.FinalResponseTruncated, err)
	}
	failed := fakeFailedResult(adapter.ID(), adapter.version, agent.StatusFailed, "provider_error", "api_key=common-secret https://user:pass@provider.invalid/?token=url-secret")
	normalized, err = normalizeAgentResult(failed, adapter, "", started, now, nil)
	if err != nil {
		t.Fatalf("normalize failed result: %v", err)
	}
	for _, secret := range []string{"common-secret", "user:pass", "url-secret"} {
		if strings.Contains(normalized.Error.Message, secret) {
			t.Fatalf("secret %q remained in error: %q", secret, normalized.Error.Message)
		}
	}
	badUsage := fakeCompletedResult(adapter.ID(), adapter.version, agent.Request{}, "ok")
	badUsage.Usage = &agent.Usage{InputTokens: -1}
	if _, err := normalizeAgentResult(badUsage, adapter, "", started, now, nil); err == nil {
		t.Fatal("negative adapter usage was accepted")
	}
}

func TestAgentStatusMapping(t *testing.T) {
	cases := map[string]AgentStatus{
		agent.StatusCompleted: AgentCompleted,
		agent.StatusFailed:    AgentFailed,
		agent.StatusTimedOut:  AgentTimedOut,
		agent.StatusCancelled: AgentCancelled,
		"unknown":             AgentFailed,
	}
	for in, want := range cases {
		if got := agentStatusFromResult(in); got != want {
			t.Errorf("agentStatusFromResult(%q) = %q, want %q", in, got, want)
		}
	}
}
