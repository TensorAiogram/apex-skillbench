package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

// TestCLIHelperProcess is a controlled local executable for authorized command
// tests. It is inert during normal test runs (no "--" marker).
func TestCLIHelperProcess(t *testing.T) {
	marker := -1
	for i, a := range os.Args {
		if a == "--" {
			marker = i
			break
		}
	}
	if marker < 0 || marker+2 >= len(os.Args) {
		return
	}
	if os.Args[marker+1] == "write" {
		if err := os.WriteFile(os.Args[marker+2], []byte(os.Args[marker+3]), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(2)
}

func cliHelperArgv(t *testing.T, args ...string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{exe, "-test.run=TestCLIHelperProcess", "--"}, args...)
}

func writeCLIFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func cliSuiteYAML(t *testing.T, workDir string, tasks string) string {
	t.Helper()
	dir := filepath.Join(workDir, "suite")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := `schema_version: 1
id: cli-exec-suite
name: CLI exec suite
version: "0.2.0"
tasks:
` + tasks
	if err := os.WriteFile(filepath.Join(dir, "suite.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func cliFileSuite(t *testing.T, workDir string) string {
	suite := cliSuiteYAML(t, workDir, `  - id: file-task
    name: File task
    category: bug_fix
    input:
      instructions: Check the fixture.
    workspace:
      fixture: fixtures/file-task
    expected:
      outcomes:
        - ready
    evaluation:
      checks:
        - name: exists
          type: file_exists
          path: input.txt
        - name: contains
          type: file_contains
          path: input.txt
          text: seed
`)
	writeCLIFile(t, suite, "fixtures/file-task/input.txt", "seed\n")
	return suite
}

func cliCommandSuite(t *testing.T, workDir string) string {
	argv := cliHelperArgv(t, "write", "created.txt", "hello")
	var b strings.Builder
	for _, a := range argv {
		b.WriteString("            - ")
		b.WriteString(strconv.Quote(a))
		b.WriteString("\n")
	}
	suite := cliSuiteYAML(t, workDir, `  - id: command-task
    name: Command task
    category: bug_fix
    timeout_seconds: 10
    input:
      instructions: Create a file.
    workspace:
      fixture: fixtures/command-task
    expected:
      outcomes:
        - created
    evaluation:
      checks:
        - name: create file
          type: command
          argv:
`+b.String()+`        - name: created exists
          type: file_exists
          path: created.txt
`)
	writeCLIFile(t, suite, "fixtures/command-task/input.txt", "seed\n")
	return suite
}

func cliFailedSuite(t *testing.T, workDir string) string {
	suite := cliSuiteYAML(t, workDir, `  - id: failing-task
    name: Failing task
    category: bug_fix
    input:
      instructions: Check files.
    workspace:
      fixture: fixtures/failing-task
    expected:
      outcomes:
        - present
    evaluation:
      checks:
        - name: missing
          type: file_exists
          path: absent.txt
        - name: present
          type: file_exists
          path: present.txt
`)
	writeCLIFile(t, suite, "fixtures/failing-task/present.txt", "yes\n")
	return suite
}

func prepareCLI(t *testing.T, workDir, suitePath, task string) *runner.Run {
	t.Helper()
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "prepare", suitePath, "--task", task)
	if code != core.ExitOK {
		t.Fatalf("prepare exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	runID := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Run ID:") {
			runID = strings.TrimSpace(strings.TrimPrefix(line, "Run ID:"))
		}
	}
	if runID == "" {
		t.Fatalf("prepare output did not include Run ID:\n%s", out)
	}
	runDir := filepath.Join(workDir, ".apex", "runs", runID)
	r, err := runner.LoadRun(runDir)
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	return r
}

func TestBenchmarkPrepareSuccessTextAndJSON(t *testing.T) {
	workDir := t.TempDir()
	cliFileSuite(t, workDir)
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "prepare", "suite", "--task", "file-task")
	if code != core.ExitOK {
		t.Fatalf("exit = %d; stderr=%q", code, errOut)
	}
	for _, want := range []string{"Run ID:", "Status:       READY", "Task:         file-task", "Run path:", "Workspace:", "did not execute any benchmark commands"} {
		if !strings.Contains(out, want) {
			t.Errorf("prepare output missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, filepath.Join(".apex", "runs")) && !strings.Contains(out, filepath.Join(workDir, ".apex", "runs")) {
		t.Errorf("prepare output missing runs path:\n%s", out)
	}
	entries, err := os.ReadDir(filepath.Join(workDir, ".apex", "runs"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one run directory: %v, entries=%v", err, entries)
	}
	r, err := runner.LoadRun(filepath.Join(workDir, ".apex", "runs", entries[0].Name()))
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if r.Status != runner.StatusReady || r.TaskID != "file-task" {
		t.Fatalf("run = %+v", r)
	}

	jsonWork := t.TempDir()
	suiteJSON := cliFileSuite(t, jsonWork)
	code, out, errOut = runBenchCLI(t, jsonWork, "benchmark", "prepare", suiteJSON, "--task", "file-task", "--json")
	if code != core.ExitOK {
		t.Fatalf("json exit = %d; stderr=%q", code, errOut)
	}
	var decoded runner.Run
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("prepare JSON invalid: %v\n%s", err, out)
	}
	if decoded.Status != runner.StatusReady || decoded.TaskID != "file-task" || decoded.SchemaVersion != runner.RunSchemaVersion {
		t.Fatalf("decoded run = %+v", decoded)
	}
	if decoded.Workspace.Directory != runner.WorkspaceDirName || strings.Contains(decoded.Workspace.Directory, jsonWork) {
		t.Fatalf("run metadata should use relative workspace paths: %+v", decoded.Workspace)
	}
}

func TestBenchmarkPrepareTwoRunsDoNotCollide(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")
	if first.ID == second.ID {
		t.Fatalf("two preparations reused run id %s", first.ID)
	}
	entries, err := os.ReadDir(filepath.Join(workDir, ".apex", "runs"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected two run directories, got %v (%v)", entries, err)
	}
}

func TestBenchmarkPrepareUsesProjectConfig(t *testing.T) {
	workDir := t.TempDir()
	writeCLIFile(t, workDir, ".apex/config.yaml", "schema_version: 1\nrunner:\n  timeout_seconds: 7\n  max_output_bytes: 1234\n")
	suite := cliFileSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "file-task")
	if r.Execution.TimeoutSeconds != 7 || r.Execution.MaxOutputBytes != 1234 {
		t.Fatalf("execution config = %+v", r.Execution)
	}
}

func TestBenchmarkPrepareNeverExecutesCommands(t *testing.T) {
	workDir := t.TempDir()
	suite := cliCommandSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "command-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	if _, err := os.Stat(filepath.Join(runDir, runner.WorkspaceDirName, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("prepare executed command check: %v", err)
	}
	if _, err := os.Stat(filepath.Join(suite, "fixtures", "command-task", "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("prepare modified source fixture: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.ResultsFileName)); !os.IsNotExist(err) {
		t.Fatalf("prepare created results.json: %v", err)
	}
}

func TestBenchmarkPrepareErrors(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	badSuite := filepath.Join(workDir, "bad-suite")
	if err := os.MkdirAll(badSuite, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badSuite, "suite.yaml"), []byte("schema_version: 9\nid: bad\nname: Bad\ntasks: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
		code int
	}{
		{"invalid suite", []string{"benchmark", "prepare", badSuite, "--task", "x"}, core.ExitFailure},
		{"unknown task", []string{"benchmark", "prepare", suite, "--task", "nope"}, core.ExitFailure},
		{"missing task flag", []string{"benchmark", "prepare", suite}, core.ExitUsage},
		{"missing path", []string{"benchmark", "prepare", "--task", "file-task"}, core.ExitUsage},
		{"missing value", []string{"benchmark", "prepare", suite, "--task"}, core.ExitUsage},
		{"duplicate task", []string{"benchmark", "prepare", suite, "--task", "file-task", "--task", "x"}, core.ExitUsage},
		{"unknown flag", []string{"benchmark", "prepare", suite, "--allow-commands", "--task", "file-task"}, core.ExitUsage},
		{"two paths", []string{"benchmark", "prepare", suite, suite, "--task", "file-task"}, core.ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runBenchCLI(t, workDir, tc.args...)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, tc.code, out, errOut)
			}
		})
	}
	code, out, _ := runBenchCLI(t, workDir, "benchmark", "prepare", "-h")
	if code != core.ExitOK || !strings.Contains(out, "apex benchmark prepare") {
		t.Fatalf("prepare help: code=%d out=%q", code, out)
	}
	entries, _ := os.ReadDir(filepath.Join(workDir, ".apex", "runs"))
	if len(entries) != 0 {
		t.Fatalf("failed prepares left run directories: %v", entries)
	}
}

