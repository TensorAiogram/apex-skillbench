package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent/opencode"
	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
	"github.com/apex-skillbench/apex-skillbench/internal/config"
	"github.com/apex-skillbench/apex-skillbench/internal/evaluation"
	"github.com/apex-skillbench/apex-skillbench/internal/findings"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
	"github.com/apex-skillbench/apex-skillbench/internal/skills"
	"github.com/apex-skillbench/apex-skillbench/internal/tui"
)

const (
	maxDiscoveryDepth   = 8
	maxDiscoveryEntries = 5000
)

var errDiscoveryLimit = errors.New("project discovery limit reached")

// tuiBackend adapts the existing APEX-SkillBench services to the TUI's plain
// view-model interface. It performs only the same read-only inspection,
// workspace preparation, comparison persistence, and project initialization
// that the corresponding CLI commands perform. It never executes benchmark
// commands or AI agents.
type tuiBackend struct {
	workDir string
}

func newTUIBackend(env Env) tui.Backend {
	workDir := env.WorkDir
	if workDir == "" {
		workDir = "."
	}
	return &tuiBackend{workDir: workDir}
}

func (b *tuiBackend) Overview() (tui.OverviewView, error) {
	suites, err := b.ListSuites()
	if err != nil {
		return tui.OverviewView{}, err
	}
	skills, err := b.ListSkills()
	if err != nil {
		return tui.OverviewView{}, err
	}
	runs, err := b.ListRuns()
	if err != nil {
		return tui.OverviewView{}, err
	}
	comparisons, err := b.ListComparisons()
	if err != nil {
		return tui.OverviewView{}, err
	}
	settings, err := b.Settings()
	if err != nil {
		return tui.OverviewView{}, err
	}

	overview := tui.OverviewView{
		ConfigExists: settings.ConfigExists,
		Suites:       len(suites),
		Skills:       len(skills),
		Comparisons:  len(comparisons),
	}
	evaluations := make([]tui.EvaluationOutcome, 0)
	activity := make([]tui.ActivityItem, 0, len(runs)+len(comparisons))
	for _, run := range runs {
		overview.TotalRuns++
		if run.ReadError != "" {
			overview.UnreadableRuns++
			continue
		}
		status := run.Status
		detail := run.SuiteID + "/" + run.TaskID
		if run.HasEvaluation {
			overview.EvaluatedRuns++
			status = run.EvaluationStatus
			detail += fmt.Sprintf(" · evaluation %s (%.2f%%)", run.EvaluationStatus, run.EvaluationScore)
			evaluations = append(evaluations, tui.EvaluationOutcome{
				RunID:     run.ID,
				SuiteID:   run.SuiteID,
				TaskID:    run.TaskID,
				SkillID:   run.SkillID,
				AgentID:   run.AgentID,
				Model:     run.Model,
				Status:    run.EvaluationStatus,
				Score:     run.EvaluationScore,
				Timestamp: run.CreatedAt,
			})
		} else {
			detail += " · " + run.Status
		}
		timestamp := run.UpdatedAt
		if timestamp == "" {
			timestamp = run.CreatedAt
		}
		activity = append(activity, tui.ActivityItem{
			Kind:      "run",
			ID:        run.ID,
			SuiteID:   run.SuiteID,
			TaskID:    run.TaskID,
			Detail:    detail,
			Status:    status,
			Timestamp: timestamp,
		})
	}
	for _, comparison := range comparisons {
		validity := "invalid"
		if comparison.Valid {
			validity = "valid"
			overview.ValidComparisons++
		}
		detail := comparison.BenchmarkID + "/" + comparison.TaskID + " · " + validity
		if comparison.SkillID != "" {
			detail += " · skill " + comparison.SkillID
		}
		activity = append(activity, tui.ActivityItem{
			Kind:      "comparison",
			ID:        comparison.ComparisonID,
			SuiteID:   comparison.BenchmarkID,
			TaskID:    comparison.TaskID,
			Detail:    detail,
			Status:    validity,
			Timestamp: comparison.ComparedAt,
		})
	}
	sort.SliceStable(evaluations, func(i, j int) bool {
		return compareTimestampsDesc(evaluations[i].Timestamp, evaluations[j].Timestamp, evaluations[i].RunID, evaluations[j].RunID)
	})
	if len(evaluations) > 5 {
		evaluations = evaluations[:5]
	}
	overview.LatestEvaluations = evaluations
	sort.SliceStable(activity, func(i, j int) bool {
		return compareTimestampsDesc(activity[i].Timestamp, activity[j].Timestamp, activity[i].ID, activity[j].ID)
	})
	if len(activity) > 6 {
		activity = activity[:6]
	}
	overview.RecentActivity = activity
	if overview.UnreadableRuns > 0 {
		overview.Notes = append(overview.Notes, fmt.Sprintf("%d run director%s could not be read; its evaluation status is unavailable.", overview.UnreadableRuns, pluralSuffix(overview.UnreadableRuns)))
	}
	return overview, nil
}

