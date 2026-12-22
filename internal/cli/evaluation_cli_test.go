package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/evaluation"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

func TestBenchmarkEvaluationInspectAndReport(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "file-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("evaluate exit=%d stderr=%q", code, errOut)
	}
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "evaluation", "inspect", runDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("inspect exit=%d stderr=%q", code, errOut)
	}
	var report evaluation.Result
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("inspect JSON: %v", err)
	}
	if report.RunID != r.ID || report.SchemaVersion != evaluation.SchemaVersion {
		t.Fatalf("inspect report=%+v", report)
	}
	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "report", runDir, "--markdown")
	if code != core.ExitOK {
		t.Fatalf("report exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "APEX-SkillBench Evaluation") || strings.Contains(out, "sk-live-secret") || strings.Contains(out, "OPENAI_API_KEY") {
		t.Fatalf("unexpected markdown report: %s", out)
	}
}

func TestBenchmarkEvaluationMissingAndCompareFlow(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	baseline := prepareCLI(t, workDir, suite, "file-task")
	baselineDir := filepath.Join(workDir, ".apex", "runs", baseline.ID)
	code, _, _ := runBenchCLI(t, workDir, "benchmark", "evaluation", "inspect", baselineDir, "--json")
	if code != core.ExitFailure {
		t.Fatalf("missing evaluation exit=%d", code)
	}
	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", baselineDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("baseline evaluate=%d stderr=%q", code, errOut)
	}
	skill := prepareCLI(t, workDir, suite, "file-task")
	skillDir := filepath.Join(workDir, ".apex", "runs", skill.ID)
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "evaluate", skillDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("skill evaluate=%d stderr=%q", code, errOut)
	}
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "compare", baselineDir, skillDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("compare exit=%d stderr=%q", code, errOut)
	}
	var comparison evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(out), &comparison); err != nil {
		t.Fatalf("comparison JSON: %v", err)
	}
	if comparison.Valid || comparison.ComparisonID == "" {
		t.Fatalf("command-only runs should not be a controlled Skill comparison: %+v", comparison)
	}
	foundMissingSkill := false
	for _, finding := range comparison.Findings {
		if finding.Code == "missing_skill_evidence" {
			foundMissingSkill = true
		}
	}
	if !foundMissingSkill {
		t.Fatalf("comparison missing Skill evidence finding: %+v", comparison.Findings)
	}
	code, inspectOut, errOut := runBenchCLI(t, workDir, "benchmark", "comparison", "inspect", comparison.ComparisonID, "--json")
	if code != core.ExitOK {
		t.Fatalf("comparison inspect=%d stderr=%q", code, errOut)
	}
	var reloaded evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(inspectOut), &reloaded); err != nil {
		t.Fatalf("comparison inspect JSON: %v", err)
	}
	if reloaded.ComparisonID != comparison.ComparisonID {
		t.Fatalf("reloaded comparison=%+v", reloaded)
	}
}

func TestBenchmarkReportDoesNotInvokeAgent(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "file-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	code, _, _ := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("evaluate exit=%d", code)
	}
	if _, err := os.Stat(filepath.Join(runDir, runner.AgentResultFileName)); !os.IsNotExist(err) {
		t.Fatal("report/evaluate setup unexpectedly found Agent result")
	}
	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "report", runDir, "--markdown")
	if code != core.ExitOK {
		t.Fatalf("report exit=%d stderr=%q", code, errOut)
	}
}
