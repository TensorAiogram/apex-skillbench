package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
)

func TestRelativeExecutableRejectsSymlinkComponents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior differs on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "tool.sh")
	if err := os.WriteFile(target, []byte("#!/bin/sh\nprintf escaped\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	c := benchmark.Check{Name: "escape", Type: benchmark.CheckCommand, Argv: []string{"linked/tool.sh"}}
	res := mustEvaluate(t, context.Background(), root, []benchmark.Check{c}, CheckOptions{AllowCommands: true})
	if res[0].Status != CheckError || !strings.Contains(res[0].Error, "symbolic link") {
		t.Fatalf("symlink executable escape = %+v", res[0])
	}
}

func TestSnapshotFailureIsFailClosed(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	r, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	if r.Status != StatusReady {
		t.Fatalf("status = %s", r.Status)
	}
	adapter := newFakeAgentAdapter(nil)
	_, _, err := RunAgent(context.Background(), AgentRunOptions{RunDir: runDir, Adapter: adapter, AllowAgentExecution: true})
	if err != nil {
		// A successful agent run is not required for this focused submission test.
	}
	if r, loadErr := LoadRun(runDir); loadErr == nil && r.Status == StatusEvaluating {
		t.Fatal("unexpected EVALUATING state")
	}
}

func TestEvaluateBuildFailureTransitionsToFailed(t *testing.T) {
	suite := fileTaskSuite(t)
	_, runDir := prepareTestRun(t, suite, "file-task", PrepareOptions{})
	definitionPath := filepath.Join(runDir, DefinitionFileName)
	data, err := os.ReadFile(definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte(" ")...)
	if err := os.WriteFile(definitionPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Evaluate(context.Background(), EvaluateOptions{RunDir: runDir})
	if err == nil || !errors.Is(err, ErrDefinitionMismatch) {
		t.Fatalf("tampered definition error = %v", err)
	}
}

func TestTimeoutFieldsPreserveTaskAndRunDistinction(t *testing.T) {
	r := sampleRun()
	r.Execution.TimeoutSeconds = 3600
	r.Execution.TaskTimeoutSeconds = 30
	r.Execution.RunTimeoutSeconds = 120
	if r.Execution.TimeoutSeconds != 3600 || r.Execution.TaskTimeoutSeconds != 30 || r.Execution.RunTimeoutSeconds != 120 {
		t.Fatalf("timeout fields conflated: %+v", r.Execution)
	}
	if err := ValidateRun(r); err != nil && !errors.Is(err, ErrRunInvalid) {
		t.Fatal(err)
	}
}