func (b *tuiBackend) ListReports() ([]tui.ReportSummary, error) {
	runs, err := b.ListRuns()
	if err != nil {
		return nil, err
	}
	comparisons, err := b.ListComparisons()
	if err != nil {
		return nil, err
	}
	reports := make([]tui.ReportSummary, 0, len(runs)+len(comparisons))
	for _, run := range runs {
		if run.ReadError != "" || !run.HasEvaluation {
			continue
		}
		reports = append(reports, tui.ReportSummary{
			Kind:      "evaluation",
			ID:        run.ID,
			Title:     run.ID,
			Subtitle:  fmt.Sprintf("%s/%s · %s · %.2f%%", run.SuiteID, run.TaskID, run.EvaluationStatus, run.EvaluationScore),
			Status:    run.EvaluationStatus,
			CreatedAt: run.CreatedAt,
		})
	}
	for _, comparison := range comparisons {
		validity := "invalid"
		if comparison.Valid {
			validity = "valid"
		}
		subtitle := comparison.BenchmarkID + "/" + comparison.TaskID + " · " + validity
		if comparison.SkillID != "" {
			subtitle += " · skill " + comparison.SkillID
		}
		reports = append(reports, tui.ReportSummary{
			Kind:      "comparison",
			ID:        comparison.ComparisonID,
			Title:     comparison.ComparisonID,
			Subtitle:  subtitle,
			Status:    validity,
			CreatedAt: comparison.ComparedAt,
		})
	}
	sort.SliceStable(reports, func(i, j int) bool {
		return compareTimestampsDesc(reports[i].CreatedAt, reports[j].CreatedAt, reports[i].ID, reports[j].ID)
	})
	return reports, nil
}

func pluralSuffix(count int) string {
	if count == 1 {
		return "y"
	}
	return "ies"
}

func (b *tuiBackend) ListSuites() ([]tui.SuiteSummary, error) {
	summaries := make([]tui.SuiteSummary, 0)
	seen := make(map[string]bool)
	err := b.walkProject(func(absDir, display string) bool {
		if !directoryHasFile(absDir, benchmark.SuiteFileName) {
			return false
		}
		if !seen[display] {
			seen[display] = true
			summaries = append(summaries, tui.SuiteSummary{Path: display})
		}
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("cannot discover benchmark suites: %w", err)
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].Path < summaries[j].Path })
	return summaries, nil
}

func (b *tuiBackend) InspectSuite(path string) (tui.SuiteDetail, error) {
	location := resolvePath(b.workDir, path)
	report := benchmark.Inspect(location)
	detail := suiteDetailFromReport(filepath.Clean(path), report)
	return detail, nil
}

