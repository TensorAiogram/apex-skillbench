package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

const cliAgentEvents = `{"type":"step_start","sessionID":"ses_cli","part":{"type":"step-start"}}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"fixed the task"}}
{"type":"step_finish","sessionID":"ses_cli","part":{"reason":"stop","cost":0.1,"tokens":{"input":5,"output":7,"reasoning":0,"cache":{"read":0,"write":0}}}}
`

func cliAgentSuite(t *testing.T, workDir string) string {
	t.Helper()
	argv := cliHelperArgv(t, "write", "checked.txt", "checked")
	var argvYAML strings.Builder
	for _, a := range argv {
		argvYAML.WriteString("            - ")
		argvYAML.WriteString(strconv.Quote(a))
		argvYAML.WriteString("\n")
	}
	suite := cliSuiteYAML(t, workDir, `  - id: agent-task
    name: Agent task
    category: bug_fix
    timeout_seconds: 30
    input:
      instructions: Fix starter.py.
    workspace:
      fixture: fixtures/agent-task
    agent:
      prompt: |
        Fix starter.py so it contains fixed.
    expected:
      outcomes:
        - starter.py contains fixed
    evaluation:
      checks:
        - name: starter fixed
          type: file_contains
          path: starter.py
          text: fixed
        - name: command runs in submission
          type: command
          argv:
`+argvYAML.String()+`        - name: checked exists
          type: file_exists
          path: checked.txt
`)
	writeCLIFile(t, suite, "fixtures/agent-task/starter.py", "broken\n")
	return suite
}

func writeFakeOpencodeCLI(t *testing.T, events string, modifySubmission bool) (bin, probeDir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake OpenCode executable uses a POSIX shell script")
	}
	probeDir = t.TempDir()
	eventsPath := filepath.Join(probeDir, "events.jsonl")
	if err := os.WriteFile(eventsPath, []byte(events), 0o644); err != nil {
		t.Fatal(err)
	}
	writeBody := ""
	if modifySubmission {
		writeBody = "  printf 'fixed\\n' > starter.py\n"
	}
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  printf 'opencode v2.6.7\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"run\" ] && [ \"$2\" = \"--help\" ]; then\n" +
		"  printf 'Usage: opencode run [--format json] [--model model] [--agent agent] [--standalone]\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"run\" ]; then\n" +
		"  pwd > " + shellQuoteCLI(filepath.Join(probeDir, "cwd.txt")) + "\n" +
		"  : > " + shellQuoteCLI(filepath.Join(probeDir, "argv.txt")) + "\n" +
		"  for a in \"$@\"; do printf '%s\\0' \"$a\" >> " + shellQuoteCLI(filepath.Join(probeDir, "argv.txt")) + "; done\n" +
		"  cp \"$OPENCODE_CONFIG\" " + shellQuoteCLI(filepath.Join(probeDir, "profile.json")) + "\n" +
		"  printf ran > " + shellQuoteCLI(filepath.Join(probeDir, "invoked.txt")) + "\n" +
		writeBody +
		"  cat " + shellQuoteCLI(eventsPath) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 99\n"
	bin = filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, probeDir
}

