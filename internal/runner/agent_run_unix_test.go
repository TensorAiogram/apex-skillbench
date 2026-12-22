//go:build unix

package runner

import (
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRunAgentRejectsSpecialFileInSkill(t *testing.T) {
	suite := agentTaskSuite(t, 30, false)
	_, runDir := prepareTestRun(t, suite, "agent-task", PrepareOptions{})
	dir := makeTestSkill(t, t.TempDir(), "special-skill")
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	adapter := newFakeAgentAdapter(nil)
	_, _, err := RunAgent(context.Background(), AgentRunOptions{
		RunDir: runDir, Adapter: adapter, AllowAgentExecution: true, SkillPaths: []string{dir},
	})
	if !errors.Is(err, ErrSuiteInvalid) {
		t.Fatalf("RunAgent skill with special file = %v, want ErrSuiteInvalid", err)
	}
	if adapter.calls != 0 {
		t.Fatalf("adapter ran despite special file in skill")
	}
}