func (b *tuiBackend) PrepareRun(suitePath, taskID string) (tui.PrepareResult, error) {
	cfg, err := loadProjectConfig(b.workDir)
	if err != nil {
		return tui.PrepareResult{}, err
	}
	runsDir := filepath.Join(b.workDir, config.DirName, "runs")
	run, err := runner.Prepare(runner.PrepareOptions{
		SuitePath: resolvePath(b.workDir, suitePath),
		TaskID:    taskID,
		RunsDir:   runsDir,
		Config:    cfg,
	})
	if err != nil {
		return tui.PrepareResult{}, err
	}
	runDir := filepath.Join(runsDir, run.ID)
	displayRun := relativeDisplay(b.workDir, runDir)
	result := tui.PrepareResult{
		RunID:     run.ID,
		RunPath:   displayRun,
		RunDir:    displayRun,
		TaskID:    run.TaskID,
		Status:    string(run.Status),
		AgentTask: run.Submission != nil,
	}
	if result.AgentTask {
		result.NextSteps = []string{
			"apex benchmark agent-run " + displayRun + " --adapter opencode --allow-agent-execution",
			"apex benchmark evaluate " + displayRun + "   (add --allow-commands if the task has command checks)",
			"apex benchmark report " + displayRun + " --markdown",
		}
	} else {
		result.NextSteps = []string{
			"apex benchmark evaluate " + displayRun + "   (add --allow-commands if the task has command checks)",
			"apex benchmark report " + displayRun + " --markdown",
		}
	}
	return result, nil
}

func (b *tuiBackend) ListEvaluatedRuns() ([]tui.EvaluatedRun, error) {
	runsDir := filepath.Join(b.workDir, config.DirName, "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []tui.EvaluatedRun{}, nil
		}
		return nil, err
	}
	out := make([]tui.EvaluatedRun, 0)
	for _, entry := range entries {
		if !entry.Type().IsDir() {
			continue
		}
		runDir := filepath.Join(runsDir, entry.Name())
		r, err := runner.LoadRun(runDir)
		if err != nil {
			return nil, fmt.Errorf("cannot read run %q: %w", entry.Name(), err)
		}
		eval, err := evaluation.ReadEvaluationStrict(runDir)
		if err != nil {
			if errors.Is(err, evaluation.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("cannot read evaluation for run %q: %w", entry.Name(), err)
		}
		skillID := ""
		if len(eval.Skills) > 0 {
			skillID = eval.Skills[0].ID
		} else if r.Skill != nil {
			skillID = r.Skill.ID
		}
		out = append(out, tui.EvaluatedRun{
			ID:        r.ID,
			SuiteID:   r.Suite.ID,
			TaskID:    r.TaskID,
			AgentID:   eval.Agent.ID,
			Model:     eval.Model,
			SkillID:   skillID,
			Status:    eval.Status,
			Score:     eval.Task.Score,
			CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return compareTimestampsDesc(out[i].CreatedAt, out[j].CreatedAt, out[i].ID, out[j].ID)
	})
	return out, nil
}

func (b *tuiBackend) CompareRuns(baselineID, candidateID string) (tui.ComparisonView, error) {
	if baselineID == candidateID {
		return tui.ComparisonView{}, fmt.Errorf("baseline and Skill-enabled runs must be different")
	}
	baseDir, err := b.runDir(baselineID)
	if err != nil {
		return tui.ComparisonView{}, err
	}
	skillDir, err := b.runDir(candidateID)
	if err != nil {
		return tui.ComparisonView{}, err
	}
	base, err := evaluation.ReadEvaluationStrict(baseDir)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return tui.ComparisonView{}, fmt.Errorf("baseline evaluation not found for run %q; run apex benchmark evaluate first", baselineID)
		}
		return tui.ComparisonView{}, fmt.Errorf("cannot read baseline evaluation for run %q: %w", baselineID, err)
	}
	skillResult, err := evaluation.ReadEvaluationStrict(skillDir)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return tui.ComparisonView{}, fmt.Errorf("Skill-enabled evaluation not found for run %q; run apex benchmark evaluate first", candidateID)
		}
		return tui.ComparisonView{}, fmt.Errorf("cannot read Skill-enabled evaluation for run %q: %w", candidateID, err)
	}
	comparison, err := evaluation.Compare(base, skillResult, time.Now())
	if err != nil {
		return tui.ComparisonView{}, err
	}
	apexDir := filepath.Join(b.workDir, config.DirName)
	if err := evaluation.WriteComparisonAtomically(apexDir, comparison); err != nil {
		return tui.ComparisonView{}, err
	}
	return comparisonViewFromResult(comparison)
}