func shellQuoteCLI(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func TestBenchmarkAgentRunRequiresExplicitAuthorization(t *testing.T) {
	workDir := t.TempDir()
	suite := cliAgentSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "agent-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	bin, probeDir := writeFakeOpencodeCLI(t, cliAgentEvents, true)

	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "agent-run", runDir, "--adapter", "opencode", "--opencode-bin", bin)
	if code != core.ExitFailure {
		t.Fatalf("unauthorized agent-run exit = %d, want %d; stderr=%q", code, core.ExitFailure, errOut)
	}
	if !strings.Contains(errOut, "--allow-agent-execution") || !strings.Contains(errOut, "not a sandbox") {
		t.Fatalf("unauthorized error message = %q", errOut)
	}
	if _, err := os.Stat(filepath.Join(probeDir, "invoked.txt")); !os.IsNotExist(err) {
		t.Fatalf("unauthorized agent-run invoked OpenCode: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.AgentResultFileName)); !os.IsNotExist(err) {
		t.Fatalf("unauthorized agent-run wrote result: %v", err)
	}
	loaded, err := runner.LoadRun(runDir)
	if err != nil || loaded.AgentState != nil {
		t.Fatalf("unauthorized agent-run changed run: %+v (%v)", loaded, err)
	}
}

func TestBenchmarkAgentRunSuccessAndEvaluateSubmission(t *testing.T) {
	workDir := t.TempDir()
	suite := cliAgentSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "agent-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	bin, probeDir := writeFakeOpencodeCLI(t, cliAgentEvents, true)
	skillDir := filepath.Join(workDir, "skills", "helper-skill")
	writeCLIFile(t, skillDir, "SKILL.md", "---\nname: helper-skill\ndescription: Helper skill.\n---\nbody\n")

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "agent-run", runDir,
		"--adapter", "opencode", "--allow-agent-execution",
		"--model", "fake/model", "--agent", "custom-profile",
		"--skill", filepath.Join("skills", "helper-skill"),
		"--opencode-bin", bin, "--json")
	if code != core.ExitOK {
		t.Fatalf("agent-run exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, "WARNING") || !strings.Contains(errOut, "NOT sandboxed") {
		t.Fatalf("agent-run warning missing: %q", errOut)
	}
	var res agent.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("agent-run JSON invalid: %v\n%s", err, out)
	}
	if res.Status != agent.StatusCompleted || res.Adapter.ID != "opencode" || res.Adapter.Version != "2.6.7" ||
		res.FinalResponse != "fixed the task" || res.SessionID != "ses_cli" || res.RequestedModel != "fake/model" {
		t.Fatalf("agent result = %+v", res)
	}
	if len(res.Skills) != 1 || res.Skills[0].ID != "helper-skill" || !res.Skills[0].Available ||
		res.Skills[0].Invocation != agent.InvocationUnknown {
		t.Fatalf("skills = %+v", res.Skills)
	}
	if res.Usage == nil || res.Usage.InputTokens != 5 || res.Usage.OutputTokens != 7 {
		t.Fatalf("usage = %+v", res.Usage)
	}
	argvData, err := os.ReadFile(filepath.Join(probeDir, "argv.txt"))
	if err != nil {
		t.Fatalf("argv log: %v", err)
	}
	argv := strings.Split(strings.TrimSuffix(string(argvData), "\x00"), "\x00")
	wantArgv := []string{"run", "--format", "json", "--agent", "custom-profile", "--standalone", "--model", "fake/model", "--", "Fix starter.py so it contains fixed.\n"}
	if len(argv) != len(wantArgv) {
		t.Fatalf("argv = %q, want %q", argv, wantArgv)
	}
	for i := range wantArgv {
		if argv[i] != wantArgv[i] {
			t.Fatalf("argv[%d] = %q, want %q (argv=%q)", i, argv[i], wantArgv[i], argv)
		}
	}
	cwdData, err := os.ReadFile(filepath.Join(probeDir, "cwd.txt"))
	if err != nil {
		t.Fatal(err)
	}
	gotCwd, _ := filepath.EvalSymlinks(strings.TrimSpace(string(cwdData)))
	wantCwd, _ := filepath.EvalSymlinks(filepath.Join(runDir, runner.SubmissionDirName))
	if gotCwd != wantCwd {
		t.Fatalf("adapter cwd = %q, want submission %q", gotCwd, wantCwd)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.SubmissionDirName, ".opencode", "skills", "helper-skill", "SKILL.md")); err != nil {
		t.Fatalf("skill was not mounted in submission: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.AgentResultFileName)); err != nil {
		t.Fatalf("agent-result.json missing: %v", err)
	}
	loaded, err := runner.LoadRun(runDir)
	if err != nil || loaded.AgentState == nil || loaded.AgentState.Status != runner.AgentCompleted {
		t.Fatalf("run after agent = %+v (%v)", loaded, err)
	}

	// A second agent-run is refused and does not invoke the adapter again.
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "agent-run", runDir,
		"--adapter", "opencode", "--allow-agent-execution", "--opencode-bin", bin)
	if code != core.ExitFailure || !strings.Contains(errOut, "already") {
		t.Fatalf("rerun exit=%d stderr=%q", code, errOut)
	}

	// Evaluation still requires explicit command authorization, then evaluates
	// submission/ rather than the immutable workspace copy.
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "evaluate", runDir)
	if code != core.ExitFailure || !strings.Contains(errOut, "--allow-commands") {
		t.Fatalf("evaluate without authorization exit=%d stderr=%q", code, errOut)
	}
	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--allow-commands")
	if code != core.ExitOK {
		t.Fatalf("evaluate exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	if !strings.Contains(out, "Summary: 3 total, 3 passed") {
		t.Fatalf("evaluate output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.SubmissionDirName, "checked.txt")); err != nil {
		t.Fatalf("command did not run in submission: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.WorkspaceDirName, "checked.txt")); !os.IsNotExist(err) {
		t.Fatalf("command modified immutable workspace: %v", err)
	}
}

func TestBenchmarkAgentRunTextOutputAndFailureExit(t *testing.T) {
	workDir := t.TempDir()
	suite := cliAgentSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "agent-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	bin, _ := writeFakeOpencodeCLI(t, cliAgentEvents, true)
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "agent-run", runDir,
		"--adapter", "opencode", "--allow-agent-execution", "--opencode-bin", bin)
	if code != core.ExitOK {
		t.Fatalf("agent-run exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	for _, want := range []string{"Agent status:  COMPLETED", "Adapter:       opencode 2.6.7", "Requested model: -", "Resolved model:  -", "final response", "fixed the task", "not sandboxed"} {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(want)) {
			t.Errorf("agent-run text output missing %q:\n%s", want, out)
		}
	}

	failEvents := `{"type":"error","error":{"message":"model not found"}}` + "\n"
	failWork := t.TempDir()
	failSuite := cliAgentSuite(t, failWork)
	failRun := prepareCLI(t, failWork, failSuite, "agent-task")
	failRunDir := filepath.Join(failWork, ".apex", "runs", failRun.ID)
	failBin, _ := writeFakeOpencodeCLI(t, failEvents, false)
	code, out, errOut = runBenchCLI(t, failWork, "benchmark", "agent-run", failRunDir,
		"--adapter", "opencode", "--allow-agent-execution", "--opencode-bin", failBin)
	if code != core.ExitFailure {
		t.Fatalf("failed agent-run exit = %d, want %d; stdout=%q stderr=%q", code, core.ExitFailure, out, errOut)
	}
	loaded, err := runner.LoadRun(failRunDir)
	if err != nil || loaded.AgentState == nil || loaded.AgentState.Status != runner.AgentFailed {
		t.Fatalf("failed run state = %+v (%v)", loaded, err)
	}
	persisted, err := runner.LoadAgentResult(failRunDir, *loaded)
	if err != nil || persisted.Status != agent.StatusFailed || persisted.Error == nil || persisted.Error.Code != "provider_not_configured" {
		t.Fatalf("persisted failure = %+v (%v)", persisted, err)
	}
	if _, err := os.Stat(filepath.Join(failRunDir, runner.SubmissionDirName, "starter.py")); err != nil {
		t.Fatal(err)
	}
}

func TestBenchmarkAgentRunUsageAndHelp(t *testing.T) {
	workDir := t.TempDir()
	for _, args := range [][]string{
		{"benchmark", "agent-run"},
		{"benchmark", "agent-run", "x", "y"},
		{"benchmark", "agent-run", "x"},
		{"benchmark", "agent-run", "x", "--adapter"},
		{"benchmark", "agent-run", "x", "--adapter", "other", "--allow-agent-execution"},
		{"benchmark", "agent-run", "x", "--adapter", "opencode", "--bogus", "--allow-agent-execution"},
		{"benchmark", "agent-run", "x", "--adapter", "opencode", "--adapter", "opencode", "--allow-agent-execution"},
		{"benchmark", "agent-run", "x", "--adapter", "opencode", "--model", "a", "--model", "b", "--allow-agent-execution"},
		{"benchmark", "agent-run", "x", "--adapter", "opencode", "--skill", "", "--allow-agent-execution"},
	} {
		code, _, _ := runBenchCLI(t, workDir, args...)
		if code != core.ExitUsage {
			t.Errorf("args %v: exit = %d, want %d", args, code, core.ExitUsage)
		}
	}
	code, out, _ := runBenchCLI(t, workDir, "benchmark", "agent-run", "-h")
	if code != core.ExitOK || !strings.Contains(out, "apex benchmark agent-run") || !strings.Contains(out, "--allow-agent-execution") {
		t.Fatalf("agent-run help: code=%d out=%q", code, out)
	}
}

func TestBenchmarkRecoverInterruptedAgentExecution(t *testing.T) {
	workDir := t.TempDir()
	suite := cliAgentSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "agent-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	r.AgentState = &runner.AgentState{
		Status:     runner.AgentRunning,
		Adapter:    "opencode",
		StartedAt:  time.Now().UTC(),
		ResultFile: runner.AgentResultFileName,
	}
	if err := runner.SaveRun(runDir, *r); err != nil {
		t.Fatal(err)
	}
	partial := []byte(`{"partial":`)
	if err := os.WriteFile(filepath.Join(runDir, runner.SubmissionDirName, "partial.txt"), []byte("work"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, runner.AgentResultFileName), partial, 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "recover", runDir)
	if code != core.ExitOK {
		t.Fatalf("recover exit = %d; stdout=%q stderr=%q", code, out, errOut)
	}
	if !strings.Contains(out, "Status:   FAILED") || !strings.Contains(out, "agent_execution_interrupted") {
		t.Fatalf("recover output:\n%s", out)
	}
	loaded, err := runner.LoadRun(runDir)
	if err != nil || loaded.Status != runner.StatusFailed || loaded.AgentState == nil ||
		loaded.AgentState.Status != runner.AgentFailed || loaded.AgentState.Error == nil ||
		loaded.AgentState.Error.Code != "agent_execution_interrupted" {
		t.Fatalf("recovered run = %+v (%v)", loaded, err)
	}
	gotPartial, err := os.ReadFile(filepath.Join(runDir, runner.AgentResultFileName))
	if err != nil || string(gotPartial) != string(partial) {
		t.Fatalf("recover altered partial result: %q (%v)", gotPartial, err)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.SubmissionDirName, "partial.txt")); err != nil {
		t.Fatalf("recover discarded partial submission: %v", err)
	}
}