func TestBenchmarkEvaluateRefusesUnauthorizedCommands(t *testing.T) {
	workDir := t.TempDir()
	suite := cliCommandSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "command-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir)
	if code != core.ExitFailure {
		t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, core.ExitFailure, out, errOut)
	}
	if !strings.Contains(errOut, "refusing to evaluate") || !strings.Contains(errOut, "--allow-commands") {
		t.Fatalf("stderr does not clearly refuse command checks: %q", errOut)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.ResultsFileName)); !os.IsNotExist(err) {
		t.Fatalf("refused evaluation wrote results: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.WorkspaceDirName, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("refused evaluation executed command: %v", err)
	}
	reloaded, err := runner.LoadRun(runDir)
	if err != nil || reloaded.Status != runner.StatusReady {
		t.Fatalf("refused evaluation changed run: %+v (%v)", reloaded, err)
	}
}

func TestBenchmarkEvaluateAuthorizedCommands(t *testing.T) {
	workDir := t.TempDir()
	suite := cliCommandSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "command-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--allow-commands")
	if code != core.ExitOK {
		t.Fatalf("exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, "WARNING") || !strings.Contains(errOut, "NOT a security sandbox") {
		t.Fatalf("missing prominent warning on stderr: %q", errOut)
	}
	for _, want := range []string{"Status:   COMPLETED", "PASSED", "create file", "Summary: 2 total, 2 passed", "without sandboxing"} {
		if !strings.Contains(out, want) {
			t.Errorf("evaluate output missing %q:\n%s", want, out)
		}
	}
	resultsData, err := os.ReadFile(filepath.Join(runDir, runner.ResultsFileName))
	if err != nil {
		t.Fatalf("results.json missing: %v", err)
	}
	var results runner.Results
	if err := json.Unmarshal(resultsData, &results); err != nil {
		t.Fatalf("results.json invalid: %v", err)
	}
	if results.Status != runner.StatusCompleted || results.Summary.Passed != 2 || !results.CommandsAuthorized {
		t.Fatalf("results = %+v", results)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.WorkspaceDirName, "created.txt")); err != nil {
		t.Fatalf("authorized command did not run in workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(suite, "fixtures", "command-task", "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("source fixture was modified: %v", err)
	}
	reloaded, err := runner.LoadRun(runDir)
	if err != nil || reloaded.Status != runner.StatusCompleted {
		t.Fatalf("final run = %+v (%v)", reloaded, err)
	}
}