func (b *tuiBackend) ListComparisons() ([]tui.ComparisonSummary, error) {
	apexDir := filepath.Join(b.workDir, config.DirName)
	comparisonsDir := filepath.Join(apexDir, evaluation.ComparisonsDirName)
	entries, err := os.ReadDir(comparisonsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []tui.ComparisonSummary{}, nil
		}
		return nil, err
	}
	out := make([]tui.ComparisonSummary, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsDir() {
			continue
		}
		comparison, err := evaluation.ReadComparisonStrict(apexDir, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("cannot read comparison %q: %w", entry.Name(), err)
		}
		out = append(out, tui.ComparisonSummary{
			ComparisonID: comparison.ComparisonID,
			BenchmarkID:  comparison.BenchmarkID,
			TaskID:       comparison.TaskID,
			SkillID:      comparison.SkillID,
			ComparedAt:   comparison.ComparedAt.UTC().Format(time.RFC3339Nano),
			Valid:        comparison.Valid,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return compareTimestampsDesc(out[i].ComparedAt, out[j].ComparedAt, out[i].ComparisonID, out[j].ComparisonID)
	})
	return out, nil
}

func (b *tuiBackend) ComparisonDetail(id string) (tui.ComparisonView, error) {
	apexDir := filepath.Join(b.workDir, config.DirName)
	comparison, err := evaluation.ReadComparisonStrict(apexDir, id)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return tui.ComparisonView{}, fmt.Errorf("comparison %q not found", id)
		}
		return tui.ComparisonView{}, err
	}
	return comparisonViewFromResult(comparison)
}

func (b *tuiBackend) ListRuns() ([]tui.RunSummary, error) {
	runsDir := filepath.Join(b.workDir, config.DirName, "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []tui.RunSummary{}, nil
		}
		return nil, err
	}
	out := make([]tui.RunSummary, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsDir() {
			continue
		}
		runDir := filepath.Join(runsDir, entry.Name())
		r, err := runner.LoadRun(runDir)
		if err != nil {
			out = append(out, tui.RunSummary{ID: entry.Name(), ReadError: err.Error()})
			continue
		}
		var eval *evaluation.Result
		var readErr string
		eval, err = evaluation.ReadEvaluationStrict(runDir)
		if err != nil {
			if !errors.Is(err, evaluation.ErrNotFound) {
				readErr = "evaluation unreadable: " + err.Error()
				eval = nil
			}
		}
		summary := runSummaryFromRun(r, eval)
		if readErr != "" {
			summary.ReadError = readErr
		}
		out = append(out, summary)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return compareTimestampsDesc(out[i].CreatedAt, out[j].CreatedAt, out[i].ID, out[j].ID)
	})
	return out, nil
}

