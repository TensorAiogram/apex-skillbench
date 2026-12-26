package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/runner"
	"github.com/apex-skillbench/apex-skillbench/internal/tui"
)

func TestTUIBackendDiscoveryInspectPrepareAndSettings(t *testing.T) {
	workDir := t.TempDir()
	cliFileSuite(t, workDir)
	writeCLIFile(t, workDir, "skills/helper-skill/SKILL.md", "---\nname: helper-skill\ndescription: Helper skill.\n---\nUse this helper.\n")

	backend := newTUIBackend(Env{WorkDir: workDir})

	suites, err := backend.ListSuites()
	if err != nil {
		t.Fatal(err)
	}
	if len(suites) != 1 || suites[0].Path != "suite" {
		t.Fatalf("suites = %+v, want relative suite path", suites)
	}

	detail, err := backend.InspectSuite("suite")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != "valid" || detail.SuiteID != "cli-exec-suite" || len(detail.Tasks) != 1 || detail.Tasks[0].ID != "file-task" {
		t.Fatalf("suite detail = %+v", detail)
	}

	prepared, err := backend.PrepareRun("suite", "file-task")
	if err != nil {
		t.Fatal(err)
	}
	if prepared.RunID == "" || prepared.Status != string(runner.StatusReady) || prepared.AgentTask {
		t.Fatalf("prepared = %+v", prepared)
	}
	if !strings.HasPrefix(prepared.RunPath, ".apex/runs/") {
		t.Fatalf("run path = %q, want project-relative .apex/runs path", prepared.RunPath)
	}
	if len(prepared.NextSteps) == 0 || !strings.Contains(strings.Join(prepared.NextSteps, "\n"), "apex benchmark evaluate") {
		t.Fatalf("next steps = %v, want honest CLI evaluation guidance", prepared.NextSteps)
	}

	runs, err := backend.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != prepared.RunID || runs[0].HasEvaluation || runs[0].Status != "READY" {
		t.Fatalf("runs = %+v", runs)
	}
	runDetail, err := backend.RunDetail(prepared.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if runDetail.Summary.ID != prepared.RunID || runDetail.Evaluation != nil || runDetail.WorkspaceFiles != 1 {
		t.Fatalf("run detail = %+v", runDetail)
	}

	skills, err := backend.ListSkills()
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 1 || skills[0].Path != "skills/helper-skill" || skills[0].Name != "helper-skill" || skills[0].Status != "valid" {
		t.Fatalf("skills = %+v", skills)
	}
	if skills[0].Description != "Helper skill." || skills[0].Files != 1 {
		t.Fatalf("skill summary metadata = %+v, want description and file count", skills[0])
	}
	skillDetail, err := backend.InspectSkill(skills[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if skillDetail.Status != "valid" || skillDetail.Description != "Helper skill." || skillDetail.Files != 1 || len(skillDetail.Findings) != 0 {
		t.Fatalf("skill detail = %+v", skillDetail)
	}

	settings, err := backend.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if settings.ConfigExists || settings.ProjectDir != workDir || settings.TimeoutSeconds != 120 || settings.PythonCommand != "python3" {
		t.Fatalf("initial settings = %+v", settings)
	}
	if len(settings.Adapters) != 1 || settings.Adapters[0].ID != "opencode" || len(settings.Notes) == 0 {
		t.Fatalf("settings adapters/notes = %+v", settings)
	}

	if _, err := backend.InitializeProject(); err != nil {
		t.Fatal(err)
	}
	settings, err = backend.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.ConfigExists || !settings.DirExists {
		t.Fatalf("settings after init = %+v", settings)
	}
	if _, err := backend.InitializeProject(); err == nil || !strings.Contains(err.Error(), "already initialized") {
		t.Fatalf("second InitializeProject error = %v, want already initialized", err)
	}
}

func TestTUIBackendEvaluatedRunsCompareAndDetails(t *testing.T) {
	workDir := t.TempDir()
	cliFileSuite(t, workDir)
	backend := newTUIBackend(Env{WorkDir: workDir})

	first, err := backend.PrepareRun("suite", "file-task")
	if err != nil {
		t.Fatal(err)
	}
	second, err := backend.PrepareRun("suite", "file-task")
	if err != nil {
		t.Fatal(err)
	}
	for _, prepared := range []struct {
		runID string
	}{{first.RunID}, {second.RunID}} {
		runDir := filepath.Join(workDir, ".apex", "runs", prepared.runID)
		if _, err := runner.Evaluate(context.Background(), runner.EvaluateOptions{RunDir: runDir}); err != nil {
			t.Fatalf("evaluate run %s: %v", prepared.runID, err)
		}
	}

	evaluated, err := backend.ListEvaluatedRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(evaluated) != 2 {
		t.Fatalf("evaluated runs = %+v, want 2", evaluated)
	}
	for _, run := range evaluated {
		if run.Status != "passed" || run.Score != 100 {
			t.Fatalf("evaluated run = %+v, want passed score 100", run)
		}
	}

	detail, err := backend.RunDetail(first.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Evaluation == nil || detail.Evaluation.Status != "passed" || len(detail.Checks) != 2 || !strings.Contains(detail.Evaluation.ReportMarkdown, "APEX-SkillBench Evaluation") {
		t.Fatalf("run detail evaluation = %+v", detail)
	}

	comparison, err := backend.CompareRuns(first.RunID, second.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.ComparisonID == "" || comparison.Valid || len(comparison.Findings) == 0 || !strings.Contains(comparison.ReportMarkdown, "APEX-SkillBench Comparison") {
		t.Fatalf("comparison = %+v, want persisted invalid comparison with findings", comparison)
	}
	if _, err := backend.CompareRuns(first.RunID, first.RunID); err == nil || !strings.Contains(err.Error(), "must be different") {
		t.Fatalf("same-run compare error = %v", err)
	}

	comparisons, err := backend.ListComparisons()
	if err != nil {
		t.Fatal(err)
	}
	if len(comparisons) != 1 || comparisons[0].ComparisonID != comparison.ComparisonID || comparisons[0].Valid {
		t.Fatalf("comparisons = %+v", comparisons)
	}
	comparisonDetail, err := backend.ComparisonDetail(comparison.ComparisonID)
	if err != nil {
		t.Fatal(err)
	}
	if comparisonDetail.ComparisonID != comparison.ComparisonID || comparisonDetail.Valid || len(comparisonDetail.Findings) == 0 {
		t.Fatalf("comparison detail = %+v", comparisonDetail)
	}

	runs, err := backend.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %+v, want 2", runs)
	}
	for _, run := range runs {
		if !run.HasEvaluation || run.EvaluationStatus != "passed" || run.EvaluationScore != 100 {
			t.Fatalf("run summary = %+v, want evaluation populated", run)
		}
	}

	overview, err := backend.Overview()
	if err != nil {
		t.Fatal(err)
	}
	if overview.TotalRuns != 2 || overview.EvaluatedRuns != 2 || overview.Suites != 1 || overview.Comparisons != 1 || overview.ValidComparisons != 0 {
		t.Fatalf("overview counts = %+v", overview)
	}
	if len(overview.LatestEvaluations) != 2 || overview.LatestEvaluations[0].Score != 100 || overview.LatestEvaluations[0].Status != "passed" {
		t.Fatalf("overview latest evaluations = %+v", overview.LatestEvaluations)
	}
	if len(overview.RecentActivity) < 3 {
		t.Fatalf("overview recent activity = %+v, want runs and comparison", overview.RecentActivity)
	}
	activityByKind := map[string]tui.ActivityItem{}
	for _, activity := range overview.RecentActivity {
		activityByKind[activity.Kind] = activity
	}
	if activityByKind["run"].SuiteID != "cli-exec-suite" || activityByKind["run"].TaskID != "file-task" {
		t.Fatalf("run activity identity = %+v, want suite and task columns", activityByKind["run"])
	}
	if activityByKind["comparison"].SuiteID != "cli-exec-suite" || activityByKind["comparison"].TaskID != "file-task" {
		t.Fatalf("comparison activity identity = %+v, want benchmark and task columns", activityByKind["comparison"])
	}

	reports, err := backend.ListReports()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 3 {
		t.Fatalf("reports = %+v, want 2 evaluation reports and 1 comparison report", reports)
	}
	kinds := map[string]int{}
	for _, report := range reports {
		kinds[report.Kind]++
		if report.ID == "" || report.Title == "" {
			t.Fatalf("report missing identifier: %+v", report)
		}
	}
	if kinds["evaluation"] != 2 || kinds["comparison"] != 1 {
		t.Fatalf("report kinds = %v", kinds)
	}
}