func TestBenchmarkEvaluateJSON(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "file-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", filepath.Join(runDir, runner.RunFileName), "--json")
	if code != core.ExitOK {
		t.Fatalf("exit = %d; stderr=%q", code, errOut)
	}
	var results runner.Results
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("evaluate JSON invalid: %v\n%s", err, out)
	}
	if results.SchemaVersion != runner.ResultsSchemaVersion || results.Status != runner.StatusCompleted || results.Summary.Passed != 2 {
		t.Fatalf("results = %+v", results)
	}
}

func TestBenchmarkEvaluateFailedCheckExitsOne(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFailedSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "failing-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir)
	if code != core.ExitFailure {
		t.Fatalf("exit = %d, want %d; stderr=%q", code, core.ExitFailure, errOut)
	}
	if !strings.Contains(out, "FAILED") || !strings.Contains(out, "Summary: 2 total, 1 passed, 1 failed") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.ResultsFileName)); err != nil {
		t.Fatalf("results should be persisted: %v", err)
	}
}

func TestBenchmarkEvaluateRejectsTamperedWorkspace(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "file-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	writeCLIFile(t, runDir, "workspace/input.txt", "tampered\n")
	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir)
	if code != core.ExitFailure {
		t.Fatalf("exit = %d, want %d", code, core.ExitFailure)
	}
	if !strings.Contains(errOut, "workspace verification failed") {
		t.Fatalf("stderr = %q", errOut)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.ResultsFileName)); !os.IsNotExist(err) {
		t.Fatalf("tampered evaluation wrote results: %v", err)
	}
}

func TestBenchmarkEvaluateUsageAndHelp(t *testing.T) {
	workDir := t.TempDir()
	for _, args := range [][]string{
		{"benchmark", "evaluate"},
		{"benchmark", "evaluate", "x", "y"},
		{"benchmark", "evaluate", "--bogus", "x"},
	} {
		code, _, _ := runBenchCLI(t, workDir, args...)
		if code != core.ExitUsage {
			t.Errorf("args %v: exit = %d, want %d", args, code, core.ExitUsage)
		}
	}
	code, out, _ := runBenchCLI(t, workDir, "benchmark", "evaluate", "-h")
	if code != core.ExitOK || !strings.Contains(out, "apex benchmark evaluate") {
		t.Fatalf("evaluate help: code=%d out=%q", code, out)
	}
	code, _, _ = runBenchCLI(t, workDir, "benchmark", "evaluate", filepath.Join(workDir, "missing-run"))
	if code != core.ExitFailure {
		t.Fatalf("missing run exit = %d, want %d", code, core.ExitFailure)
	}
}