func (b *tuiBackend) RunDetail(id string) (tui.RunDetail, error) {
	runDir, err := b.runDir(id)
	if err != nil {
		return tui.RunDetail{}, err
	}
	r, err := runner.LoadRun(runDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return tui.RunDetail{}, fmt.Errorf("run %q not found", id)
		}
		return tui.RunDetail{}, fmt.Errorf("cannot read run %q: %w", id, err)
	}

	var evalResult *evaluation.Result
	evalResult, err = evaluation.ReadEvaluationStrict(runDir)
	if err != nil && !errors.Is(err, evaluation.ErrNotFound) {
		return tui.RunDetail{}, fmt.Errorf("cannot read evaluation for run %q: %w", id, err)
	}
	var evalView *tui.EvaluationView
	if evalResult != nil {
		converted, err := evaluationViewFromResult(evalResult)
		if err != nil {
			return tui.RunDetail{}, err
		}
		evalView = &converted
	}

	summary := runSummaryFromRun(r, evalResult)
	detail := tui.RunDetail{
		Summary:        summary,
		RunDir:         relativeDisplay(b.workDir, runDir),
		WorkspaceFiles: r.Workspace.FileCount,
		WorkspaceBytes: r.Workspace.TotalBytes,
		Evaluation:     evalView,
	}
	if evalView != nil {
		detail.Checks = evalView.Checks
		detail.Findings = evalView.Findings
	}
	if r.AgentState != nil {
		detail.AgentState = string(r.AgentState.Status)
		if r.AgentState.Error != nil {
			detail.Notes = append(detail.Notes, fmt.Sprintf("Agent error %s: %s", r.AgentState.Error.Code, r.AgentState.Error.Message))
		}
	} else if r.Submission != nil {
		detail.AgentState = "not run"
	}
	for _, runErr := range r.Errors {
		detail.Notes = append(detail.Notes, fmt.Sprintf("Run error %s: %s", runErr.Code, runErr.Message))
	}
	return detail, nil
}

