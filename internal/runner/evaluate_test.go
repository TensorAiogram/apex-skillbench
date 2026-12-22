package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/workspace"
)

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSuite(t *testing.T, tasks string) string {
	t.Helper()
	dir := t.TempDir()
	content := `schema_version: 1
id: runner-suite
name: Runner test suite
version: "1.2.3"
tasks:
` + tasks
	if err := os.WriteFile(filepath.Join(dir, "suite.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func yamlArgv(t *testing.T, argv []string) string {
	t.Helper()
	var b strings.Builder
	for _, a := range argv {
		b.WriteString("            - ")
		b.WriteString(strconv.Quote(a))
		b.WriteString("\n")
	}
	return b.String()
}

func fileTaskSuite(t *testing.T) string {
	suite := writeSuite(t, `  - id: file-task
    name: File task
    category: bug_fix
    input:
      instructions: Check the fixture outputs.
    workspace:
      fixture: fixtures/file-task
    expected:
      outcomes:
        - files are correct
    evaluation:
      checks:
        - name: stats exists
          type: file_exists
          path: stats.py
        - name: stats contains mean
          type: file_contains
          path: stats.py
          text: "def mean"
        - name: result status
          type: json_equals
          path: out/result.json
          pointer: /status
          value: ok
`)
	writeTestFile(t, suite, "fixtures/file-task/stats.py", "def mean(xs):\n    return sum(xs) / len(xs)\n")
	writeTestFile(t, suite, "fixtures/file-task/out/result.json", "{\"status\": \"ok\"}\n")
	return suite
}

func commandTaskSuite(t *testing.T, timeoutSeconds int) string {
	argv := helperArgv(t, "write", "created.txt", "hello")
	suite := writeSuite(t, fmt.Sprintf(`  - id: command-task
    name: Command task
    category: bug_fix
    timeout_seconds: %d
    input:
      instructions: Create a file.
    workspace:
      fixture: fixtures/command-task
    expected:
      outcomes:
        - file created
    evaluation:
      checks:
        - name: create file
          type: command
          argv:
%s        - name: file exists
          type: file_exists
          path: created.txt
        - name: file contains
          type: file_contains
          path: created.txt
          text: hello
`, timeoutSeconds, yamlArgv(t, argv)))
	writeTestFile(t, suite, "fixtures/command-task/input.txt", "seed\n")
	return suite
}

func failedTaskSuite(t *testing.T) string {
	suite := writeSuite(t, `  - id: failed-task
    name: Failed assertion task
    category: bug_fix
    input:
      instructions: Check files.
    workspace:
      fixture: fixtures/failed-task
    expected:
      outcomes:
        - something
    evaluation:
      checks:
        - name: missing file
          type: file_exists
          path: missing.txt
        - name: existing file
          type: file_exists
          path: existing.txt
`)
	writeTestFile(t, suite, "fixtures/failed-task/existing.txt", "present\n")
	return suite
}

func timeoutTaskSuite(t *testing.T) string {
	argv := helperArgv(t, "sleep", "5000")
	suite := writeSuite(t, fmt.Sprintf(`  - id: timeout-task
    name: Timeout task
    category: bug_fix
    timeout_seconds: 1
    input:
      instructions: Wait.
    workspace:
      fixture: fixtures/timeout-task
    expected:
      outcomes:
        - done
    evaluation:
      checks:
        - name: slow command
          type: command
          argv:
%s        - name: after timeout
          type: file_exists
          path: existing.txt
`, yamlArgv(t, argv)))
	writeTestFile(t, suite, "fixtures/timeout-task/existing.txt", "present\n")
	return suite
}

func missingExecutableSuite(t *testing.T) string {
	suite := writeSuite(t, `  - id: error-task
    name: Error task
    category: bug_fix
    input:
      instructions: Run a missing program.
    expected:
      outcomes:
        - done
    evaluation:
      checks:
        - name: missing program
          type: command
          argv:
            - apex-no-such-command-xyz
`)
	return suite
}

func noFixtureSuite(t *testing.T) string {
	return writeSuite(t, `  - id: no-fixture
    name: No fixture task
    category: bug_fix
    input:
      instructions: Start from scratch.
    expected:
      outcomes:
        - done
    evaluation:
      checks:
        - name: missing output
          type: file_exists
          path: output.txt
`)
}

func prepareTestRun(t *testing.T, suiteDir, taskID string, opts PrepareOptions) (*Run, string) {
	t.Helper()
	if opts.RunsDir == "" {
		opts.RunsDir = filepath.Join(t.TempDir(), "runs")
	}
	if opts.SuitePath == "" {
		opts.SuitePath = suiteDir
	}
	if opts.TaskID == "" {
		opts.TaskID = taskID
	}
	if opts.Now == nil {
		fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		opts.Now = func() time.Time { return fixed }
	}
	r, err := Prepare(opts)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return r, filepath.Join(opts.RunsDir, r.ID)
}

func snapshotDir(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[filepath.ToSlash(rel)] = string(data)
		} else if info.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = "dir"
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func equalStringMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func runDirEntries(t *testing.T, runsDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(runsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestPrepareAndEvaluateFileChecks(t *testing.T) {
	suite := fileTaskSuite(t)
	before := snapshotDir(t, filepath.Join(suite, "fixtures"))
	r, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	if r.Status != StatusReady || r.Suite.ID != "runner-suite" || r.Suite.Version != "1.2.3" || r.TaskID != "file-task" {
		t.Fatalf("unexpected run: %+v", r)
	}
	for _, name := range []string{RunFileName, ManifestFileName, DefinitionFileName, TraceFileName, WorkspaceDirName} {
		if _, err := os.Stat(filepath.Join(runDir, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prepare must not create results.json: %v", err)
	}
	if r.Workspace.FileCount != 2 || r.Workspace.SourceFixture != "fixtures/file-task" {
		t.Fatalf("workspace info = %+v", r.Workspace)
	}
	loaded, err := LoadRun(runDir)
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if loaded.ID != r.ID || loaded.Status != StatusReady {
		t.Fatalf("loaded run = %+v", loaded)
	}

	manifest, err := workspace.ReadManifest(filepath.Join(runDir, ManifestFileName))
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	if manifest.ContentHash != r.FixtureManifestHash {
		t.Fatalf("manifest hash mismatch")
	}
	if err := workspace.Verify(filepath.Join(runDir, WorkspaceDirName), manifest); err != nil {
		t.Fatalf("workspace verify: %v", err)
	}

	traceBefore, err := ReadTrace(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range traceBefore {
		if ev.Event == EventEvaluationStarted || ev.Event == EventCheckCompleted {
			t.Fatalf("prepare trace contains evaluation event: %+v", ev)
		}
	}

	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusCompleted || results.Summary.Total != 3 || results.Summary.Passed != 3 || results.Summary.Failed != 0 {
		t.Fatalf("unexpected results: %+v", results)
	}
	for _, res := range results.Checks {
		if res.Status != CheckPassed {
			t.Errorf("check %s = %+v", res.ID, res)
		}
		if res.ExitCode != nil || res.Stdout != "" || res.Stderr != "" {
			t.Errorf("file check fabricated command measurements: %+v", res)
		}
	}
	if results.CommandsAuthorized {
		t.Errorf("commands_authorized should be false when authorization was not requested")
	}
	finalRun, err := LoadRun(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if finalRun.Status != StatusCompleted || finalRun.CompletedAt == nil {
		t.Fatalf("final run = %+v", finalRun)
	}

	trace, err := ReadTrace(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	for i, ev := range trace {
		if ev.Sequence != i+1 {
			t.Fatalf("trace sequence at %d = %d", i, ev.Sequence)
		}
		events = append(events, ev.Event)
	}
	joined := strings.Join(events, ",")
	for _, want := range []string{EventRunCreated, EventWorkspacePrepared, EventEvaluationStarted, EventCheckCompleted, EventEvaluationFinished} {
		if !strings.Contains(joined, want) {
			t.Errorf("trace missing %q: %s", want, joined)
		}
	}
	if trace[len(trace)-1].Event != EventEvaluationFinished || trace[len(trace)-1].Status != StatusCompleted {
		t.Fatalf("last trace event = %+v", trace[len(trace)-1])
	}

	after := snapshotDir(t, filepath.Join(suite, "fixtures"))
	if !equalStringMaps(before, after) {
		t.Fatalf("source fixture changed:\nbefore=%v\nafter=%v", before, after)
	}
	assertNoTempFiles(t, runDir)

	if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrRunNotReady) {
		t.Fatalf("second evaluation should be rejected, got %v", err)
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(info.Name(), ".apex-tmp-") {
			t.Errorf("temporary file left behind: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEvaluateWritesVersionedEvaluationArtifact(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusCompleted {
		t.Fatalf("results=%+v", results)
	}
	data, err := os.ReadFile(filepath.Join(runDir, "evaluation.json"))
	if err != nil {
		t.Fatalf("evaluation artifact missing: %v", err)
	}
	if len(data) == 0 || len(data) > 8<<20 {
		t.Fatalf("evaluation artifact size=%d", len(data))
	}
	var report map[string]any
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("evaluation JSON: %v", err)
	}
	if report["schema_version"] != float64(2) || report["run_id"] == nil {
		t.Fatalf("evaluation report=%+v", report)
	}
	if _, err := os.Stat(filepath.Join(runDir, "hash.sha256")); err != nil {
		t.Fatalf("evaluation hash missing: %v", err)
	}
}

func TestPrepareNeverExecutesCommandsAndAuthorizationIsEnforced(t *testing.T) {
	suite := commandTaskSuite(t, 10)
	sourceBefore := snapshotDir(t, filepath.Join(suite, "fixtures"))
	r, runDir := prepareTestRun(t, suite, "command-task", PrepareOptions{})
	if r.Status != StatusReady {
		t.Fatalf("status = %s", r.Status)
	}
	if _, err := os.Stat(filepath.Join(runDir, WorkspaceDirName, "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("prepare executed a command check: %v", err)
	}
	if _, err := os.Stat(filepath.Join(suite, "fixtures", "command-task", "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source fixture was modified: %v", err)
	}

	_, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if !errors.Is(err, ErrCommandsUnauthorized) {
		t.Fatalf("expected ErrCommandsUnauthorized, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized evaluation wrote results: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, WorkspaceDirName, "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unauthorized evaluation ran a command: %v", err)
	}
	reloaded, err := LoadRun(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != StatusReady {
		t.Fatalf("refused evaluation changed run status to %s", reloaded.Status)
	}
	trace, err := ReadTrace(filepath.Join(runDir, TraceFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range trace {
		if ev.Event == EventEvaluationStarted || ev.Event == EventCheckCompleted {
			t.Fatalf("unauthorized evaluation appended trace event: %+v", ev)
		}
	}

	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
	if err != nil {
		t.Fatalf("authorized Evaluate: %v", err)
	}
	if results.Status != StatusCompleted || results.Summary.Passed != 3 || !results.CommandsAuthorized {
		t.Fatalf("unexpected results: %+v", results)
	}
	cmdResult := results.Checks[0]
	if cmdResult.Type != "command" || cmdResult.Status != CheckPassed || cmdResult.ExitCode == nil || *cmdResult.ExitCode != 0 {
		t.Fatalf("command result = %+v", cmdResult)
	}
	if _, err := os.Stat(filepath.Join(runDir, WorkspaceDirName, "created.txt")); err != nil {
		t.Fatalf("command did not run in workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(suite, "fixtures", "command-task", "created.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source fixture was modified by evaluation: %v", err)
	}
	if !equalStringMaps(sourceBefore, snapshotDir(t, filepath.Join(suite, "fixtures"))) {
		t.Fatal("source fixtures changed end to end")
	}
}

func TestPrepareRejectsInvalidSuiteUnknownTaskAndDuplicateRunID(t *testing.T) {
	suite := fileTaskSuite(t)
	runsDir := filepath.Join(t.TempDir(), "runs")
	fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	opts := PrepareOptions{
		SuitePath: suite,
		TaskID:    "file-task",
		RunsDir:   runsDir,
		RunID:     "run-fixed-one",
		Now:       func() time.Time { return fixed },
	}
	first, err := Prepare(opts)
	if err != nil {
		t.Fatalf("first Prepare: %v", err)
	}
	runDir := filepath.Join(runsDir, first.ID)
	runBytes, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(opts); !errors.Is(err, ErrRunExists) {
		t.Fatalf("expected ErrRunExists, got %v", err)
	}
	afterBytes, err := os.ReadFile(filepath.Join(runDir, RunFileName))
	if err != nil || !bytes.Equal(runBytes, afterBytes) {
		t.Fatalf("duplicate prepare modified existing run")
	}

	badSuite := t.TempDir()
	if err := os.WriteFile(filepath.Join(badSuite, "suite.yaml"), []byte("schema_version: 9\nid: bad\nname: Bad\ntasks: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	badRuns := filepath.Join(t.TempDir(), "runs")
	if _, err := Prepare(PrepareOptions{SuitePath: badSuite, TaskID: "x", RunsDir: badRuns}); !errors.Is(err, ErrSuiteInvalid) {
		t.Fatalf("expected ErrSuiteInvalid, got %v", err)
	}
	if names := runDirEntries(t, badRuns); len(names) != 0 {
		t.Fatalf("invalid suite left run directories: %v", names)
	}

	unknownRuns := filepath.Join(t.TempDir(), "runs")
	if _, err := Prepare(PrepareOptions{SuitePath: suite, TaskID: "nope", RunsDir: unknownRuns}); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}
	if names := runDirEntries(t, unknownRuns); len(names) != 0 {
		t.Fatalf("unknown task left run directories: %v", names)
	}
}

func TestPrepareFailureCleansUpNewRunDirectory(t *testing.T) {
	suite := fileTaskSuite(t)
	// Add a second fixture file so a small file-count limit fails mid-preparation.
	writeTestFile(t, suite, "fixtures/file-task/notes.txt", "notes\n")
	sourceBefore := snapshotDir(t, filepath.Join(suite, "fixtures"))
	runsDir := filepath.Join(t.TempDir(), "runs")
	limits := workspace.DefaultLimits()
	limits.MaxFiles = 1
	_, err := Prepare(PrepareOptions{SuitePath: suite, TaskID: "file-task", RunsDir: runsDir, Limits: limits})
	if !errors.Is(err, workspace.ErrLimit) {
		t.Fatalf("expected workspace.ErrLimit, got %v", err)
	}
	if names := runDirEntries(t, runsDir); len(names) != 0 {
		t.Fatalf("failed preparation left run directories: %v", names)
	}
	if !equalStringMaps(sourceBefore, snapshotDir(t, filepath.Join(suite, "fixtures"))) {
		t.Fatal("failed preparation modified fixture source")
	}
}

func TestEvaluateRejectsTamperedRunAndWorkspace(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(t *testing.T, suite, runDir string)
		isErr  func(error) bool
	}{
		{
			name: "changed workspace file",
			tamper: func(t *testing.T, _, runDir string) {
				writeTestFile(t, runDir, "workspace/stats.py", "tampered\n")
			},
			isErr: func(err error) bool { return errors.Is(err, ErrManifestMismatch) },
		},
		{
			name: "unexpected workspace file",
			tamper: func(t *testing.T, _, runDir string) {
				writeTestFile(t, runDir, "workspace/extra.txt", "extra\n")
			},
			isErr: func(err error) bool { return errors.Is(err, ErrManifestMismatch) },
		},
		{
			name: "missing workspace file",
			tamper: func(t *testing.T, _, runDir string) {
				if err := os.Remove(filepath.Join(runDir, "workspace", "stats.py")); err != nil {
					t.Fatal(err)
				}
			},
			isErr: func(err error) bool { return errors.Is(err, ErrManifestMismatch) },
		},
		{
			name: "tampered manifest content hash",
			tamper: func(t *testing.T, _, runDir string) {
				p := filepath.Join(runDir, ManifestFileName)
				data, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				// Replace first hex digit of content_hash with a different character.
				idx := bytes.Index(data, []byte(`"content_hash": "`))
				if idx < 0 {
					t.Fatal("content_hash not found")
				}
				pos := idx + len(`"content_hash": "`)
				if data[pos] == '0' {
					data[pos] = '1'
				} else {
					data[pos] = '0'
				}
				if err := os.WriteFile(p, data, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			isErr: func(err error) bool { return errors.Is(err, workspace.ErrManifest) },
		},
		{
			name: "tampered definition",
			tamper: func(t *testing.T, _, runDir string) {
				p := filepath.Join(runDir, DefinitionFileName)
				data, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, append(data, []byte("\n")...), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			isErr: func(err error) bool { return errors.Is(err, ErrDefinitionMismatch) },
		},
		{
			name: "corrupted run.json",
			tamper: func(t *testing.T, _, runDir string) {
				if err := os.WriteFile(filepath.Join(runDir, RunFileName), []byte("{"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			isErr: func(err error) bool { return errors.Is(err, ErrRunInvalid) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			suite := fileTaskSuite(t)
			_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
			tc.tamper(t, suite, runDir)
			_, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
			if err == nil || !tc.isErr(err) {
				t.Fatalf("expected matching error, got %v", err)
			}
			if _, statErr := os.Stat(filepath.Join(runDir, ResultsFileName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("rejected evaluation wrote results: %v", statErr)
			}
			if loaded, loadErr := LoadRun(runDir); loadErr == nil && loaded.Status != StatusReady {
				t.Fatalf("rejected evaluation changed status to %s", loaded.Status)
			}
		})
	}
}

func TestEvaluateContinuesAfterFailedCheck(t *testing.T) {
	suite := failedTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "failed-task", PrepareOptions{})
	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusCompleted {
		t.Fatalf("status = %s, want COMPLETED for completed evaluation with failed assertion", results.Status)
	}
	if results.Summary.Total != 2 || results.Summary.Failed != 1 || results.Summary.Passed != 1 {
		t.Fatalf("summary = %+v", results.Summary)
	}
	if results.Checks[0].Status != CheckFailed || results.Checks[1].Status != CheckPassed {
		t.Fatalf("checks = %+v", results.Checks)
	}
	r, err := LoadRun(runDir)
	if err != nil || r.Status != StatusCompleted {
		t.Fatalf("run = %+v, %v", r, err)
	}
}

func TestEvaluateTimeoutState(t *testing.T) {
	suite := timeoutTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "timeout-task", PrepareOptions{})
	start := time.Now()
	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
	if results.Status != StatusTimedOut || results.Summary.TimedOut != 1 || results.Summary.Skipped != 1 {
		t.Fatalf("results = %+v", results)
	}
	if results.Checks[0].Status != CheckTimedOut || results.Checks[1].Status != CheckSkipped {
		t.Fatalf("checks = %+v", results.Checks)
	}
	if !hasRunError(results.Errors, "evaluation_timed_out") {
		t.Fatalf("errors = %+v", results.Errors)
	}
	r, err := LoadRun(runDir)
	if err != nil || r.Status != StatusTimedOut || r.CompletedAt == nil {
		t.Fatalf("run = %+v, %v", r, err)
	}
}

func TestEvaluateCancellationState(t *testing.T) {
	suite := timeoutTaskSuite(t)
	// Use a task timeout large enough that only cancellation ends it.
	tasks := `  - id: timeout-task
    name: Timeout task
    category: bug_fix
    timeout_seconds: 30
    input:
      instructions: Wait.
    workspace:
      fixture: fixtures/timeout-task
    expected:
      outcomes:
        - done
    evaluation:
      checks:
        - name: slow command
          type: command
          argv:
` + yamlArgv(t, helperArgv(t, "sleep", "5000")) + `        - name: after cancel
          type: file_exists
          path: existing.txt
`
	suite = writeSuite(t, tasks)
	writeTestFile(t, suite, "fixtures/timeout-task/existing.txt", "present\n")
	_, runDir := prepareTestRun(t, suite, "timeout-task", PrepareOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	results, err := Evaluate(ctx, EvaluateOptions{RunDir: runDir, AllowCommands: true})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusCancelled {
		t.Fatalf("status = %s, want CANCELLED", results.Status)
	}
	if results.Checks[0].Status != CheckError || !strings.Contains(results.Checks[0].Error, "cancelled") {
		t.Fatalf("first check = %+v", results.Checks[0])
	}
	if results.Checks[1].Status != CheckSkipped || !strings.Contains(results.Checks[1].Message, "cancelled") {
		t.Fatalf("second check = %+v", results.Checks[1])
	}
	if !hasRunError(results.Errors, "evaluation_cancelled") {
		t.Fatalf("errors = %+v", results.Errors)
	}
	r, err := LoadRun(runDir)
	if err != nil || r.Status != StatusCancelled {
		t.Fatalf("run = %+v, %v", r, err)
	}
}

func TestEvaluateExecutionErrorFailsRun(t *testing.T) {
	suite := missingExecutableSuite(t)
	_, runDir := prepareTestRun(t, suite, "error-task", PrepareOptions{})
	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir, AllowCommands: true})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusFailed || results.Summary.Errors != 1 {
		t.Fatalf("results = %+v", results)
	}
	if results.Checks[0].Status != CheckError {
		t.Fatalf("check = %+v", results.Checks[0])
	}
	if !hasRunError(results.Errors, "check_error") {
		t.Fatalf("errors = %+v", results.Errors)
	}
	r, err := LoadRun(runDir)
	if err != nil || r.Status != StatusFailed {
		t.Fatalf("run = %+v, %v", r, err)
	}
}

func TestPrepareAndEvaluateWithoutFixture(t *testing.T) {
	suite := noFixtureSuite(t)
	r, runDir := prepareTestRun(t, suite, "no-fixture", PrepareOptions{})
	if r.Workspace.SourceFixture != "" || r.Workspace.FileCount != 0 || r.Workspace.TotalBytes != 0 {
		t.Fatalf("workspace info = %+v", r.Workspace)
	}
	manifest, err := workspace.ReadManifest(filepath.Join(runDir, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.FileCount != 0 || len(manifest.Files) != 0 {
		t.Fatalf("manifest = %+v", manifest)
	}
	results, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if results.Status != StatusCompleted || results.Summary.Failed != 1 {
		t.Fatalf("results = %+v", results)
	}
}

func hasRunError(errs []RunError, code string) bool {
	for _, e := range errs {
		if e.Code == code {
			return true
		}
	}
	return false
}

func TestEvaluateRejectsTamperedRunPathFields(t *testing.T) {
	cases := map[string]func(*Run){
		"workspace directory": func(r *Run) { r.Workspace.Directory = "nested/workspace" },
		"workspace manifest":  func(r *Run) { r.Workspace.ManifestFile = "nested/manifest.json" },
		"source fixture":      func(r *Run) { r.Workspace.SourceFixture = "../outside" },
		"definition file":     func(r *Run) { r.Files.Definition = "nested/definition.json" },
		"manifest file":       func(r *Run) { r.Files.Manifest = "nested/manifest.json" },
		"results file":        func(r *Run) { r.Files.Results = "nested/results.json" },
		"trace file":          func(r *Run) { r.Files.Trace = "nested/trace.jsonl" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			suite := fileTaskSuite(t)
			_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
			r, err := LoadRun(runDir)
			if err != nil {
				t.Fatal(err)
			}
			mutate(r)
			data, err := marshalJSON(*r)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(runDir, RunFileName), data, 0o644); err != nil {
				t.Fatal(err)
			}
			before := snapshotDir(t, runDir)
			if _, err := Evaluate(context.Background(), EvaluateOptions{RunDir: runDir}); !errors.Is(err, ErrRunInvalid) {
				t.Fatalf("Evaluate error = %v, want ErrRunInvalid", err)
			}
			after := snapshotDir(t, runDir)
			if !equalStringMaps(before, after) {
				t.Fatalf("rejected tampered run changed the run directory:\nbefore=%v\nafter=%v", before, after)
			}
			if _, err := os.Stat(filepath.Join(runDir, "nested")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("tampered path created nested directory: %v", err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(runDir), "outside")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("tampered path escaped the run directory: %v", err)
			}
		})
	}
}
