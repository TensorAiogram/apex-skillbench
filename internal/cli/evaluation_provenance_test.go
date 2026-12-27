package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/evaluation"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

func evaluateCLIFileRun(t *testing.T, workDir, suite string) (*runner.Run, string) {
	t.Helper()
	r := prepareCLI(t, workDir, suite, "file-task")
	runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
	code, _, errOut := runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--json")
	if code != core.ExitOK {
		t.Fatalf("evaluate %s exit=%d stderr=%q", r.ID, code, errOut)
	}
	return r, runDir
}

func rewriteEvaluationFixture(t *testing.T, runDir string, mutate func(*evaluation.Result)) {
	t.Helper()
	path := filepath.Join(runDir, "evaluation.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var result evaluation.Result
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	mutate(&result)
	structural, err := evaluation.StructuralHash(result)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := evaluation.EvidenceHash(result)
	if err != nil {
		t.Fatal(err)
	}
	result.StructuralHash = structural
	result.EvidenceHash = evidence
	updated, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(updated)
	if err := os.WriteFile(filepath.Join(runDir, evaluation.HashFileName), []byte(hex.EncodeToString(sum[:])+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func trendPassedCheckGroups(t *testing.T, workDir string) []benchmarkTrendGroup {
	t.Helper()
	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code != core.ExitOK {
		t.Fatalf("trends exit=%d stderr=%q", code, errOut)
	}
	var trends benchmarkTrendsResult
	if err := json.Unmarshal([]byte(out), &trends); err != nil {
		t.Fatalf("trends JSON: %v", err)
	}
	groups := make([]benchmarkTrendGroup, 0)
	for _, group := range trends.MetricGroups {
		if group.Compatibility.Metric == evaluation.MetricPassedChecks {
			groups = append(groups, group)
		}
	}
	return groups
}

func TestBenchmarkTrendsProvenanceSplitsKnownAndUnknownModels(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	_, firstDir := evaluateCLIFileRun(t, workDir, suite)
	_, secondDir := evaluateCLIFileRun(t, workDir, suite)
	_, thirdDir := evaluateCLIFileRun(t, workDir, suite)
	_, fourthDir := evaluateCLIFileRun(t, workDir, suite)

	// first keeps unknown/empty model provenance; second and third share known
	// model-a; fourth has a distinct known model-b.
	rewriteEvaluationFixture(t, secondDir, func(r *evaluation.Result) { r.Model = "model-a" })
	rewriteEvaluationFixture(t, thirdDir, func(r *evaluation.Result) { r.Model = "model-a" })
	rewriteEvaluationFixture(t, fourthDir, func(r *evaluation.Result) { r.Model = "model-b" })
	_ = firstDir

	code, out1, errOut := runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code != core.ExitOK {
		t.Fatalf("trends exit=%d stderr=%q", code, errOut)
	}
	code, out2, errOut := runBenchCLI(t, workDir, "benchmark", "trends", "--json")
	if code != core.ExitOK || out1 != out2 {
		t.Fatalf("trends provenance ordering not deterministic exit=%d stderr=%q", code, errOut)
	}

	groups := trendPassedCheckGroups(t, workDir)
	if len(groups) != 3 {
		t.Fatalf("passed-check provenance groups = %d, want 3: %+v", len(groups), groups)
	}
	unknown, modelA, modelB := 0, 0, 0
	for _, group := range groups {
		p := group.Compatibility.Provenance
		switch p.Model {
		case "":
			unknown++
			if group.ObservationCount != 1 {
				t.Fatalf("unknown-model group pooled counts: %+v", group)
			}
		case "model-a":
			modelA++
			if group.ObservationCount != 2 {
				t.Fatalf("same-known-model group did not pool: %+v", group)
			}
		case "model-b":
			modelB++
			if group.ObservationCount != 1 {
				t.Fatalf("distinct known model pooled: %+v", group)
			}
		default:
			t.Fatalf("unexpected model provenance: %+v", p)
		}
		if p.RequestedModel != "" || p.ResolvedModel != "" || p.SamplingAvailable || p.Sampling != "" {
			t.Fatalf("unexpected unavailable sampling/requested provenance: %+v", p)
		}
	}
	if unknown != 1 || modelA != 1 || modelB != 1 {
		t.Fatalf("provenance group distribution unknown=%d modelA=%d modelB=%d", unknown, modelA, modelB)
	}

	code, out, errOut := runBenchCLI(t, workDir, "benchmark", "summary", "--json")
	if code != core.ExitOK {
		t.Fatalf("summary exit=%d stderr=%q", code, errOut)
	}
	var summary benchmarkSummary
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary JSON: %v", err)
	}
	summaryGroups := 0
	for _, group := range summary.MetricGroups {
		if group.Compatibility.Metric == evaluation.MetricPassedChecks {
			summaryGroups++
		}
	}
	if summaryGroups != 3 {
		t.Fatalf("summary passed-check provenance groups = %d, want 3", summaryGroups)
	}

	// Run diff must not treat metrics from different provenance as compatible.
	code, out, errOut = runBenchCLI(t, workDir, "benchmark", "run", "diff", filepath.Base(fourthDir), filepath.Base(secondDir), "--json")
	if code != core.ExitOK {
		t.Fatalf("run diff exit=%d stderr=%q", code, errOut)
	}
	var diff runDiffResult
	if err := json.Unmarshal([]byte(out), &diff); err != nil {
		t.Fatalf("run diff JSON: %v", err)
	}
	if len(diff.CompatibleMetrics) != 0 {
		t.Fatalf("different provenance compared as compatible: %+v", diff.CompatibleMetrics)
	}
	incompatiblePassed := false
	for _, metric := range diff.IncompatibleMetrics {
		if metric.Metric == evaluation.MetricPassedChecks {
			incompatiblePassed = true
		}
	}
	if !incompatiblePassed {
		t.Fatalf("run diff missing incompatible metric: %+v", diff.IncompatibleMetrics)
	}
}

func TestBenchmarkTrendsProvenanceIncludesAgentSkillAndEnvironment(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	runA, dirA := evaluateCLIFileRun(t, workDir, suite)
	_, dirB := evaluateCLIFileRun(t, workDir, suite)
	_, dirC := evaluateCLIFileRun(t, workDir, suite)
	_, dirD := evaluateCLIFileRun(t, workDir, suite)
	_ = runA

	baseAgent := evaluation.Identity{ID: "agent-a", Version: "1.0.0"}
	skillA := evaluation.SkillEvidence{ID: "helper", ContentHash: strings.Repeat("c", 64), Supplied: true, Available: true, Invocation: "unknown"}
	for _, dir := range []string{dirA, dirB, dirC, dirD} {
		rewriteEvaluationFixture(t, dir, func(r *evaluation.Result) {
			r.Agent = baseAgent
			r.Model = "model-a"
			r.Skills = []evaluation.SkillEvidence{skillA}
		})
	}

	// dirB changes only persisted environment configuration (output bound).
	runDirB := filepath.Join(workDir, ".apex", "runs", filepath.Base(dirB))
	runB, err := runner.LoadRun(runDirB)
	if err != nil {
		t.Fatal(err)
	}
	runB.Execution.MaxOutputBytes = 4096
	if err := runner.SaveRun(runDirB, *runB); err != nil {
		t.Fatal(err)
	}
	// dirC changes only Agent version.
	rewriteEvaluationFixture(t, dirC, func(r *evaluation.Result) {
		r.Agent.Version = "2.0.0"
	})
	// dirD changes only Skill content fingerprint.
	rewriteEvaluationFixture(t, dirD, func(r *evaluation.Result) {
		r.Skills = []evaluation.SkillEvidence{{ID: "helper", ContentHash: strings.Repeat("e", 64), Supplied: true, Available: true, Invocation: "unknown"}}
	})

	groups := trendPassedCheckGroups(t, workDir)
	if len(groups) != 4 {
		t.Fatalf("configuration provenance groups = %d, want 4: %+v", len(groups), groups)
	}
	for _, group := range groups {
		if group.ObservationCount != 1 {
			t.Fatalf("incompatible configuration pooled: %+v", group)
		}
		p := group.Compatibility.Provenance
		if !p.Environment.Available || p.Environment.MaxOutputBytes == 0 {
			t.Fatalf("environment provenance missing: %+v", p)
		}
		if len(p.Skills) != 1 || p.Skills[0].ID != "helper" || p.Skills[0].ContentHash == "" {
			t.Fatalf("skill provenance missing: %+v", p)
		}
		if p.AgentID != "agent-a" || p.AgentVersion == "" {
			t.Fatalf("agent provenance missing: %+v", p)
		}
	}
}

func TestBenchmarkTrendsProvenanceRequestedAndResolvedModels(t *testing.T) {
	workDir := t.TempDir()
	suite := cliAgentSuite(t, workDir)
	bin, _ := writeFakeOpencodeCLI(t, cliAgentEvents, true)

	runDirs := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		r := prepareCLI(t, workDir, suite, "agent-task")
		runDir := filepath.Join(workDir, ".apex", "runs", r.ID)
		code, out, errOut := runBenchCLI(t, workDir, "benchmark", "agent-run", runDir,
			"--adapter", "opencode", "--allow-agent-execution",
			"--model", "requested/model", "--opencode-bin", bin, "--json")
		if code != core.ExitOK {
			t.Fatalf("agent-run exit=%d stdout=%q stderr=%q", code, out, errOut)
		}
		code, out, errOut = runBenchCLI(t, workDir, "benchmark", "evaluate", runDir, "--allow-commands", "--json")
		if code != core.ExitOK {
			t.Fatalf("evaluate exit=%d stdout=%q stderr=%q", code, out, errOut)
		}
		runDirs = append(runDirs, runDir)
	}

	// Change only resolved_model in the second persisted agent result, updating
	// its exact-byte hash in run.json. Evaluation.Model remains identical.
	resultPath := filepath.Join(runDirs[1], runner.AgentResultFileName)
	raw, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	var result agent.Result
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	result.ResolvedModel = "resolved/model"
	updated, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resultPath, updated, 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := runner.LoadRun(runDirs[1])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(updated)
	run.AgentState.ResultHash = hex.EncodeToString(sum[:])
	if err := runner.SaveRun(runDirs[1], *run); err != nil {
		t.Fatal(err)
	}

	groups := trendPassedCheckGroups(t, workDir)
	if len(groups) != 2 {
		t.Fatalf("requested/resolved model groups = %d, want 2: %+v", len(groups), groups)
	}
	seen := make(map[string]bool)
	for _, group := range groups {
		p := group.Compatibility.Provenance
		if p.RequestedModel != "requested/model" {
			t.Fatalf("requested model provenance = %+v", p)
		}
		if p.ResolvedModel != "" && p.ResolvedModel != "resolved/model" {
			t.Fatalf("unexpected resolved model provenance = %+v", p)
		}
		seen[p.ResolvedModel] = true
		if group.ObservationCount != 1 {
			t.Fatalf("resolved model groups were pooled: %+v", group)
		}
	}
	if !seen[""] || !seen["resolved/model"] {
		t.Fatalf("resolved model groups = %v", seen)
	}
}

func TestBenchmarkTrendsPreserveMeasuredZeroAndUnavailableSemantics(t *testing.T) {
	workDir := t.TempDir()
	suite := cliFileSuite(t, workDir)
	first, firstDir := evaluateCLIFileRun(t, workDir, suite)
	second, secondDir := evaluateCLIFileRun(t, workDir, suite)

	rewriteEvaluationFixture(t, firstDir, func(r *evaluation.Result) {
		zero := 0.0
		r.Measurements[evaluation.MetricPassedChecks] = evaluation.Measurement{
			Available: true, Source: "evaluator", Unit: "checks", Value: &zero,
		}
	})
	rewriteEvaluationFixture(t, secondDir, func(r *evaluation.Result) {
		r.Measurements[evaluation.MetricPassedChecks] = evaluation.Measurement{
			Available: false, Source: "evaluator", Unit: "checks",
		}
	})

	groups := trendPassedCheckGroups(t, workDir)
	if len(groups) != 1 || len(groups[0].Points) != 2 {
		t.Fatalf("passed-check trend group = %+v", groups)
	}
	points := make(map[string]benchmarkTrendPoint)
	for _, point := range groups[0].Points {
		points[point.RunID] = point
	}
	zeroPoint := points[first.ID]
	if !zeroPoint.Available || zeroPoint.Value == nil || *zeroPoint.Value != 0 {
		t.Fatalf("measured zero point = %+v", zeroPoint)
	}
	unavailablePoint := points[second.ID]
	if unavailablePoint.Available || unavailablePoint.Value != nil || unavailablePoint.Reason != "measurement unavailable" {
		t.Fatalf("unavailable point = %+v", unavailablePoint)
	}
}
