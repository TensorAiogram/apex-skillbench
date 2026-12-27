package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/evaluation"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

func TestBenchmarkInspectionAnalyticsBlackBoxWorkflow(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	baseline := prepareCLI(t, workDir, suite, "file-task")
	candidate := prepareCLI(t, workDir, suite, "file-task")
	baselineDir := filepath.Join(workDir, ".apex", "runs", baseline.ID)
	candidateDir := filepath.Join(workDir, ".apex", "runs", candidate.ID)

	for _, dir := range []string{baselineDir, candidateDir} {
		code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", dir, "--json")
		if code != core.ExitOK {
			t.Fatalf("evaluate %s stderr=%q", dir, errOut)
		}
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--sort-by", "id", "--order", "asc", "--limit", "2", "--json")
	if code != core.ExitOK {
		t.Fatalf("runs inventory exit=%d stderr=%q", code, errOut)
	}
	var runs []runner.Run
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("runs inventory JSON: %v", err)
	}
	if len(runs) != 2 || runs[0].ID > runs[1].ID {
		t.Fatalf("runs inventory = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "run", "show", baseline.ID, "--json")
	if code != core.ExitOK {
		t.Fatalf("run show exit=%d stderr=%q", code, errOut)
	}
	var runDetailOutput runDetail
	if err := json.Unmarshal([]byte(out), &runDetailOutput); err != nil {
		t.Fatalf("run show JSON: %v", err)
	}
	if runDetailOutput.Run == nil || runDetailOutput.Run.ID != baseline.ID {
		t.Fatalf("run show detail = %+v", runDetailOutput)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "run", "diff", baseline.ID, candidate.ID, "--json")
	if code != core.ExitOK {
		t.Fatalf("run diff exit=%d stderr=%q", code, errOut)
	}
	var diff runDiffResult
	if err := json.Unmarshal([]byte(out), &diff); err != nil {
		t.Fatalf("run diff JSON: %v", err)
	}
	if diff.Baseline.RunID != baseline.ID || diff.Candidate.RunID != candidate.ID {
		t.Fatalf("run diff identities = %+v", diff)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "summary", "--json")
	if code != core.ExitOK {
		t.Fatalf("summary exit=%d stderr=%q", code, errOut)
	}
	var summary benchmarkSummary
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary JSON: %v", err)
	}
	if summary.TotalRuns != 2 {
		t.Fatalf("summary total runs = %d", summary.TotalRuns)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code != core.ExitOK {
		t.Fatalf("trends exit=%d stderr=%q", code, errOut)
	}
	var trends benchmarkTrendsResult
	if err := json.Unmarshal([]byte(out), &trends); err != nil {
		t.Fatalf("trends JSON: %v", err)
	}
	if len(trends.MetricGroups) == 0 {
		t.Fatal("trends returned no metric groups")
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs")
	if code != core.ExitOK || !strings.Contains(out, "Run: "+baseline.ID) {
		t.Fatalf("runs human output exit=%d stderr=%q out=%q", code, errOut, out)
	}
	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "summary")
	if code != core.ExitOK || !strings.Contains(out, "Total runs: 2") {
		t.Fatalf("summary human output exit=%d stderr=%q out=%q", code, errOut, out)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "trends", "--since", "bad")
	if code == core.ExitOK || errOut == "" {
		t.Fatalf("invalid trends window exit=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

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

	code, listOut, errOut := runBenchCLI(t, workDir, "benchmark", "comparisons", "--json")
	if code != core.ExitOK {
		t.Fatalf("comparisons list exit=%d stderr=%q", code, errOut)
	}
	var comparisons []evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(listOut), &comparisons); err != nil {
		t.Fatalf("comparisons list JSON: %v", err)
	}
	if len(comparisons) != 1 || comparisons[0].ComparisonID != comparison.ComparisonID {
		t.Fatalf("comparisons list=%+v", comparisons)
	}

	code, listOut, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--id", comparison.ComparisonID, "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("comparisons filter/limit exit=%d stderr=%q", code, errOut)
	}
	comparisons = nil
	if err := json.Unmarshal([]byte(listOut), &comparisons); err != nil {
		t.Fatalf("comparisons filter/limit JSON: %v", err)
	}
	if len(comparisons) != 1 || comparisons[0].ComparisonID != comparison.ComparisonID {
		t.Fatalf("comparisons filter/limit=%+v", comparisons)
	}
}

func TestBenchmarkRunsAndComparisonsList(t *testing.T) {
	workDir := t.TempDir()

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--json")
	if code != core.ExitOK {
		t.Fatalf("runs empty exit=%d stderr=%q", code, errOut)
	}
	var runs []runner.Run
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("runs JSON: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("empty runs JSON = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--json")
	if code != core.ExitOK {
		t.Fatalf("comparisons empty exit=%d stderr=%q", code, errOut)
	}
	var comparisons []evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(out), &comparisons); err != nil {
		t.Fatalf("comparisons JSON: %v", err)
	}
	if len(comparisons) != 0 {
		t.Fatalf("empty comparisons JSON = %+v", comparisons)
	}
}

func TestBenchmarkRunsAndComparisonsListPreparedArtifacts(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	baseline := prepareCLI(t, workDir, suite, "file-task")
	baselineDir := filepath.Join(workDir, ".apex", "runs", baseline.ID)
	if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", baselineDir, "--json"); code != core.ExitOK {
		t.Fatalf("baseline evaluate exit=%d stderr=%q", code, errOut)
	}

	skill := prepareCLI(t, workDir, suite, "file-task")
	_ = skill

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "runs")
	if code != core.ExitOK {
		t.Fatalf("runs exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "Run: "+baseline.ID) {
		t.Fatalf("run list missing baseline run %s: %s", baseline.ID, out)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--json")
	if code != core.ExitOK {
		t.Fatalf("runs JSON exit=%d stderr=%q", code, errOut)
	}
	var runs []runner.Run
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("runs JSON: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs count = %d, want 2", len(runs))
	}
	if runs[0].ID > runs[1].ID {
		t.Fatalf("runs not sorted by ID: %+v", runs)
	}
}

func TestBenchmarkInventoryFiltersAndLimits(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--id", first.ID, "--json")
	if code != core.ExitOK {
		t.Fatalf("run ID filter exit=%d stderr=%q", code, errOut)
	}
	var runs []runner.Run
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run ID filter JSON: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != first.ID {
		t.Fatalf("run ID filter = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("run limit exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run limit JSON: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("run limit count = %d, want 1", len(runs))
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--id", second.ID, "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("combined run filter exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("combined run filter JSON: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != second.ID {
		t.Fatalf("combined run filter = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--id", "BAD-ID", "--json")
	if code != core.ExitUsage {
		t.Fatalf("invalid run ID exit=%d, want usage; stderr=%q out=%q", code, errOut, out)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--limit", "-1", "--json")
	if code != core.ExitUsage {
		t.Fatalf("negative limit exit=%d, want usage; stderr=%q out=%q", code, errOut, out)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--limit", "0")
	if code != core.ExitOK {
		t.Fatalf("zero limit exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "No runs matched") {
		t.Fatalf("zero limit output = %q", out)
	}
}

func TestBenchmarkInventoryChronologicalSorting(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")

	timeA := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	timeB := timeA.Add(time.Hour)
	first.CreatedAt = timeB
	first.UpdatedAt = timeB
	second.CreatedAt = timeA
	second.UpdatedAt = timeA
	if err := runner.SaveRun(filepath.Join(workDir, ".apex", "runs", first.ID), *first); err != nil {
		t.Fatal(err)
	}
	if err := runner.SaveRun(filepath.Join(workDir, ".apex", "runs", second.ID), *second); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--sort-by", "created_at", "--order", "asc", "--json")
	if code != core.ExitOK {
		t.Fatalf("run timestamp ascending exit=%d stderr=%q", code, errOut)
	}
	var runs []runner.Run
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run timestamp JSON: %v", err)
	}
	if len(runs) != 2 || !runs[0].CreatedAt.Equal(timeA) || !runs[1].CreatedAt.Equal(timeB) {
		t.Fatalf("run timestamp ascending = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--sort-by", "created_at", "--order", "desc", "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("run timestamp descending exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run timestamp limit JSON: %v", err)
	}
	if len(runs) != 1 || !runs[0].CreatedAt.Equal(timeB) {
		t.Fatalf("run timestamp descending + limit = %+v", runs)
	}

	code, human, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--sort-by", "created_at", "--order", "asc")
	if code != core.ExitOK {
		t.Fatalf("run timestamp human exit=%d stderr=%q", code, errOut)
	}
	posA := strings.Index(human, "Run: "+second.ID)
	posB := strings.Index(human, "Run: "+first.ID)
	if posA < 0 || posB < 0 || posA >= posB {
		t.Fatalf("run timestamp human order = %q", human)
	}

	for _, tc := range []struct {
		args []string
	}{
		{[]string{"benchmark", "runs", "--sort-by", "name"}},
		{[]string{"benchmark", "runs", "--order", "sideways"}},
		{[]string{"benchmark", "comparisons", "--sort-by", "name"}},
		{[]string{"benchmark", "comparisons", "--order", "sideways"}},
	} {
		code, _, errOut := runBenchCLI(t, workDir, tc.args...)
		if code != core.ExitUsage || errOut == "" {
			t.Fatalf("invalid inventory sort args=%v exit=%d stderr=%q", tc.args, code, errOut)
		}
	}
}

func TestBenchmarkInventoryTimeWindows(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")

	lower := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	upper := lower.Add(2 * time.Hour)
	first.CreatedAt = lower
	first.UpdatedAt = lower
	second.CreatedAt = upper
	second.UpdatedAt = upper
	for _, run := range []*runner.Run{first, second} {
		if err := runner.SaveRun(filepath.Join(workDir, ".apex", "runs", run.ID), *run); err != nil {
			t.Fatal(err)
		}
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--since", lower.Format(time.RFC3339), "--until", upper.Format(time.RFC3339), "--sort-by", "created_at", "--order", "asc", "--json")
	if code != core.ExitOK {
		t.Fatalf("run inclusive window exit=%d stderr=%q", code, errOut)
	}
	var runs []runner.Run
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run inclusive window JSON: %v", err)
	}
	if len(runs) != 2 || !runs[0].CreatedAt.Equal(lower) || !runs[1].CreatedAt.Equal(upper) {
		t.Fatalf("run inclusive window = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--since", lower.In(time.FixedZone("west", -5*60*60)).Format(time.RFC3339), "--until", upper.In(time.FixedZone("east", 2*60*60)).Format(time.RFC3339), "--sort-by", "created_at", "--order", "asc", "--json")
	if code != core.ExitOK {
		t.Fatalf("run offset window exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run offset window JSON: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("run offset window = %+v", runs)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "runs", "--until", lower.Format(time.RFC3339), "--id", first.ID, "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("run combined filter exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("run combined filter JSON: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != first.ID {
		t.Fatalf("run combined filter = %+v", runs)
	}

	code, human, errOut := runBenchCLI(t, workDir, "benchmark", "runs", "--since", lower.Format(time.RFC3339), "--until", upper.Format(time.RFC3339))
	if code != core.ExitOK || !strings.Contains(human, "Run: "+first.ID) || !strings.Contains(human, "Run: "+second.ID) {
		t.Fatalf("run window human exit=%d stderr=%q out=%q", code, errOut, human)
	}

	for _, tc := range []struct {
		args []string
	}{
		{[]string{"benchmark", "runs", "--since", "not-rfc3339"}},
		{[]string{"benchmark", "runs", "--until", "2026-99-99T00:00:00Z"}},
		{[]string{"benchmark", "runs", "--since", "2026-03-02T00:00:00Z", "--until", "2026-03-01T00:00:00Z"}},
		{[]string{"benchmark", "comparisons", "--since", "not-rfc3339"}},
		{[]string{"benchmark", "comparisons", "--since", "2026-03-02T00:00:00Z", "--until", "2026-03-01T00:00:00Z"}},
	} {
		code, _, errOut := runBenchCLI(t, workDir, tc.args...)
		if code != core.ExitUsage || errOut == "" {
			t.Fatalf("invalid time-window args=%v exit=%d stderr=%q", tc.args, code, errOut)
		}
	}
}

func TestBenchmarkComparisonInventoryChronologicalSorting(t *testing.T) {
	workDir := t.TempDir()
	baselineDir := filepath.Join(workDir, "baseline")
	if err := os.MkdirAll(baselineDir, 0o755); err != nil {
		t.Fatal(err)
	}

	timeA := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	first := evaluation.ComparisonResult{
		SchemaVersion: evaluation.ComparisonSchemaVersion,
		ComparisonID:  "comparison-0000000000000002",
		BenchmarkID:   "bench", TaskID: "task", DefinitionHash: strings.Repeat("d", 64),
		BaselineRunIDs: []string{"run-a"}, SkillRunIDs: []string{"run-b"},
		ComparedAt: timeA, Valid: true, SampleCount: 1,
		Findings: []evaluation.ComparisonFinding{}, Metrics: map[string]evaluation.ComparisonMetric{},
	}
	second := first
	second.ComparisonID = "comparison-0000000000000001"

	apexDir := filepath.Join(workDir, ".apex")
	if err := evaluation.WriteComparisonAtomically(apexDir, &first); err != nil {
		t.Fatal(err)
	}
	if err := evaluation.WriteComparisonAtomically(apexDir, &second); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "comparisons", "--sort-by", "created_at", "--order", "asc", "--json")
	if code != core.ExitOK {
		t.Fatalf("comparison timestamp ascending exit=%d stderr=%q", code, errOut)
	}
	var comparisons []evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(out), &comparisons); err != nil {
		t.Fatalf("comparison timestamp JSON: %v", err)
	}
	if len(comparisons) != 2 || comparisons[0].ComparisonID != second.ComparisonID || comparisons[1].ComparisonID != first.ComparisonID {
		t.Fatalf("comparison equal-timestamp tie-break = %+v", comparisons)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--id", first.ComparisonID, "--sort-by", "created_at", "--order", "desc", "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("comparison filter/sort/limit exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &comparisons); err != nil {
		t.Fatalf("comparison filter/sort/limit JSON: %v", err)
	}
	if len(comparisons) != 1 || comparisons[0].ComparisonID != first.ComparisonID {
		t.Fatalf("comparison filter/sort/limit = %+v", comparisons)
	}

	code, human, errOut := runBenchCLI(t, workDir, "benchmark", "comparisons", "--sort-by", "created_at", "--order", "asc")
	if code != core.ExitOK {
		t.Fatalf("comparison timestamp human exit=%d stderr=%q", code, errOut)
	}
	posA := strings.Index(human, "Comparison: "+second.ComparisonID)
	posB := strings.Index(human, "Comparison: "+first.ComparisonID)
	if posA < 0 || posB < 0 || posA >= posB {
		t.Fatalf("comparison timestamp human order = %q", human)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--since", timeA.Format(time.RFC3339), "--until", timeA.Format(time.RFC3339), "--json")
	if code != core.ExitOK {
		t.Fatalf("comparison inclusive window exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &comparisons); err != nil {
		t.Fatalf("comparison inclusive window JSON: %v", err)
	}
	if len(comparisons) != 2 {
		t.Fatalf("comparison inclusive window = %+v", comparisons)
	}

	code, human, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--since", timeA.Add(-time.Hour).Format(time.RFC3339))
	if code != core.ExitOK || !strings.Contains(human, "Comparison: "+first.ComparisonID) || !strings.Contains(human, "Comparison: "+second.ComparisonID) {
		t.Fatalf("comparison since human exit=%d stderr=%q out=%q", code, errOut, human)
	}
}

func TestBenchmarkComparisonInventoryFiltersAndInvalidValues(t *testing.T) {
	workDir := t.TempDir()

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "comparisons", "--limit", "0")
	if code != core.ExitOK {
		t.Fatalf("zero comparison limit exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "No comparisons matched") {
		t.Fatalf("zero comparison limit output = %q", out)
	}

	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--limit", "not-a-number", "--json")
	if code != core.ExitUsage {
		t.Fatalf("invalid comparison limit exit=%d stderr=%q", code, errOut)
	}

	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "comparisons", "--id", "bad-id", "--json")
	if code != core.ExitUsage {
		t.Fatalf("invalid comparison ID exit=%d stderr=%q", code, errOut)
	}
}

func TestBenchmarkRunDiff(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	baseline := prepareCLI(t, workDir, suite, "file-task")
	candidate := prepareCLI(t, workDir, suite, "file-task")
	baselineDir := filepath.Join(workDir, ".apex", "runs", baseline.ID)
	candidateDir := filepath.Join(workDir, ".apex", "runs", candidate.ID)

	for _, dir := range []string{baselineDir, candidateDir} {
		if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", dir, "--json"); code != core.ExitOK {
			t.Fatalf("evaluate %s stderr=%q", dir, errOut)
		}
	}

	baselineEvalPath := filepath.Join(baselineDir, "evaluation.json")
	candidateEvalPath := filepath.Join(candidateDir, "evaluation.json")
	baselineEvalBytes, err := os.ReadFile(baselineEvalPath)
	if err != nil {
		t.Fatal(err)
	}
	candidateEvalBytes, err := os.ReadFile(candidateEvalPath)
	if err != nil {
		t.Fatal(err)
	}
	var baselineEval evaluation.Result
	var candidateEval evaluation.Result
	if err := json.Unmarshal(baselineEvalBytes, &baselineEval); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(candidateEvalBytes, &candidateEval); err != nil {
		t.Fatal(err)
	}

	baselinePassed := 10.0
	candidatePassed := 7.0
	baselineEval.Measurements[evaluation.MetricPassedChecks] = evaluation.Measurement{Available: true, Source: "evaluator", Unit: "checks", Value: &baselinePassed}
	candidateEval.Measurements[evaluation.MetricPassedChecks] = evaluation.Measurement{Available: true, Source: "evaluator", Unit: "checks", Value: &candidatePassed}
	baselineEval.EvidenceHash, err = evaluation.EvidenceHash(baselineEval)
	if err != nil {
		t.Fatal(err)
	}
	candidateEval.EvidenceHash, err = evaluation.EvidenceHash(candidateEval)
	if err != nil {
		t.Fatal(err)
	}
	baselineBytes, err := json.Marshal(baselineEval)
	if err != nil {
		t.Fatal(err)
	}
	candidateBytes, err := json.Marshal(candidateEval)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baselineEvalPath, baselineBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(candidateEvalPath, candidateBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	baselineSum := sha256.Sum256(baselineBytes)
	candidateSum := sha256.Sum256(candidateBytes)
	if err := os.WriteFile(filepath.Join(baselineDir, evaluation.HashFileName), []byte(hex.EncodeToString(baselineSum[:])+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candidateDir, evaluation.HashFileName), []byte(hex.EncodeToString(candidateSum[:])+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out1, errOut := runBenchCLI(t, workDir, "benchmark", "run", "diff", baseline.ID, candidate.ID, "--json")
	if code != core.ExitOK {
		t.Fatalf("run diff JSON exit=%d stderr=%q", code, errOut)
	}
	code, out2, errOut := runBenchCLI(t, workDir, "benchmark", "run", "diff", baseline.ID, candidate.ID, "--json")
	if code != core.ExitOK || out1 != out2 {
		t.Fatalf("run diff not deterministic exit=%d stderr=%q", code, errOut)
	}
	var diff runDiffResult
	if err := json.Unmarshal([]byte(out1), &diff); err != nil {
		t.Fatalf("run diff JSON invalid: %v", err)
	}
	if diff.Baseline.RunID != baseline.ID || diff.Candidate.RunID != candidate.ID {
		t.Fatalf("run diff identities = %+v", diff)
	}
	if len(diff.CompatibleMetrics) == 0 {
		t.Fatal("run diff has no compatible metrics")
	}

	code, human1, errOut := runBenchCLI(t, workDir, "benchmark", "run", "diff", baseline.ID, candidate.ID)
	if code != core.ExitOK {
		t.Fatalf("run diff human exit=%d stderr=%q", code, errOut)
	}
	code, human2, errOut := runBenchCLI(t, workDir, "benchmark", "run", "diff", baseline.ID, candidate.ID)
	if code != core.ExitOK || human1 != human2 {
		t.Fatalf("run diff human not deterministic exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(human1, "Baseline:") || !strings.Contains(human1, "Candidate:") {
		t.Fatalf("unexpected run diff human output: %s", human1)
	}

	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "run", "diff", "missing-run", candidate.ID, "--json")
	if code == core.ExitOK || !strings.Contains(errOut, "not found") {
		t.Fatalf("missing run diff exit=%d stderr=%q", code, errOut)
	}

	if err := os.WriteFile(candidateEvalPath, []byte(`{"schema_version":`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "run", "diff", baseline.ID, candidate.ID, "--json")
	if code == core.ExitOK || !strings.Contains(errOut, "cannot read evaluation") {
		t.Fatalf("corrupt diff evaluation exit=%d stderr=%q", code, errOut)
	}
}

func TestBenchmarkRunShowExistingMissingAndCorrupt(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	r := prepareCLI(t, workDir, suite, "file-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "run", "show", r.ID)
	if code != core.ExitOK {
		t.Fatalf("run show human exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "Run: "+r.ID) || !strings.Contains(out, "Trace events:") {
		t.Fatalf("unexpected run show human output: %s", out)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "run", "show", r.ID, "--json")
	if code != core.ExitOK {
		t.Fatalf("run show JSON exit=%d stderr=%q", code, errOut)
	}
	var detail runDetail
	if err := json.Unmarshal([]byte(out), &detail); err != nil {
		t.Fatalf("run show JSON is invalid: %v\n%s", err, out)
	}
	if detail.Run == nil || detail.Run.ID != r.ID {
		t.Fatalf("run show detail=%+v", detail)
	}

	code, _, _ = runBenchCLI(t, workDir, "benchmark", "run", "show", "missing-run")
	if code == core.ExitOK {
		t.Fatal("missing run ID unexpectedly succeeded")
	}

	if err := os.WriteFile(filepath.Join(runDir, runner.RunFileName), []byte(`{"schema_version":`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "run", "show", r.ID, "--json")
	if code == core.ExitOK {
		t.Fatal("corrupt run artifact was presented as valid")
	}
	if !strings.Contains(errOut, "cannot read run") {
		t.Fatalf("corrupt run error=%q", errOut)
	}
}

func TestBenchmarkComparisonShowExistingMissingAndCorrupt(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	baseline := prepareCLI(t, workDir, suite, "file-task")
	baselineDir := filepath.Join(workDir, ".apex", "runs", baseline.ID)
	if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", baselineDir, "--json"); code != core.ExitOK {
		t.Fatalf("baseline evaluate exit=%d stderr=%q", code, errOut)
	}
	skill := prepareCLI(t, workDir, suite, "file-task")
	skillDir := filepath.Join(workDir, ".apex", "runs", skill.ID)
	if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", skillDir, "--json"); code != core.ExitOK {
		t.Fatalf("skill evaluate exit=%d stderr=%q", code, errOut)
	}
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "compare", baselineDir, skillDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("compare exit=%d stderr=%q", code, errOut)
	}
	var comparison evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(out), &comparison); err != nil {
		t.Fatalf("comparison JSON: %v", err)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "comparison", "show", comparison.ComparisonID)
	if code != core.ExitOK {
		t.Fatalf("comparison show human exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, comparison.ComparisonID) || !strings.Contains(out, "Valid comparison") {
		t.Fatalf("unexpected comparison show human output: %s", out)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "comparison", "show", comparison.ComparisonID, "--json")
	if code != core.ExitOK {
		t.Fatalf("comparison show JSON exit=%d stderr=%q", code, errOut)
	}
	var detail evaluation.ComparisonResult
	if err := json.Unmarshal([]byte(out), &detail); err != nil {
		t.Fatalf("comparison show JSON invalid: %v", err)
	}
	if detail.ComparisonID != comparison.ComparisonID {
		t.Fatalf("comparison show detail=%+v", detail)
	}

	code, _, _ = runBenchCLI(t, workDir, "benchmark", "comparison", "show", "comparison-0000000000000000", "--json")
	if code == core.ExitOK {
		t.Fatal("missing comparison ID unexpectedly succeeded")
	}

	comparisonDir := filepath.Join(workDir, ".apex", "comparisons", comparison.ComparisonID)
	if err := os.WriteFile(filepath.Join(comparisonDir, "comparison.json"), []byte(`{"schema_version":`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "comparison", "show", comparison.ComparisonID, "--json")
	if code == core.ExitOK {
		t.Fatal("corrupt comparison artifact was presented as valid")
	}
	if errOut == "" {
		t.Fatal("corrupt comparison artifact returned no error")
	}
}

func TestBenchmarkSummaryEmptyStorage(t *testing.T) {
	workDir := t.TempDir()
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--json")
	if code != core.ExitOK {
		t.Fatalf("summary empty exit=%d stderr=%q", code, errOut)
	}
	var summary benchmarkSummary
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary JSON invalid: %v", err)
	}
	if summary.TotalRuns != 0 || summary.TotalComparisons != 0 || summary.LatestRunID != nil || summary.LatestComparisonID != nil {
		t.Fatalf("empty summary = %+v", summary)
	}
	if summary.RunStatusDistribution == nil || summary.EvaluationStatusDistribution == nil || summary.ComparisonValidityDistribution == nil || summary.MetricGroups == nil {
		t.Fatalf("empty summary collections must be initialized: %+v", summary)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "summary")
	if code != core.ExitOK || !strings.Contains(out, "Total runs: 0") || !strings.Contains(out, "Total comparisons: 0") {
		t.Fatalf("empty human summary exit=%d stderr=%q out=%q", code, errOut, out)
	}
}

func TestBenchmarkSummaryTimeWindowFiltering(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")

	lower := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	upper := lower.Add(2 * time.Hour)
	first.CreatedAt = lower
	first.UpdatedAt = lower
	second.CreatedAt = upper
	second.UpdatedAt = upper
	for _, run := range []*runner.Run{first, second} {
		runDir := filepath.Join(workDir, ".apex", "runs", run.ID)
		if err := runner.SaveRun(runDir, *run); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--json"); code != core.ExitOK {
			t.Fatalf("evaluate %s stderr=%q", run.ID, errOut)
		}
	}

	apexDir := filepath.Join(workDir, ".apex")
	oldComparison := evaluation.ComparisonResult{
		SchemaVersion: evaluation.ComparisonSchemaVersion, ComparisonID: "comparison-0000000000000011",
		BenchmarkID: "bench", TaskID: "task", DefinitionHash: strings.Repeat("d", 64),
		BaselineRunIDs: []string{first.ID}, SkillRunIDs: []string{second.ID},
		ComparedAt: lower, Valid: true, SampleCount: 1,
		Findings: []evaluation.ComparisonFinding{}, Metrics: map[string]evaluation.ComparisonMetric{},
	}
	newComparison := oldComparison
	newComparison.ComparisonID = "comparison-0000000000000012"
	newComparison.ComparedAt = upper
	if err := evaluation.WriteComparisonAtomically(apexDir, &oldComparison); err != nil {
		t.Fatal(err)
	}
	if err := evaluation.WriteComparisonAtomically(apexDir, &newComparison); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--since", lower.Format(time.RFC3339), "--until", upper.Format(time.RFC3339), "--json")
	if code != core.ExitOK {
		t.Fatalf("summary combined window exit=%d stderr=%q", code, errOut)
	}
	var summary benchmarkSummary
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary window JSON: %v", err)
	}
	if summary.TotalRuns != 2 || summary.TotalComparisons != 2 {
		t.Fatalf("summary window counts = runs:%d comparisons:%d", summary.TotalRuns, summary.TotalComparisons)
	}
	if summary.LatestRunID == nil || *summary.LatestRunID != second.ID {
		t.Fatalf("filtered latest run = %v", summary.LatestRunID)
	}
	if summary.LatestComparisonID == nil || *summary.LatestComparisonID != newComparison.ComparisonID {
		t.Fatalf("filtered latest comparison = %v", summary.LatestComparisonID)
	}
	if len(summary.MetricGroups) == 0 {
		t.Fatal("summary window has no metric observations")
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "summary", "--since", lower.Format(time.RFC3339), "--until", lower.Format(time.RFC3339), "--json")
	if code != core.ExitOK {
		t.Fatalf("summary inclusive boundary exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary inclusive boundary JSON: %v", err)
	}
	if summary.TotalRuns != 1 || summary.TotalComparisons != 1 {
		t.Fatalf("summary inclusive boundary counts = runs:%d comparisons:%d", summary.TotalRuns, summary.TotalComparisons)
	}

	offsetLower := lower.In(time.FixedZone("west", -5*60*60)).Format(time.RFC3339)
	offsetUpper := upper.In(time.FixedZone("east", 2*60*60)).Format(time.RFC3339)
	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "summary", "--since", offsetLower, "--until", offsetUpper, "--json")
	if code != core.ExitOK {
		t.Fatalf("summary offset window exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary offset window JSON: %v", err)
	}
	if summary.TotalRuns != 2 || summary.TotalComparisons != 2 {
		t.Fatalf("summary offset counts = runs:%d comparisons:%d", summary.TotalRuns, summary.TotalComparisons)
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "summary", "--since", upper.Add(time.Hour).Format(time.RFC3339), "--json")
	if code != core.ExitOK {
		t.Fatalf("summary empty window exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary empty window JSON: %v", err)
	}
	if summary.TotalRuns != 0 || summary.TotalComparisons != 0 || summary.LatestRunID != nil || summary.LatestComparisonID != nil {
		t.Fatalf("summary empty window = %+v", summary)
	}

	for _, tc := range []struct {
		args []string
	}{
		{[]string{"benchmark", "summary", "--since", "bad-time"}},
		{[]string{"benchmark", "summary", "--until", "2026-99-99T00:00:00Z"}},
		{[]string{"benchmark", "summary", "--since", "2026-04-02T00:00:00Z", "--until", "2026-04-01T00:00:00Z"}},
	} {
		code, _, errOut := runBenchCLI(t, workDir, tc.args...)
		if code != core.ExitUsage || errOut == "" {
			t.Fatalf("invalid summary window args=%v exit=%d stderr=%q", tc.args, code, errOut)
		}
	}
}

func TestBenchmarkTrends(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")

	firstTime := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	secondTime := firstTime.Add(time.Hour)
	for _, run := range []*runner.Run{first, second} {
		runDir := filepath.Join(workDir, ".apex", "runs", run.ID)
		if run == first {
			run.CreatedAt = firstTime
			run.UpdatedAt = firstTime
		} else {
			run.CreatedAt = secondTime
			run.UpdatedAt = secondTime
		}
		if err := runner.SaveRun(runDir, *run); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--json"); code != core.ExitOK {
			t.Fatalf("evaluate %s stderr=%q", run.ID, errOut)
		}
	}

	firstDir := filepath.Join(workDir, ".apex", "runs", first.ID)
	secondDir := filepath.Join(workDir, ".apex", "runs", second.ID)
	for index, dir := range []string{firstDir, secondDir} {
		path := filepath.Join(dir, "evaluation.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var result evaluation.Result
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		value := float64(index + 10)
		result.Measurements[evaluation.MetricPassedChecks] = evaluation.Measurement{
			Available: true, Source: "evaluator", Unit: "checks", Value: &value,
		}
		result.EvidenceHash, err = evaluation.EvidenceHash(result)
		if err != nil {
			t.Fatal(err)
		}
		updated, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, updated, 0o755); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(updated)
		if err := os.WriteFile(filepath.Join(dir, evaluation.HashFileName), []byte(hex.EncodeToString(sum[:])+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	code, out1, errOut := runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code != core.ExitOK {
		t.Fatalf("trends JSON exit=%d stderr=%q", code, errOut)
	}
	code, out2, errOut := runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code != core.ExitOK || out1 != out2 {
		t.Fatalf("trends not deterministic exit=%d stderr=%q", code, errOut)
	}
	var trends benchmarkTrendsResult
	if err := json.Unmarshal([]byte(out1), &trends); err != nil {
		t.Fatalf("trends JSON invalid: %v", err)
	}
	if len(trends.MetricGroups) == 0 {
		t.Fatal("trends has no metric groups")
	}
	var passed benchmarkTrendGroup
	found := false
	for _, group := range trends.MetricGroups {
		if group.Compatibility.Metric == evaluation.MetricPassedChecks {
			passed = group
			found = true
		}
	}
	if !found || len(passed.Points) != 2 || !passed.Sufficient {
		t.Fatalf("passed-check trend = %+v", passed)
	}
	if passed.Points[0].RunID != first.ID || passed.Points[1].RunID != second.ID {
		t.Fatalf("trend points are not chronological: %+v", passed.Points)
	}

	code, human1, errOut := runBenchCLI(t, workDir, "benchmark", "trends")
	if code != core.ExitOK {
		t.Fatalf("trends human exit=%d stderr=%q", code, errOut)
	}
	code, human2, errOut := runBenchCLI(t, workDir, "benchmark", "trends")
	if code != core.ExitOK || human1 != human2 {
		t.Fatalf("trends human not deterministic exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(human1, "Metric:") || !strings.Contains(human1, "Observations:") {
		t.Fatalf("unexpected trends human output: %s", human1)
	}

	offsetLower := firstTime.In(time.FixedZone("west", -5*60*60)).Format(time.RFC3339)
	offsetUpper := firstTime.In(time.FixedZone("east", 2*60*60)).Format(time.RFC3339)
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "trends", "--since", offsetLower, "--until", offsetUpper, "--json")
	if code != core.ExitOK {
		t.Fatalf("trends inclusive offset window exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &trends); err != nil {
		t.Fatalf("trends offset window JSON: %v", err)
	}
	for _, group := range trends.MetricGroups {
		if group.Compatibility.Metric == evaluation.MetricPassedChecks && len(group.Points) != 1 {
			t.Fatalf("trends inclusive boundary points = %+v", group.Points)
		}
	}

	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "trends", "--limit", "1", "--json")
	if code != core.ExitOK {
		t.Fatalf("trends limit exit=%d stderr=%q", code, errOut)
	}
	if err := json.Unmarshal([]byte(out), &trends); err != nil {
		t.Fatalf("trends limit JSON: %v", err)
	}
	for _, group := range trends.MetricGroups {
		if group.Compatibility.Metric == evaluation.MetricPassedChecks && (len(group.Points) != 1 || group.Sufficient) {
			t.Fatalf("trends limit insufficient-sufficiency = %+v", group)
		}
	}

	if err := os.WriteFile(filepath.Join(secondDir, "evaluation.json"), []byte(`{"corrupt":`), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code == core.ExitOK || !strings.Contains(errOut, "cannot read evaluation") {
		t.Fatalf("corrupt trends evaluation exit=%d stderr=%q", code, errOut)
	}

	for _, tc := range []struct {
		args []string
	}{
		{[]string{"benchmark", "trends", "--since", "bad-time"}},
		{[]string{"benchmark", "trends", "--until", "2026-99-99T00:00:00Z"}},
		{[]string{"benchmark", "trends", "--since", "2026-05-02T00:00:00Z", "--until", "2026-05-01T00:00:00Z"}},
		{[]string{"benchmark", "trends", "--limit", "-1"}},
	} {
		code, _, errOut := runBenchCLI(t, workDir, tc.args...)
		if code != core.ExitUsage || errOut == "" {
			t.Fatalf("invalid trends args=%v exit=%d stderr=%q", tc.args, code, errOut)
		}
	}
}

func TestBenchmarkSummaryPopulatedDeterministicAndCorruptionHandling(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first := prepareCLI(t, workDir, suite, "file-task")
	second := prepareCLI(t, workDir, suite, "file-task")
	for _, r := range []*runner.Run{first, second} {
		runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
		if code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--json"); code != core.ExitOK {
			t.Fatalf("evaluate %s exit=%d stderr=%q", r.ID, code, errOut)
		}
	}
	firstDir := filepath.Join(workDir, ".apex", "runs", first.ID)
	secondDir := filepath.Join(workDir, ".apex", "runs", second.ID)
	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "compare", firstDir, secondDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("compare exit=%d stderr=%q", code, errOut)
	}

	code, out1, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--json")
	if code != core.ExitOK {
		t.Fatalf("summary exit=%d stderr=%q", code, errOut)
	}
	code, out2, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--json")
	if code != core.ExitOK {
		t.Fatalf("second summary exit=%d stderr=%q", code, errOut)
	}
	if out1 != out2 {
		t.Fatalf("summary JSON is not deterministic:\nfirst=%s\nsecond=%s", out1, out2)
	}
	var summary benchmarkSummary
	if err := json.Unmarshal([]byte(out1), &summary); err != nil {
		t.Fatalf("summary JSON invalid: %v", err)
	}
	if summary.TotalRuns != 2 || summary.TotalComparisons != 1 {
		t.Fatalf("summary totals = runs:%d comparisons:%d", summary.TotalRuns, summary.TotalComparisons)
	}
	if summary.RunStatusDistribution[string(runner.StatusCompleted)] != 2 {
		t.Fatalf("run status distribution = %+v", summary.RunStatusDistribution)
	}
	if summary.EvaluationStatusDistribution[evaluation.StatusPassed] != 2 {
		t.Fatalf("evaluation status distribution = %+v", summary.EvaluationStatusDistribution)
	}
	if summary.ComparisonValidityDistribution["invalid"] != 1 {
		t.Fatalf("comparison validity distribution = %+v", summary.ComparisonValidityDistribution)
	}
	foundPassedChecks := false
	for _, group := range summary.MetricGroups {
		if group.Compatibility.Metric == evaluation.MetricPassedChecks {
			foundPassedChecks = true
			if group.ObservationCount != 2 || group.Minimum == nil || group.Maximum == nil {
				t.Fatalf("passed-check measurement aggregate = %+v", group)
			}
		}
	}
	if !foundPassedChecks {
		t.Fatal("passed-check measurement aggregate is missing")
	}
	latestRun := first
	if second.CreatedAt.After(first.CreatedAt) || (second.CreatedAt.Equal(first.CreatedAt) && second.ID > first.ID) {
		latestRun = second
	}
	if summary.LatestRunID == nil || *summary.LatestRunID != latestRun.ID || summary.LatestComparisonID == nil {
		t.Fatalf("latest IDs = run:%v comparison:%v", summary.LatestRunID, summary.LatestComparisonID)
	}

	code, human1, errOut := runBenchCLI(t, workDir, "benchmark", "summary")
	if code != core.ExitOK {
		t.Fatalf("human summary exit=%d stderr=%q", code, errOut)
	}
	code, human2, errOut := runBenchCLI(t, workDir, "benchmark", "summary")
	if code != core.ExitOK || human1 != human2 {
		t.Fatalf("human summary not deterministic: exit=%d stderr=%q", code, errOut)
	}

	t.Run("corrupt evaluation rejected", func(t *testing.T) {
		path := filepath.Join(firstDir, "evaluation.json")
		hashPath := filepath.Join(firstDir, evaluation.HashFileName)
		evaluationBytes, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		hashBytes, err := os.ReadFile(hashPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.WriteFile(path, evaluationBytes, 0o644); err != nil {
				t.Errorf("restore evaluation fixture: %v", err)
			}
			if err := os.WriteFile(hashPath, hashBytes, 0o644); err != nil {
				t.Errorf("restore evaluation hash fixture: %v", err)
			}
		}()
		if err := os.WriteFile(path, []byte("{\"corrupt\":"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--json")
		if code == core.ExitOK || errOut == "" {
			t.Fatalf("corrupt evaluation accepted: exit=%d stderr=%q", code, errOut)
		}
	})

	t.Run("corrupt comparison rejected", func(t *testing.T) {
		apexDir := filepath.Join(workDir, ".apex")
		entries, err := os.ReadDir(filepath.Join(apexDir, evaluation.ComparisonsDirName))
		if err != nil || len(entries) == 0 {
			t.Fatalf("read comparison fixture: entries=%d err=%v", len(entries), err)
		}
		comparisonPath := filepath.Join(apexDir, evaluation.ComparisonsDirName, entries[0].Name(), "comparison.json")
		if err := os.WriteFile(comparisonPath, []byte("{\"corrupt\":"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--json")
		if code == core.ExitOK || errOut == "" {
			t.Fatalf("corrupt comparison accepted: exit=%d stderr=%q", code, errOut)
		}
	})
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