func (b *tuiBackend) ListSkills() ([]tui.SkillSummary, error) {
	out := make([]tui.SkillSummary, 0)
	seen := make(map[string]bool)
	err := b.walkProject(func(absDir, display string) bool {
		if !directoryHasFile(absDir, skills.SkillFileName) {
			return false
		}
		if seen[display] {
			return true
		}
		seen[display] = true
		report := skills.Inspect(absDir)
		summary := tui.SkillSummary{
			Path:   display,
			Status: statusLabel(report.Status),
		}
		if report.Skill != nil {
			summary.Name = report.Skill.Name
			summary.Description = report.Skill.Description
			summary.AllowedTools = report.Skill.AllowedTools
			summary.Files = report.Skill.Directory.Files
		}
		out = append(out, summary)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("cannot discover Skills: %w", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (b *tuiBackend) InspectSkill(path string) (tui.SkillDetail, error) {
	dir := resolvePath(b.workDir, path)
	report := skills.Inspect(dir)
	return skillDetailFromReport(filepath.Clean(path), report), nil
}

func (b *tuiBackend) Settings() (tui.SettingsView, error) {
	cfg, err := loadProjectConfig(b.workDir)
	if err != nil {
		return tui.SettingsView{}, err
	}
	apexDir := filepath.Join(b.workDir, config.DirName)
	cfgPath := filepath.Join(apexDir, config.FileName)
	dirExists := false
	if info, err := os.Stat(apexDir); err == nil && info.IsDir() {
		dirExists = true
	}
	configExists := false
	if info, err := os.Lstat(cfgPath); err == nil && info.Mode().IsRegular() {
		configExists = true
	}

	adapter := tui.AgentAdapterView{
		ID:          opencode.AdapterID,
		Description: "Runs the local OpenCode CLI for tasks that define an agent prompt. Execution is not sandboxed.",
		Binary:      "opencode",
	}
	if found, err := exec.LookPath("opencode"); err == nil {
		adapter.Available = true
		adapter.Binary = found
		adapter.Note = "Found on PATH. The CLI version and isolation requirements are checked when the adapter runs."
	} else {
		adapter.Note = "Not found on PATH. Install OpenCode or pass --opencode-bin to apex benchmark agent-run."
	}

	notes := []string{
		"Settings are read-only in the TUI. Edit .apex/config.yaml directly to change runner or evaluator settings.",
		"Runner evaluation and agent execution require explicit CLI authorization flags and are not OS sandboxes.",
	}
	if !configExists {
		notes = append(notes, "No .apex/config.yaml was found; the values above are built-in defaults. Press i to initialize the project.")
	}

	return tui.SettingsView{
		ProjectDir:           b.workDir,
		ConfigPath:           filepath.Join(config.DirName, config.FileName),
		DirExists:            dirExists,
		ConfigExists:         configExists,
		SchemaVersion:        cfg.SchemaVersion,
		TimeoutSeconds:       cfg.Runner.TimeoutSeconds,
		MaxOutputBytes:       cfg.Runner.MaxOutputBytes,
		PythonEnabled:        cfg.Evaluator.PythonEnabled,
		PythonCommand:        cfg.Evaluator.PythonCommand,
		PythonTimeoutSeconds: cfg.Evaluator.PythonTimeoutSeconds,
		Adapters:             []tui.AgentAdapterView{adapter},
		Notes:                notes,
	}, nil
}

func (b *tuiBackend) InitializeProject() (string, error) {
	cfgPath := filepath.Join(b.workDir, config.DirName, config.FileName)
	if _, err := os.Lstat(cfgPath); err == nil {
		return "", fmt.Errorf("project is already initialized at %s", filepath.Join(config.DirName, config.FileName))
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := initProject(b.workDir, io.Discard); err != nil {
		return "", err
	}
	return "Initialized APEX-SkillBench project in .apex", nil
}

func (b *tuiBackend) runDir(id string) (string, error) {
	if len(id) > 96 || !runIDFilterPattern.MatchString(id) {
		return "", fmt.Errorf("invalid run ID %q", id)
	}
	return filepath.Join(b.workDir, config.DirName, "runs", id), nil
}

// walkProject visits project directories with bounded depth and entry counts.
// Generated run/comparison data and common dependency directories are skipped.
// The callback returns true when it has matched a directory and its subtree
// should not be searched further.
func (b *tuiBackend) walkProject(found func(absDir, display string) bool) error {
	root := b.workDir
	count := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == root {
				return walkErr
			}
			return nil
		}
		count++
		if count > maxDiscoveryEntries {
			return errDiscoveryLimit
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		cleanRel := filepath.ToSlash(rel)
		if rel != "." {
			base := filepath.Base(rel)
			if d.IsDir() && skipDiscoveryDirectory(cleanRel, base) {
				return filepath.SkipDir
			}
			if d.IsDir() && strings.Count(cleanRel, "/")+1 > maxDiscoveryDepth {
				return filepath.SkipDir
			}
		}
		if !d.IsDir() {
			return nil
		}
		if found(p, relativeDisplay(root, p)) {
			return filepath.SkipDir
		}
		return nil
	})
	if errors.Is(err, errDiscoveryLimit) || errors.Is(err, fs.SkipAll) {
		return nil
	}
	return err
}

func skipDiscoveryDirectory(cleanRel, base string) bool {
	switch cleanRel {
	case ".apex/runs", ".apex/comparisons", ".apex/cache":
		return true
	}
	switch base {
	case "node_modules", "vendor", "bin", "dist":
		return true
	}
	if strings.HasPrefix(base, ".") && cleanRel != ".apex" {
		return true
	}
	return false
}

func directoryHasFile(dir, name string) bool {
	info, err := os.Lstat(filepath.Join(dir, name))
	return err == nil && !info.IsDir()
}

func relativeDisplay(workDir, path string) string {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(workDir, abs)
	}
	rel, err := filepath.Rel(workDir, abs)
	if err != nil {
		return filepath.Clean(path)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Clean(abs)
	}
	return filepath.Clean(rel)
}

func compareTimestampsDesc(a, b, aID, bID string) bool {
	at, aerr := time.Parse(time.RFC3339Nano, a)
	bt, berr := time.Parse(time.RFC3339Nano, b)
	if aerr == nil && berr == nil && !at.Equal(bt) {
		return at.After(bt)
	}
	if a == "" && b != "" {
		return false
	}
	if a != "" && b == "" {
		return true
	}
	if aID == bID {
		return false
	}
	return aID > bID
}

func suiteDetailFromReport(path string, report benchmark.Report) tui.SuiteDetail {
	errorCount, warningCount := report.Counts()
	detail := tui.SuiteDetail{
		Path:         path,
		Status:       statusLabel(report.Status),
		Findings:     tuiFindings(report.Findings),
		ErrorCount:   errorCount,
		WarningCount: warningCount,
	}
	if report.Suite == nil {
		return detail
	}
	suite := report.Suite
	detail.SuiteID = suite.ID
	detail.Name = suite.Name
	detail.Version = suite.Version
	detail.Description = suite.Description
	detail.Tasks = make([]tui.TaskSummary, 0, len(suite.Tasks))
	for _, task := range suite.Tasks {
		detail.Tasks = append(detail.Tasks, tui.TaskSummary{
			ID:             task.ID,
			Name:           task.Name,
			Category:       string(task.Category),
			Difficulty:     string(task.Difficulty),
			CheckCount:     len(task.Evaluation.Checks),
			HasAgent:       task.Agent != nil,
			TimeoutSeconds: task.TimeoutSeconds,
		})
	}
	return detail
}

func skillDetailFromReport(path string, report skills.Report) tui.SkillDetail {
	errorCount, warningCount := report.Counts()
	detail := tui.SkillDetail{
		Path:         path,
		Status:       statusLabel(report.Status),
		Findings:     tuiFindings(report.Findings),
		ErrorCount:   errorCount,
		WarningCount: warningCount,
	}
	if report.Skill == nil {
		return detail
	}
	s := report.Skill
	detail.Name = s.Name
	detail.Description = s.Description
	detail.License = s.License
	detail.Compatibility = s.Compatibility
	detail.AllowedTools = s.AllowedTools
	detail.ContentHash = s.ContentHash
	detail.BodyLines = s.BodyLines
	detail.Files = s.Directory.Files
	detail.Symlinks = s.Directory.Symlinks
	detail.TotalBytes = s.Directory.TotalBytes
	if len(s.Metadata) > 0 {
		detail.Metadata = make(map[string]string, len(s.Metadata))
		for k, v := range s.Metadata {
			detail.Metadata[k] = v
		}
	}
	detail.UnknownFields = append([]string(nil), s.UnknownFields...)
	return detail
}

func tuiFindings(in []findings.Finding) []tui.Finding {
	out := make([]tui.Finding, 0, len(in))
	for _, f := range in {
		location := f.Path
		if f.Line > 0 {
			location = fmt.Sprintf("%s:%d", f.Path, f.Line)
		}
		out = append(out, tui.Finding{
			Severity:    string(f.Severity),
			Code:        f.RuleID,
			Location:    location,
			Message:     f.Message,
			Remediation: f.Remediation,
		})
	}
	return out
}

func tuiEvaluationFindings(in []evaluation.Finding) []tui.Finding {
	out := make([]tui.Finding, 0, len(in))
	for _, f := range in {
		out = append(out, tui.Finding{
			Severity: f.Severity,
			Code:     f.Code,
			Message:  f.Message,
		})
	}
	return out
}

func tuiComparisonFindings(in []evaluation.ComparisonFinding) []tui.Finding {
	out := make([]tui.Finding, 0, len(in))
	for _, f := range in {
		out = append(out, tui.Finding{
			Severity: f.Severity,
			Code:     f.Code,
			Message:  f.Message,
		})
	}
	return out
}

func evaluationViewFromResult(r *evaluation.Result) (tui.EvaluationView, error) {
	reportMarkdown, err := evaluation.RenderMarkdown(r)
	if err != nil {
		return tui.EvaluationView{}, err
	}
	checks := make([]tui.CheckView, 0, len(r.Task.Checks))
	for _, check := range r.Task.Checks {
		checks = append(checks, tui.CheckView{
			ID:          check.ID,
			Type:        string(check.Type),
			Status:      check.Status,
			Weight:      check.Weight,
			Explanation: check.Explanation,
			Expected:    check.Expected,
			Actual:      check.Actual,
			Error:       check.Error,
		})
	}
	return tui.EvaluationView{
		EvaluationID:   r.EvaluationID,
		Status:         r.Status,
		BenchmarkID:    r.BenchmarkID,
		TaskID:         r.TaskID,
		AgentID:        r.Agent.ID,
		AgentVersion:   r.Agent.Version,
		Model:          r.Model,
		Score:          r.Task.Score,
		MaximumScore:   r.Task.MaximumScore,
		Passed:         r.Task.Passed,
		Failed:         r.Task.Failed,
		Skipped:        r.Task.Skipped,
		Unavailable:    r.Task.Unavailable,
		Errors:         r.Task.Errors,
		Checks:         checks,
		Findings:       tuiEvaluationFindings(r.Findings),
		ReportMarkdown: string(reportMarkdown),
	}, nil
}

func comparisonViewFromResult(r *evaluation.ComparisonResult) (tui.ComparisonView, error) {
	reportMarkdown, err := evaluation.RenderComparisonMarkdown(r)
	if err != nil {
		return tui.ComparisonView{}, err
	}
	keys := make([]string, 0, len(r.Metrics))
	for name := range r.Metrics {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	metrics := make([]tui.ComparisonMetric, 0, len(keys))
	for _, name := range keys {
		metric := r.Metrics[name]
		metrics = append(metrics, tui.ComparisonMetric{
			Name:       name,
			Available:  metric.Available,
			Baseline:   cloneFloat(metric.Baseline),
			Skill:      cloneFloat(metric.Skill),
			Difference: cloneFloat(metric.Difference),
			Relative:   cloneFloat(metric.RelativePercent),
			Unit:       metric.Unit,
		})
	}
	view := tui.ComparisonView{
		ComparisonID:   r.ComparisonID,
		BenchmarkID:    r.BenchmarkID,
		TaskID:         r.TaskID,
		SkillID:        r.SkillID,
		AgentID:        r.Agent.ID,
		Model:          r.Model,
		ComparedAt:     r.ComparedAt.UTC().Format(time.RFC3339Nano),
		Valid:          r.Valid,
		SampleCount:    r.SampleCount,
		Metrics:        metrics,
		Findings:       tuiComparisonFindings(r.Findings),
		ReportMarkdown: string(reportMarkdown),
	}
	if len(r.BaselineRunIDs) > 0 {
		view.BaselineRunID = r.BaselineRunIDs[0]
	}
	if len(r.SkillRunIDs) > 0 {
		view.SkillRunID = r.SkillRunIDs[0]
	}
	return view, nil
}

func cloneFloat(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func runSummaryFromRun(r *runner.Run, eval *evaluation.Result) tui.RunSummary {
	summary := tui.RunSummary{
		ID:           r.ID,
		SuiteID:      r.Suite.ID,
		SuiteVersion: r.Suite.Version,
		TaskID:       r.TaskID,
		Status:       string(r.Status),
		CreatedAt:    r.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:    r.UpdatedAt.UTC().Format(time.RFC3339Nano),
		AgentTask:    r.Submission != nil || r.AgentState != nil,
	}
	if r.AgentState != nil {
		summary.AgentStatus = string(r.AgentState.Status)
		summary.AgentID = r.AgentState.Adapter
	}
	if r.Skill != nil {
		summary.SkillID = r.Skill.ID
	} else if len(r.Skills) > 0 {
		summary.SkillID = r.Skills[0].ID
	}
	if eval != nil {
		summary.HasEvaluation = true
		summary.EvaluationStatus = eval.Status
		summary.EvaluationScore = eval.Task.Score
		if summary.AgentID == "" {
			summary.AgentID = eval.Agent.ID
		}
		summary.Model = eval.Model
		if summary.SkillID == "" && len(eval.Skills) > 0 {
			summary.SkillID = eval.Skills[0].ID
		}
	}
	return summary
}