func markCLIRunEvaluating(t *testing.T, runDir string) {
	t.Helper()
	r, err := runner.LoadRun(runDir)
	if err != nil {
		t.Fatalf("LoadRun: %v", err)
	}
	if err := r.TransitionAt(runner.StatusEvaluating, time.Now().UTC()); err != nil {
		t.Fatalf("transition to EVALUATING: %v", err)
	}
	if err := runner.SaveRun(runDir, *r); err != nil {
		t.Fatalf("SaveRun: %v", err)
	}
}

func TestBenchmarkRecoverInterruptedRun(t *testing.T) {
	workDir := t.TempDir()
	suite := cliCommandSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "command-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	markCLIRunEvaluating(t, runDir)
	partial := []byte(`{"partial":true}`)
	if err := os.WriteFile(filepath.Join(runDir, runner.ResultsFileName), partial, 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "recover", runDir)
	if code != core.ExitOK {
		t.Fatalf("recover exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	for _, want := range []string{"Run ID:", "Status:   FAILED", "evaluation_interrupted", "did not execute checks"} {
		if !strings.Contains(out, want) {
			t.Errorf("recover output missing %q:\n%s", want, out)
		}
	}
	gotResults, err := os.ReadFile(filepath.Join(runDir, runner.ResultsFileName))
	if err != nil || string(gotResults) != string(partial) {
		t.Fatalf("recover altered partial results: %q (%v)", gotResults, err)
	}
	reloaded, err := runner.LoadRun(runDir)
	if err != nil || reloaded.Status != runner.StatusFailed {
		t.Fatalf("recovered run = %+v (%v)", reloaded, err)
	}
	foundCode := false
	for _, e := range reloaded.Errors {
		if e.Code == "evaluation_interrupted" {
			foundCode = true
		}
	}
	if !foundCode {
		t.Fatalf("recovery missing evaluation_interrupted error: %+v", reloaded.Errors)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.WorkspaceDirName, "created.txt")); !os.IsNotExist(err) {
		t.Fatalf("recover executed command checks: %v", err)
	}

	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "recover", runDir)
	if code != core.ExitFailure || !strings.Contains(errOut, "not an interrupted evaluation") {
		t.Fatalf("second recover: exit=%d stderr=%q", code, errOut)
	}

	ready := prepareCLI(t, workDir, cliFileSuite(t, t.TempDir()), "file-task")
	readyDir := filepath.Join(workDir, ".apex", "runs", ready.ID)
	code, _, _ = runBenchCLI(t, workDir, "benchmark", "recover", readyDir)
	if code != core.ExitFailure {
		t.Fatalf("recover on READY run exit = %d, want %d", code, core.ExitFailure)
	}

	jsonRun := prepareCLI(t, workDir, suite, "command-task")
	jsonDir := filepath.Join(workDir, ".apex", "runs", jsonRun.ID)
	markCLIRunEvaluating(t, jsonDir)
	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "recover", filepath.Join(jsonDir, runner.RunFileName), "--json")
	if code != core.ExitOK {
		t.Fatalf("recover --json exit = %d; stderr=%q", code, errOut)
	}
	var recovered runner.Run
	if err := json.Unmarshal([]byte(out), &recovered); err != nil {
		t.Fatalf("recover JSON invalid: %v\n%s", err, out)
	}
	if recovered.SchemaVersion != runner.RunSchemaVersion || recovered.Status != runner.StatusFailed {
		t.Fatalf("recover JSON run = %+v", recovered)
	}
}

func TestBenchmarkRecoverUsageAndHelp(t *testing.T) {
	workDir := t.TempDir()
	for _, args := range [][]string{
		{"benchmark", "recover"},
		{"benchmark", "recover", "x", "y"},
		{"benchmark", "recover", "--allow-commands", "x"},
	} {
		code, _, _ := runBenchCLI(t, workDir, args...)
		if code != core.ExitUsage {
			t.Errorf("args %v: exit = %d, want %d", args, code, core.ExitUsage)
		}
	}
	code, out, _ := runBenchCLI(t, workDir, "benchmark", "recover", "-h")
	if code != core.ExitOK || !strings.Contains(out, "apex benchmark recover") {
		t.Fatalf("recover help: code=%d out=%q", code, out)
	}
	code, _, _ = runBenchCLI(t, workDir, "benchmark", "recover", filepath.Join(workDir, "missing-run"))
	if code != core.ExitFailure {
		t.Fatalf("missing run exit = %d, want %d", code, core.ExitFailure)
	}
}
