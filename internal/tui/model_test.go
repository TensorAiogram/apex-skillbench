package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type fakeBackend struct{}

type suitePreviewBackend struct {
	fakeBackend
	details map[string]SuiteDetail
}

func (b *suitePreviewBackend) InspectSuite(path string) (SuiteDetail, error) {
	if detail, ok := b.details[path]; ok {
		return detail, nil
	}
	return SuiteDetail{Path: path, Status: "invalid"}, nil
}

func (fakeBackend) Overview() (OverviewView, error)          { return OverviewView{}, nil }
func (fakeBackend) ListReports() ([]ReportSummary, error)    { return nil, nil }
func (fakeBackend) ListSuites() ([]SuiteSummary, error)      { return nil, nil }
func (fakeBackend) InspectSuite(string) (SuiteDetail, error) { return SuiteDetail{}, nil }
func (fakeBackend) PrepareRun(string, string) (PrepareResult, error) {
	return PrepareResult{}, nil
}
func (fakeBackend) ListEvaluatedRuns() ([]EvaluatedRun, error)         { return nil, nil }
func (fakeBackend) CompareRuns(string, string) (ComparisonView, error) { return ComparisonView{}, nil }
func (fakeBackend) ListComparisons() ([]ComparisonSummary, error)      { return nil, nil }
func (fakeBackend) ComparisonDetail(string) (ComparisonView, error)    { return ComparisonView{}, nil }
func (fakeBackend) ListRuns() ([]RunSummary, error)                    { return nil, nil }
func (fakeBackend) RunDetail(string) (RunDetail, error)                { return RunDetail{}, nil }
func (fakeBackend) ListSkills() ([]SkillSummary, error)                { return nil, nil }
func (fakeBackend) InspectSkill(string) (SkillDetail, error)           { return SkillDetail{}, nil }
func (fakeBackend) Settings() (SettingsView, error)                    { return SettingsView{}, nil }
func (fakeBackend) InitializeProject() (string, error)                 { return "initialized", nil }

func keyMsg(key string) tea.KeyMsg {
	switch key {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "ctrl+b":
		return tea.KeyMsg{Type: tea.KeyCtrlB}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	case "ctrl+d":
		return tea.KeyMsg{Type: tea.KeyCtrlD}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	}
}

func apply(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	updated, ok := next.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want Model", next)
	}
	return updated, cmd
}

func press(t *testing.T, m Model, key string) (Model, tea.Cmd) {
	t.Helper()
	return apply(t, m, keyMsg(key))
}

func typeText(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		m, _ = press(t, m, string(r))
	}
	return m
}

func readyModel(t *testing.T) Model {
	t.Helper()
	m := New(Options{Backend: fakeBackend{}, Version: "test"})
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: OverviewView{ConfigExists: true}})
	return m
}

func isQuitCmd(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func requireContains(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
}

func TestOverviewInitialLoadAndDashboardNavigation(t *testing.T) {
	m := New(Options{Backend: fakeBackend{}, Version: "test"})
	if m.screen != ScreenOverview {
		t.Fatalf("initial screen = %v, want overview", m.screen)
	}
	if !m.loading || m.loadLabel != "Loading project overview..." {
		t.Fatalf("initial load state loading=%v label=%q", m.loading, m.loadLabel)
	}
	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init did not schedule initial overview load")
	}
	requireContains(t, m.View(), "APEX / SKILLBENCH", "Loading project overview...")

	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: OverviewView{ConfigExists: true}})
	if m.loading || m.overview == nil || !m.projectConfigExists {
		t.Fatalf("overview loaded state loading=%v overview=%v config=%v", m.loading, m.overview, m.projectConfigExists)
	}
	requireContains(t, m.View(), "APEX / SKILLBENCH", "vtest", "Overview", "WORKSPACE", "project configured")

	// Digit shortcuts switch between all seven sections.
	cases := []struct {
		key    string
		screen Screen
		label  string
		title  string
	}{
		{"1", ScreenOverview, "Loading project overview...", "Overview"},
		{"2", ScreenBenchmarkLab, "Discovering benchmark suites...", "Benchmark Lab"},
		{"3", ScreenABExperiments, "Loading evaluated runs...", "A/B Experiments"},
		{"4", ScreenSkillLibrary, "Discovering Skill directories...", "Skill Library"},
		{"5", ScreenResultsAnalytics, "Loading prepared runs...", "Results & Analytics"},
		{"6", ScreenReports, "Loading reports...", "Reports"},
		{"7", ScreenSettingsAgents, "Loading settings...", "Agents & Settings"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			m := readyModel(t)
			m, cmd := press(t, m, tc.key)
			if m.screen != tc.screen {
				t.Fatalf("screen = %v, want %v", m.screen, tc.screen)
			}
			if !m.loading || cmd == nil {
				t.Fatalf("loading=%v cmd=%v, want loading with command", m.loading, cmd)
			}
			if m.loadLabel != tc.label {
				t.Fatalf("load label = %q, want %q", m.loadLabel, tc.label)
			}
			requireContains(t, m.View(), "APEX / SKILLBENCH", tc.title, "esc cancel")
		})
	}

	// [ and ] move to previous/next sections, wrapping.
	m = readyModel(t)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = press(t, m, "]")
	if m.screen != ScreenBenchmarkLab {
		t.Fatalf("] screen = %v, want benchmark lab", m.screen)
	}
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, suites: nil})
	m, _ = press(t, m, "[")
	if m.screen != ScreenOverview {
		t.Fatalf("[ screen = %v, want overview", m.screen)
	}
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: OverviewView{}})
	m, _ = press(t, m, "[")
	if m.screen != ScreenSettingsAgents {
		t.Fatalf("wrapping [ screen = %v, want settings", m.screen)
	}

	// Sidebar focus and activation.
	m = readyModel(t)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = press(t, m, "left")
	if !m.focusSidebar {
		t.Fatal("left did not focus sidebar")
	}
	m, _ = press(t, m, "j")
	if m.sidebarCursor != 1 {
		t.Fatalf("sidebar cursor = %d, want 1", m.sidebarCursor)
	}
	m, _ = press(t, m, "k")
	if m.sidebarCursor != 0 {
		t.Fatalf("sidebar cursor = %d, want 0", m.sidebarCursor)
	}
	m, _ = press(t, m, "j")
	m, cmd := press(t, m, "enter")
	if m.screen != ScreenBenchmarkLab || m.focusSidebar || cmd == nil {
		t.Fatalf("sidebar enter screen=%v focus=%v cmd=%v", m.screen, m.focusSidebar, cmd)
	}

	// Sidebar is not focused/available on narrow terminals, but compact nav is.
	narrow := readyModel(t)
	narrow, _ = apply(t, narrow, tea.WindowSizeMsg{Width: 60, Height: 20})
	if narrow.layout().sidebar {
		t.Fatal("sidebar should be hidden at 60x20")
	}
	if !narrow.layout().compactNav {
		t.Fatal("compact nav should be shown at 60x20")
	}
	narrow, _ = press(t, narrow, "left")
	if narrow.focusSidebar {
		t.Fatal("left should not focus sidebar when hidden")
	}

	// Quit keys.
	fresh := readyModel(t)
	_, cmd = press(t, fresh, "q")
	if !isQuitCmd(cmd) {
		t.Fatalf("q returned %T, want quit", cmd)
	}
	fresh = readyModel(t)
	_, cmd = press(t, fresh, "ctrl+c")
	if !isQuitCmd(cmd) {
		t.Fatalf("ctrl+c returned %T, want quit", cmd)
	}
	fresh = readyModel(t)
	fresh, cmd = press(t, fresh, "esc")
	if fresh.screen != ScreenOverview || cmd != nil {
		t.Fatalf("esc on overview changed screen=%v cmd=%v", fresh.screen, cmd)
	}
}

func TestOverviewRailCollapseAndExpand(t *testing.T) {
	m := readyModel(t)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 136, Height: 40})
	if m.layout().sidebarWidth != 22 {
		t.Fatalf("expanded sidebar width = %d, want compact 22-column rail", m.layout().sidebarWidth)
	}
	view := m.View()
	requireContains(t, view, "Results & Analytics", "Agents & Settings", "ctrl+b collapse")
	if strings.Contains(view, "Results & Analyti…") {
		t.Fatalf("expanded rail truncates section label:\n%s", view)
	}

	m, _ = press(t, m, "ctrl+b")
	if !m.sidebarCollapsed || m.layout().sidebarWidth != 8 {
		t.Fatalf("collapsed state=%v sidebar width=%d", m.sidebarCollapsed, m.layout().sidebarWidth)
	}
	requireContains(t, m.View(), "OV", "LAB", "A/B", "SKL", "RES", "RPT", "CFG", "ctrl+b expand")
	assertViewFits(t, m.View(), 136, 40)

	m, _ = press(t, m, "left")
	if !m.focusSidebar {
		t.Fatal("left did not focus the collapsed rail")
	}
	m, _ = press(t, m, "down")
	if m.sidebarCursor != 1 {
		t.Fatalf("collapsed rail cursor=%d, want 1", m.sidebarCursor)
	}
	m, _ = press(t, m, "ctrl+b")
	if m.sidebarCollapsed || m.focusSidebar {
		t.Fatalf("expand state collapsed=%v focused=%v", m.sidebarCollapsed, m.focusSidebar)
	}
}

func TestOverviewTableSelectionAndContextualInspectors(t *testing.T) {
	overview := OverviewView{
		ConfigExists: true,
		RecentActivity: []ActivityItem{
			{Kind: "run", ID: "run-01-long-identifier", SuiteID: "suite-alpha", TaskID: "task-quote", Status: "passed", Timestamp: "2026-02-02T10:30:00Z"},
			{Kind: "comparison", ID: "comparison-0123456789abcdef", SuiteID: "suite-alpha", TaskID: "task-quote", Status: "valid", Timestamp: "2026-02-02T10:31:00Z"},
			{Kind: "run", ID: "run-03", SuiteID: "suite-beta", TaskID: "task-a", Status: "ready", Timestamp: "2026-02-02T10:29:00Z"},
			{Kind: "run", ID: "run-04", SuiteID: "suite-beta", TaskID: "task-b", Status: "ready", Timestamp: "2026-02-02T10:28:00Z"},
			{Kind: "run", ID: "run-05", SuiteID: "suite-gamma", TaskID: "task-c", Status: "ready", Timestamp: "2026-02-02T10:27:00Z"},
			{Kind: "run", ID: "run-06", SuiteID: "suite-gamma", TaskID: "task-d", Status: "ready", Timestamp: "2026-02-02T10:26:00Z"},
		},
		LatestEvaluations: []EvaluationOutcome{
			{RunID: "run-01-long-identifier", SuiteID: "suite-alpha", TaskID: "task-quote", Status: "passed", Score: 96.5, Timestamp: "2026-02-02T10:30:00Z"},
		},
	}
	m := New(Options{Backend: fakeBackend{}})
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 136, Height: 40})
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: overview})
	requireContains(t, m.View(), "RUN ID", "TASK", "SUITE", "STATUS", "UPDATED", "task-quote", "suite-alpha", "10:31")

	m, _ = press(t, m, "down")
	if m.activityCursor != 1 || m.overviewFocusEval {
		t.Fatalf("activity selection cursor=%d evalFocus=%v", m.activityCursor, m.overviewFocusEval)
	}
	if !strings.Contains(m.detailContent, "›CMP") {
		t.Fatalf("selected comparison row lacks clear selection marker:\n%s", m.detailContent)
	}
	m, cmd := press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Opening comparison details..." {
		t.Fatalf("comparison inspect loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	m, _ = apply(t, m, overviewComparisonDetailLoadedMsg{
		seq:    m.seq,
		detail: ComparisonView{ComparisonID: "comparison-0123456789abcdef", Valid: true, SampleCount: 1},
	})
	if m.screen != ScreenResultsAnalytics || m.resultsMode != resultsComparisonDetail || !m.overviewReturn {
		t.Fatalf("overview comparison inspector screen=%v mode=%v return=%v", m.screen, m.resultsMode, m.overviewReturn)
	}
	requireContains(t, m.View(), "Comparison inspector", "comparison-0123456789abcdef")
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview || !m.loading {
		t.Fatalf("return from overview comparison screen=%v loading=%v", m.screen, m.loading)
	}
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: overview})

	m, _ = press(t, m, "up")
	m, cmd = press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Opening run details..." {
		t.Fatalf("run inspect loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	m, _ = apply(t, m, overviewRunDetailLoadedMsg{seq: m.seq, detail: RunDetail{Summary: RunSummary{ID: "run-01-long-identifier"}}})
	if m.screen != ScreenResultsAnalytics || m.resultsMode != resultsRunDetail || !m.overviewReturn {
		t.Fatalf("overview run inspector screen=%v mode=%v return=%v", m.screen, m.resultsMode, m.overviewReturn)
	}
	m, _ = press(t, m, "esc")
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: overview})

	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 64, Height: 20})
	m.viewport.GotoTop()
	m, _ = press(t, m, "tab")
	if !m.overviewFocusEval {
		t.Fatal("tab did not move focus to the latest-evaluation table")
	}
	if m.viewport.YOffset == 0 {
		t.Fatal("moving table focus did not reveal the selected evaluation row in a short terminal")
	}
	requireContains(t, m.View(), "Latest evaluations", "96.50%")
	m, _ = press(t, m, "down")
	if m.evaluationCursor != 0 {
		t.Fatalf("evaluation cursor = %d, want clamped zero for one row", m.evaluationCursor)
	}
	m, _ = press(t, m, "enter")
	if !m.loading || m.loadLabel != "Opening run details..." {
		t.Fatalf("evaluation inspect loading=%v label=%q", m.loading, m.loadLabel)
	}
}

func TestOverviewScreenContentAndEmptyStates(t *testing.T) {
	longID := "run-01-long-identifier"
	shortID := middleTruncate(longID, 12)
	if ansi.StringWidth(shortID) > 12 || !strings.HasPrefix(shortID, "run-") || !strings.HasSuffix(shortID, "tifier") || !strings.Contains(shortID, "…") {
		t.Fatalf("middle-truncated run ID = %q, want stable prefix/suffix within 12 columns", shortID)
	}
	overview := OverviewView{
		ConfigExists:     true,
		TotalRuns:        7,
		EvaluatedRuns:    3,
		UnreadableRuns:   1,
		Suites:           2,
		Skills:           4,
		Comparisons:      2,
		ValidComparisons: 1,
		RecentActivity: []ActivityItem{
			{Kind: "run", ID: "run-7", SuiteID: "suite", TaskID: "task", Detail: "evaluation passed (95.00%)", Status: "passed", Timestamp: "2026-01-03T00:00:00Z"},
			{Kind: "comparison", ID: "cmp-1", SuiteID: "suite", TaskID: "task", Detail: "valid", Status: "valid", Timestamp: "2026-01-02T00:00:00Z"},
		},
		LatestEvaluations: []EvaluationOutcome{
			{RunID: "run-7", SuiteID: "suite", TaskID: "task", SkillID: "helper", AgentID: "opencode", Model: "m1", Status: "passed", Score: 95, Timestamp: "2026-01-03T00:00:00Z"},
		},
		Notes: []string{"1 run directory could not be read; its evaluation status is unavailable."},
	}
	m := New(Options{Backend: fakeBackend{}, Version: "test"})
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 140, Height: 50})
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: overview})
	if m.loading || m.overview == nil {
		t.Fatalf("overview state loading=%v overview=%v", m.loading, m.overview)
	}
	requireContains(t, m.View(),
		"Project configured",
		"Total runs: 7",
		"Evaluated runs: 3",
		"Available suites: 2",
		"Registered Skills: 4",
		"Comparisons: 2",
		"Valid comparisons: 1",
		"Recent activity",
		"RUN",
		"run-7",
		"CMP",
		"cmp-1",
		"Latest evaluations",
		"run-7",
		"95.00%",
		"could not be read",
	)

	empty := New(Options{Backend: fakeBackend{}, Version: "test"})
	empty, _ = apply(t, empty, tea.WindowSizeMsg{Width: 140, Height: 50})
	empty, _ = apply(t, empty, overviewLoadedMsg{seq: empty.seq, overview: OverviewView{}})
	emptyView := empty.View()
	if strings.Contains(emptyView, "<run-path>") {
		t.Fatalf("Overview still displays a placeholder run path:\n%s", emptyView)
	}
	requireContains(t, emptyView,
		"Project not initialized",
		"Total runs: 0",
		"Evaluated runs: 0",
		"Available suites: 0",
		"Registered Skills: 0",
		"Comparisons: 0",
		"No runs or comparisons recorded yet.",
		"No evaluated runs yet.",
		"apex benchmark evaluate",
	)

	// Overview refresh key triggers a fresh load and errors can be retried.
	empty, cmd := press(t, empty, "r")
	if !empty.loading || cmd == nil || empty.loadLabel != "Loading project overview..." {
		t.Fatalf("overview refresh loading=%v label=%q cmd=%v", empty.loading, empty.loadLabel, cmd)
	}
	empty, _ = apply(t, empty, overviewLoadedMsg{seq: empty.seq, err: errors.New("overview failed")})
	if empty.err == nil {
		t.Fatal("overview error not recorded")
	}
	requireContains(t, empty.View(), "overview failed", "r retry")
	empty, cmd = press(t, empty, "r")
	if empty.err != nil || !empty.loading || cmd == nil || empty.loadLabel != "Loading project overview..." {
		t.Fatalf("overview retry err=%v loading=%v label=%q cmd=%v", empty.err, empty.loading, empty.loadLabel, cmd)
	}
}

func TestBenchmarkLabFlow(t *testing.T) {
	m := readyModel(t)
	m, cmd := press(t, m, "2")
	if cmd == nil {
		t.Fatal("opening Benchmark Lab did not start a load command")
	}
	m, previewCmd := apply(t, m, suitesLoadedMsg{seq: m.seq, suites: []SuiteSummary{{Path: "benchmarks/one"}, {Path: "benchmarks/two"}}})
	if previewCmd != nil {
		m, _ = apply(t, m, previewCmd())
	}
	if m.loading || len(m.suites) != 2 || m.rbMode != rbList {
		t.Fatalf("unexpected suites state: loading=%v suites=%d mode=%v", m.loading, len(m.suites), m.rbMode)
	}
	requireContains(t, m.View(), "benchmarks/one", "benchmarks/two", "Benchmark Lab")

	m, _ = press(t, m, "down")
	if m.suiteCursor != 1 {
		t.Fatalf("suite cursor=%d, want 1", m.suiteCursor)
	}
	m, cmd = press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Inspecting benchmark suite..." {
		t.Fatalf("inspect state loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	detail := SuiteDetail{
		Path:         "benchmarks/two",
		Status:       "valid",
		SuiteID:      "sample",
		Name:         "Sample suite",
		Version:      "1.0.0",
		Tasks:        []TaskSummary{{ID: "task-a", Name: "Task A", CheckCount: 1}, {ID: "task-b", Name: "Task B", CheckCount: 2, HasAgent: true}},
		Findings:     []Finding{{Severity: "warning", Code: "w1", Message: "sample warning"}},
		WarningCount: 1,
	}
	m, _ = apply(t, m, suiteInspectedMsg{seq: m.seq, path: detail.Path, detail: detail})
	if m.rbMode != rbDetail || m.suiteDetail == nil || m.taskCursor != 0 {
		t.Fatalf("inspect result mode=%v detail=%v cursor=%d", m.rbMode, m.suiteDetail, m.taskCursor)
	}
	requireContains(t, m.View(), "Benchmark suite", "Suite ID: sample", "Status: valid", "task-a", "task-b", "▶ task-a", "sample warning")

	m, _ = press(t, m, "down")
	if m.taskCursor != 1 {
		t.Fatalf("task cursor=%d, want 1", m.taskCursor)
	}
	m, cmd = press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Preparing benchmark run..." {
		t.Fatalf("prepare state loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	prepared := PrepareResult{
		RunID:     "run-1",
		RunPath:   ".apex/runs/run-1",
		TaskID:    "task-b",
		Status:    "READY",
		AgentTask: true,
		NextSteps: []string{"apex benchmark agent-run .apex/runs/run-1 --adapter opencode --allow-agent-execution"},
	}
	m, _ = apply(t, m, runPreparedMsg{seq: m.seq, result: prepared})
	if m.rbMode != rbPrepared || m.prepared == nil {
		t.Fatalf("prepared mode=%v result=%v", m.rbMode, m.prepared)
	}
	requireContains(t, m.View(), "Run prepared", "run-1", ".apex/runs/run-1", "task-b", "READY", "agent-run", "Nothing was executed")

	m, _ = press(t, m, "esc")
	if m.rbMode != rbDetail {
		t.Fatalf("esc from prepared mode=%v, want detail", m.rbMode)
	}
	m, _ = press(t, m, "esc")
	if m.rbMode != rbList || m.suiteDetail != nil {
		t.Fatalf("esc from detail mode=%v detail=%v", m.rbMode, m.suiteDetail)
	}
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview {
		t.Fatalf("esc from suite list screen=%v, want overview", m.screen)
	}
}

func TestBenchmarkLabRejectsInvalidSuiteAndShowsNotice(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "2")
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, suites: []SuiteSummary{{Path: "bad"}}})
	m, _ = press(t, m, "enter")
	m, _ = apply(t, m, suiteInspectedMsg{seq: m.seq, path: "bad", detail: SuiteDetail{Path: "bad", Status: "invalid", Tasks: []TaskSummary{{ID: "t1"}}}})
	m, cmd := press(t, m, "enter")
	if m.loading || cmd != nil {
		t.Fatalf("invalid suite enter started load: loading=%v cmd=%v", m.loading, cmd)
	}
	if !m.noticeIsError || !strings.Contains(m.notice, "invalid") {
		t.Fatalf("notice=%q isError=%v, want invalid error", m.notice, m.noticeIsError)
	}
	requireContains(t, m.View(), "! This suite is invalid")
}

func TestBenchmarkLabSelectionLoadsActualSuiteInspector(t *testing.T) {
	backend := &suitePreviewBackend{details: map[string]SuiteDetail{
		"suite-alpha": {
			Path: "suite-alpha", Status: "valid", Name: "Pricing accuracy",
			Description: "Deterministic pricing benchmark.",
			Tasks:       []TaskSummary{{ID: "price-001", Name: "Calculate a tiered quote", CheckCount: 3}},
		},
		"suite-beta": {
			Path: "suite-beta", Status: "valid with warnings", Name: "Support quality",
			Tasks: []TaskSummary{{ID: "support-001", Name: "Resolve a refund request", CheckCount: 2, HasAgent: true}},
		},
	}}
	m := New(Options{Backend: backend})
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: OverviewView{ConfigExists: true}})
	m, _ = press(t, m, "2")
	m, previewCmd := apply(t, m, suitesLoadedMsg{seq: m.seq, suites: []SuiteSummary{{Path: "suite-alpha"}, {Path: "suite-beta"}}})
	if !m.suitePreviewLoading || previewCmd == nil {
		t.Fatalf("suite preview start loading=%v cmd=%v", m.suitePreviewLoading, previewCmd)
	}
	m, _ = apply(t, m, previewCmd())
	if m.suitePreview == nil || m.suitePreview.Name != "Pricing accuracy" {
		t.Fatalf("suite preview = %+v", m.suitePreview)
	}
	requireContains(t, m.View(), "Pricing accuracy", "price-001", "3 checks")
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 64, Height: 20})
	if !m.layout().stacked {
		t.Fatalf("64x20 layout should stack the suite inspector: %+v", m.layout())
	}
	assertViewFits(t, m.View(), 64, 20)
	requireContains(t, m.View(), "Suite Inspector", "Tasks · 1", "price-001")
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})

	// Cursor movement starts an independent preview request. A stale response
	// must not replace the details for the currently selected suite.
	m, oldPreviewCmd := press(t, m, "down")
	if m.suiteCursor != 1 || !m.suitePreviewLoading || oldPreviewCmd == nil {
		t.Fatalf("selection change cursor=%d loading=%v cmd=%v", m.suiteCursor, m.suitePreviewLoading, oldPreviewCmd)
	}
	oldMsg := oldPreviewCmd()
	m, currentPreviewCmd := press(t, m, "up")
	if m.suiteCursor != 0 || currentPreviewCmd == nil {
		t.Fatalf("selection return cursor=%d cmd=%v", m.suiteCursor, currentPreviewCmd)
	}
	m, _ = apply(t, m, oldMsg)
	if m.suitePreview != nil || !m.suitePreviewLoading {
		t.Fatalf("stale preview was accepted: preview=%+v loading=%v", m.suitePreview, m.suitePreviewLoading)
	}
	m, _ = apply(t, m, currentPreviewCmd())
	if m.suitePreview == nil || m.suitePreview.Name != "Pricing accuracy" || m.suitePreviewLoading {
		t.Fatalf("current suite preview = %+v loading=%v", m.suitePreview, m.suitePreviewLoading)
	}
}

func TestBenchmarkLabEmptyStateAndSplitLayouts(t *testing.T) {
	m := readyModel(t)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = press(t, m, "2")
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, suites: []SuiteSummary{{Path: "suite-a"}}})
	if !m.layout().split {
		t.Fatal("expected split layout at 120x30")
	}
	requireContains(t, m.View(), "Benchmark Suites", "Suite Inspector", "suite-a", "Inspecting selected suite metadata")

	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	if m.layout().split {
		t.Fatal("unexpected split layout at 40x12")
	}
	view := m.View()
	requireContains(t, view, "suite-a")
	if strings.Contains(view, "Suite Inspector") {
		t.Fatalf("narrow layout should not render preview panel:\n%s", view)
	}

	empty := readyModel(t)
	empty, _ = press(t, empty, "2")
	empty, _ = apply(t, empty, suitesLoadedMsg{seq: empty.seq, suites: nil})
	requireContains(t, empty.View(), "No benchmark suites found", "Press p to enter a suite path")

	// Path input workflow.
	empty, _ = press(t, empty, "p")
	if empty.inputTarget != inputSuitePath {
		t.Fatalf("path input target=%v, want suite", empty.inputTarget)
	}
	empty = typeText(t, empty, "q")
	if empty.pathInput.Value() != "q" {
		t.Fatalf("path input value=%q, want q", empty.pathInput.Value())
	}
	if _, cmd := press(t, empty, "q"); isQuitCmd(cmd) {
		t.Fatal("typing q in path input quit the app")
	}
	requireContains(t, empty.View(), "Open benchmark suite by path", "enter confirm")
	empty, cmd := press(t, empty, "enter")
	if !empty.loading || empty.inputTarget != inputNone || cmd == nil {
		t.Fatalf("path confirm loading=%v input=%v cmd=%v", empty.loading, empty.inputTarget, cmd)
	}
}

func TestABExperimentsFlowAndSameRunRejection(t *testing.T) {
	runs := []EvaluatedRun{
		{ID: "run-1", SuiteID: "suite", TaskID: "task", AgentID: "opencode", Model: "m1", Status: "passed", Score: 80, CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "run-2", SuiteID: "suite", TaskID: "task", AgentID: "opencode", Model: "m1", SkillID: "helper", Status: "passed", Score: 90, CreatedAt: "2026-01-02T00:00:00Z"},
	}
	m := readyModel(t)
	m, _ = press(t, m, "3")
	m, _ = apply(t, m, evaluatedRunsLoadedMsg{seq: m.seq, runs: runs})
	if m.abMode != abPickBaseline || len(m.evaluatedRuns) != 2 {
		t.Fatalf("evaluated runs mode=%v count=%d", m.abMode, len(m.evaluatedRuns))
	}
	requireContains(t, m.View(), "Step 1 of 2", "run-1", "run-2", "score 80.00%", "score 90.00%")

	m, _ = press(t, m, "enter")
	if m.abMode != abPickCandidate || m.abBaseline != 0 || m.abCursor != 1 {
		t.Fatalf("baseline selection mode=%v baseline=%d cursor=%d", m.abMode, m.abBaseline, m.abCursor)
	}
	requireContains(t, m.View(), "Step 2 of 2", "Baseline: run-1")

	m, cmd := press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Creating comparison..." {
		t.Fatalf("compare loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	baseScore, skillScore, diff, rel := 80.0, 90.0, 10.0, 12.5
	comparison := ComparisonView{
		ComparisonID:  "comparison-0123456789abcdef",
		BenchmarkID:   "suite",
		TaskID:        "task",
		SkillID:       "helper",
		BaselineRunID: "run-1",
		SkillRunID:    "run-2",
		AgentID:       "opencode",
		Model:         "m1",
		ComparedAt:    "2026-01-03T00:00:00Z",
		Valid:         true,
		SampleCount:   1,
		Metrics: []ComparisonMetric{{
			Name: "task_score", Available: true,
			Baseline: &baseScore, Skill: &skillScore, Difference: &diff, Relative: &rel, Unit: "percent",
		}},
		ReportMarkdown: "# Comparison report",
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 140, Height: 45})
	m, _ = apply(t, m, comparisonCreatedMsg{seq: m.seq, comparison: comparison})
	if m.abMode != abResult || m.comparison == nil {
		t.Fatalf("comparison result mode=%v comparison=%v", m.abMode, m.comparison)
	}
	requireContains(t, m.View(), "comparison-0123456789abcdef", "Valid comparison: true", "task_score", "Baseline  80", "Δ  10", "# Comparison report")

	m, _ = press(t, m, "esc")
	if m.abMode != abPickBaseline || m.comparison != nil || m.abBaseline != -1 {
		t.Fatalf("esc from result mode=%v baseline=%d comparison=%v", m.abMode, m.abBaseline, m.comparison)
	}
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview {
		t.Fatalf("esc from baseline screen=%v, want overview", m.screen)
	}

	// Only one evaluated run: selecting it as baseline then candidate is refused.
	single := readyModel(t)
	single, _ = press(t, single, "3")
	single, _ = apply(t, single, evaluatedRunsLoadedMsg{seq: single.seq, runs: runs[:1]})
	single, _ = press(t, single, "enter")
	single, cmd = press(t, single, "enter")
	if single.loading || cmd != nil || !single.noticeIsError || !strings.Contains(single.notice, "must be different") {
		t.Fatalf("same-run state loading=%v cmd=%v notice=%q error=%v", single.loading, cmd, single.notice, single.noticeIsError)
	}
	requireContains(t, single.View(), "! Baseline and Skill-enabled runs must be different.")
	single, _ = press(t, single, "esc")
	if single.abMode != abPickBaseline {
		t.Fatalf("esc from candidate mode=%v, want baseline", single.abMode)
	}
	single, _ = press(t, single, "esc")
	if single.screen != ScreenOverview {
		t.Fatalf("esc from baseline screen=%v, want overview", single.screen)
	}
}

func TestABExperimentsEmptyStateAndWidePreview(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "3")
	m, _ = apply(t, m, evaluatedRunsLoadedMsg{seq: m.seq, runs: nil})
	requireContains(t, m.View(), "No evaluated runs available", "verified", "evaluation artifacts.", "apex benchmark evaluate", "The TUI does not execute benchmarks or agents")

	wide := readyModel(t)
	wide, _ = apply(t, wide, tea.WindowSizeMsg{Width: 120, Height: 30})
	wide, _ = press(t, wide, "3")
	wide, _ = apply(t, wide, evaluatedRunsLoadedMsg{seq: wide.seq, runs: []EvaluatedRun{{ID: "run-a", SuiteID: "s", TaskID: "t", Status: "passed", Score: 10}}})
	requireContains(t, wide.View(), "Evaluated Runs", "Experiment Setup", "Step 1 of 2")
}

func TestSkillLibraryFlowAndPathInput(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "4")
	m, _ = apply(t, m, skillsLoadedMsg{seq: m.seq, skills: []SkillSummary{
		{Path: "skills/one", Name: "one", Description: "First Skill description", Status: "valid", AllowedTools: "Read", Files: 2},
		{Path: "skills/two", Status: "invalid"},
	}})
	if m.loading || len(m.skills) != 2 || m.skillsMode != skillsList {
		t.Fatalf("skills state loading=%v count=%d mode=%v", m.loading, len(m.skills), m.skillsMode)
	}
	requireContains(t, m.View(), "one", "valid", "First Skill description", "2 files", "skills/two", "invalid")

	m, _ = press(t, m, "down")
	if m.skillCursor != 1 {
		t.Fatalf("skill cursor=%d, want 1", m.skillCursor)
	}
	m, cmd := press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Inspecting Skill directory..." {
		t.Fatalf("skill inspect loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	detail := SkillDetail{
		Path:         "skills/two",
		Status:       "valid with warnings",
		Name:         "two",
		Description:  "A sample Skill",
		AllowedTools: "Read",
		ContentHash:  "abc123",
		BodyLines:    12,
		Files:        2,
		TotalBytes:   100,
		Metadata:     map[string]string{"owner": "qa"},
		Findings:     []Finding{{Severity: "warning", Code: "w1", Message: "sample warning"}},
		WarningCount: 1,
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 140, Height: 45})
	m, _ = apply(t, m, skillInspectedMsg{seq: m.seq, path: detail.Path, detail: detail})
	if m.skillsMode != skillsDetail || m.skillDetail == nil {
		t.Fatalf("skill detail mode=%v detail=%v", m.skillsMode, m.skillDetail)
	}
	requireContains(t, m.View(), "Skill details", "A sample Skill", "Allowed tools: Read", "owner: qa", "sample warning", "format and structure only")

	m, _ = press(t, m, "esc")
	if m.skillsMode != skillsList || m.skillDetail != nil {
		t.Fatalf("esc skill detail mode=%v detail=%v", m.skillsMode, m.skillDetail)
	}

	// Path input owns regular keys, so q must not quit.
	m, _ = press(t, m, "p")
	if m.inputTarget != inputSkillPath {
		t.Fatalf("path input target=%v, want skill", m.inputTarget)
	}
	m = typeText(t, m, "q")
	if m.pathInput.Value() != "q" {
		t.Fatalf("path input value=%q, want q", m.pathInput.Value())
	}
	requireContains(t, m.View(), "Inspect Skill directory by path", "enter confirm", "q")

	m, _ = press(t, m, "enter")
	if !m.loading || m.inputTarget != inputNone || m.seq == 0 {
		t.Fatalf("path confirm loading=%v input=%v seq=%d", m.loading, m.inputTarget, m.seq)
	}
	m, _ = apply(t, m, skillInspectedMsg{seq: m.seq, path: "q", detail: SkillDetail{Path: "q", Status: "invalid", Findings: []Finding{{Severity: "error", Code: "missing", Message: "SKILL.md is missing"}}}})
	if m.skillsMode != skillsDetail || m.loading {
		t.Fatalf("manual path detail mode=%v loading=%v", m.skillsMode, m.loading)
	}
	m, _ = press(t, m, "esc")

	m, _ = press(t, m, "p")
	m, _ = press(t, m, "enter")
	if !m.noticeIsError || m.notice != "Path is required." || m.inputTarget != inputSkillPath {
		t.Fatalf("empty path notice=%q error=%v input=%v", m.notice, m.noticeIsError, m.inputTarget)
	}
	m, _ = press(t, m, "esc")
	if m.inputTarget != inputNone || m.notice != "" {
		t.Fatalf("esc input target=%v notice=%q", m.inputTarget, m.notice)
	}
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview {
		t.Fatalf("esc from skills list screen=%v, want overview", m.screen)
	}
}

func TestSkillLibraryEmptyState(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "4")
	m, _ = apply(t, m, skillsLoadedMsg{seq: m.seq, skills: nil})
	requireContains(t, m.View(), "No Skills discovered", "Press p to enter a Skill directory path", "read-only")
}

func TestResultsAnalyticsFlowSortFilterTabs(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "5")
	runs := []RunSummary{
		{ID: "run-1", SuiteID: "suite", TaskID: "task", Status: "COMPLETED", HasEvaluation: true, EvaluationStatus: "passed", EvaluationScore: 100, AgentStatus: "completed", SkillID: "helper", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "run-2", SuiteID: "suite", TaskID: "task", Status: "READY", CreatedAt: "2026-01-03T00:00:00Z"},
		{ID: "run-bad", ReadError: "corrupt run.json", CreatedAt: "2026-01-02T00:00:00Z"},
	}
	m, _ = apply(t, m, runsLoadedMsg{seq: m.seq, runs: runs})
	if m.loading || m.resultsMode != resultsRuns || len(m.runs) != 3 {
		t.Fatalf("runs state loading=%v mode=%v count=%d", m.loading, m.resultsMode, len(m.runs))
	}
	requireContains(t, m.View(), "run-1", "score 100.00%", "run-bad", "unreadable", "corrupt", "Sort: Recent", "Filter: All")

	// Sort cycles Recent -> Score -> Status -> Recent; highest score first.
	m, _ = press(t, m, "s")
	if m.runSort != runSortScore {
		t.Fatalf("sort after s = %v, want score", m.runSort)
	}
	visible := m.visibleRuns()
	if len(visible) != 3 || visible[0].ID != "run-1" {
		t.Fatalf("score sort order = %+v", visible)
	}
	requireContains(t, m.View(), "Sort: Score")
	m, _ = press(t, m, "s")
	if m.runSort != runSortStatus {
		t.Fatalf("sort second s = %v, want status", m.runSort)
	}
	m, _ = press(t, m, "s")
	if m.runSort != runSortRecent {
		t.Fatalf("sort third s = %v, want recent", m.runSort)
	}

	// Filter cycles All -> Evaluated -> Unevaluated -> All.
	m, _ = press(t, m, "f")
	if m.runFilter != runFilterEvaluated {
		t.Fatalf("filter after f = %v, want evaluated", m.runFilter)
	}
	if got := m.visibleRuns(); len(got) != 1 || got[0].ID != "run-1" {
		t.Fatalf("evaluated filter = %+v", got)
	}
	requireContains(t, m.View(), "Filter: Evaluated")
	m, _ = press(t, m, "f")
	if m.runFilter != runFilterUnevaluated {
		t.Fatalf("filter second f = %v, want unevaluated", m.runFilter)
	}
	if got := m.visibleRuns(); len(got) != 2 {
		t.Fatalf("unevaluated filter count = %d, want 2", len(got))
	}
	m, _ = press(t, m, "f")
	if m.runFilter != runFilterAll {
		t.Fatalf("filter third f = %v, want all", m.runFilter)
	}

	// Select run-1 deterministically (recent sort puts newest first: run-2, run-bad, run-1).
	for i, run := range m.visibleRuns() {
		if run.ID == "run-1" {
			m.runCursor = i
		}
	}
	m, cmd := press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Loading run details..." {
		t.Fatalf("run detail loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	runDetail := RunDetail{
		Summary:        runs[0],
		RunDir:         ".apex/runs/run-1",
		AgentState:     "completed",
		WorkspaceFiles: 3,
		WorkspaceBytes: 42,
		Checks:         []CheckView{{ID: "check-1", Type: "command", Status: "passed", Weight: 1, Explanation: "command exit code matched"}},
		Findings:       []Finding{{Severity: "info", Code: "f1", Message: "sample finding"}},
		Notes:          []string{"Run error sample: ignored"},
		Evaluation: &EvaluationView{
			EvaluationID:   "eval-1",
			Status:         "passed",
			BenchmarkID:    "suite",
			TaskID:         "task",
			AgentID:        "opencode",
			Score:          100,
			MaximumScore:   1,
			Passed:         1,
			Checks:         []CheckView{{ID: "check-1", Type: "command", Status: "passed", Weight: 1, Explanation: "command exit code matched"}},
			Findings:       []Finding{{Severity: "info", Code: "f1", Message: "sample finding"}},
			ReportMarkdown: "# Evaluation report",
		},
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 100, Height: 80})
	m, _ = apply(t, m, runDetailLoadedMsg{seq: m.seq, detail: runDetail})
	if m.resultsMode != resultsRunDetail || m.runDetail == nil {
		t.Fatalf("run detail mode=%v detail=%v", m.resultsMode, m.runDetail)
	}
	requireContains(t, m.View(), "Run details", "run-1", "Score: 100.00%", "check-1", "sample finding", "# Evaluation report", "Workspace: 3 file(s), 42 byte(s)")

	m, _ = press(t, m, "esc")
	if m.resultsMode != resultsRuns || m.runDetail != nil {
		t.Fatalf("esc run detail mode=%v detail=%v", m.resultsMode, m.runDetail)
	}

	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, cmd = press(t, m, "tab")
	if m.resultsMode != resultsComparisons || !m.loading || cmd == nil || m.loadLabel != "Loading comparisons..." {
		t.Fatalf("comparisons tab mode=%v loading=%v label=%q cmd=%v", m.resultsMode, m.loading, m.loadLabel, cmd)
	}
	m, _ = apply(t, m, comparisonsLoadedMsg{seq: m.seq, comparisons: []ComparisonSummary{
		{ComparisonID: "comparison-0123456789abcdef", BenchmarkID: "suite", TaskID: "task", SkillID: "helper", ComparedAt: "2026-01-03T00:00:00Z", Valid: true},
	}})
	if m.loading || !m.comparisonsLoaded || len(m.comparisons) != 1 {
		t.Fatalf("comparisons state loading=%v loaded=%v count=%d", m.loading, m.comparisonsLoaded, len(m.comparisons))
	}
	requireContains(t, m.View(), "comparison-0123456789abcdef", "valid")

	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 140, Height: 45})
	requireContains(t, m.View(), "Comparison Preview", "Benchmark: suite", "Task: task", "Skill: helper")
	m, cmd = press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Loading comparison details..." {
		t.Fatalf("comparison detail loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	comparison := ComparisonView{
		ComparisonID:   "comparison-0123456789abcdef",
		BenchmarkID:    "suite",
		TaskID:         "task",
		SkillID:        "helper",
		BaselineRunID:  "run-1",
		SkillRunID:     "run-2",
		Valid:          false,
		SampleCount:    1,
		Metrics:        []ComparisonMetric{{Name: "task_score", Available: false}},
		Findings:       []Finding{{Severity: "high", Code: "same_run", Message: "baseline and Skill-enabled runs must be separate runs"}},
		ReportMarkdown: "# Comparison report",
	}
	m, _ = apply(t, m, comparisonLoadedMsg{seq: m.seq, detail: comparison})
	if m.resultsMode != resultsComparisonDetail || m.comparisonDetail == nil {
		t.Fatalf("comparison detail mode=%v detail=%v", m.resultsMode, m.comparisonDetail)
	}
	requireContains(t, m.View(), "Valid comparison: false", "task_score", "Unavailable", "same_run", "This comparison is not valid", "fabricated", "# Comparison report")

	m, _ = press(t, m, "esc")
	if m.resultsMode != resultsComparisons || m.comparisonDetail != nil {
		t.Fatalf("esc comparison detail mode=%v detail=%v", m.resultsMode, m.comparisonDetail)
	}
	m, cmd = press(t, m, "tab")
	if m.resultsMode != resultsRuns || m.loading || cmd != nil {
		t.Fatalf("tab back to runs mode=%v loading=%v cmd=%v", m.resultsMode, m.loading, cmd)
	}
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview {
		t.Fatalf("esc from results screen=%v, want overview", m.screen)
	}
}

func TestResultsEmptyStateAndSplitPreview(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "5")
	m, _ = apply(t, m, runsLoadedMsg{seq: m.seq, runs: nil})
	requireContains(t, m.View(), "No prepared runs found", "apex benchmark prepare")

	wide := readyModel(t)
	wide, _ = apply(t, wide, tea.WindowSizeMsg{Width: 120, Height: 30})
	wide, _ = press(t, wide, "5")
	wide, _ = apply(t, wide, runsLoadedMsg{seq: wide.seq, runs: []RunSummary{{ID: "run-1", SuiteID: "s", TaskID: "t", Status: "READY"}}})
	requireContains(t, wide.View(), "Runs", "Run Preview", "run-1", "Press Enter to load checks")
}

func TestReportsSectionFlow(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "6")
	reports := []ReportSummary{
		{Kind: "evaluation", ID: "run-1", Title: "run-1", Subtitle: "suite/task · passed · 100.00%", Status: "passed", CreatedAt: "2026-01-02T00:00:00Z"},
		{Kind: "comparison", ID: "comparison-1", Title: "comparison-1", Subtitle: "suite/task · valid", Status: "valid", CreatedAt: "2026-01-03T00:00:00Z"},
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = apply(t, m, reportsLoadedMsg{seq: m.seq, reports: reports})
	if m.loading || m.reportMode != reportsList || len(m.reports) != 2 {
		t.Fatalf("reports state loading=%v mode=%v count=%d", m.loading, m.reportMode, len(m.reports))
	}
	requireContains(t, m.View(), "Reports", "Report Preview", "run-1", "comparison-1", "EVAL", "CMP", "valid")

	m, cmd := press(t, m, "down")
	if m.reportCursor != 1 || cmd != nil {
		t.Fatalf("report cursor=%d cmd=%v", m.reportCursor, cmd)
	}
	m, cmd = press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Loading comparison report..." {
		t.Fatalf("comparison report load loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	comparison := ComparisonView{
		ComparisonID:   "comparison-1",
		BenchmarkID:    "suite",
		TaskID:         "task",
		BaselineRunID:  "run-1",
		SkillRunID:     "run-2",
		Valid:          true,
		SampleCount:    1,
		ReportMarkdown: "# Stored comparison report",
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 140, Height: 45})
	m, _ = apply(t, m, reportComparisonLoadedMsg{seq: m.seq, detail: comparison})
	if m.reportMode != reportsDetail || m.reportKind != "comparison" || m.reportComparisonDetail == nil {
		t.Fatalf("comparison report state mode=%v kind=%q detail=%v", m.reportMode, m.reportKind, m.reportComparisonDetail)
	}
	requireContains(t, m.View(), "Comparison report", "comparison-1", "Valid comparison: true", "Stored comparison report")

	m, _ = press(t, m, "esc")
	if m.reportMode != reportsList || m.reportKind != "" {
		t.Fatalf("esc report detail mode=%v kind=%q", m.reportMode, m.reportKind)
	}
	m, _ = press(t, m, "up")
	m, cmd = press(t, m, "enter")
	if !m.loading || cmd == nil || m.loadLabel != "Loading evaluation report..." {
		t.Fatalf("evaluation report load loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	runDetail := RunDetail{
		Summary: RunSummary{ID: "run-1", SuiteID: "suite", TaskID: "task", Status: "COMPLETED", HasEvaluation: true, EvaluationStatus: "passed", EvaluationScore: 100},
		Evaluation: &EvaluationView{
			Status: "passed", Score: 100, MaximumScore: 1, Passed: 1,
			ReportMarkdown: "# Stored evaluation report",
		},
	}
	m, _ = apply(t, m, reportRunLoadedMsg{seq: m.seq, detail: runDetail})
	if m.reportMode != reportsDetail || m.reportKind != "evaluation" || m.reportRunDetail == nil {
		t.Fatalf("evaluation report state mode=%v kind=%q detail=%v", m.reportMode, m.reportKind, m.reportRunDetail)
	}
	requireContains(t, m.View(), "Evaluation report", "run-1", "Score: 100.00%", "Stored evaluation report")

	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview {
		t.Fatalf("esc from reports list screen=%v, want overview", m.screen)
	}

	empty := readyModel(t)
	empty, _ = press(t, empty, "6")
	empty, _ = apply(t, empty, reportsLoadedMsg{seq: empty.seq, reports: nil})
	requireContains(t, empty.View(), "No reports available yet", "Evaluation reports appear", "Comparison reports appear", "does not execute", "fabricate")

	detail := readyModel(t)
	detail, _ = press(t, detail, "6")
	detail, _ = apply(t, detail, reportsLoadedMsg{seq: detail.seq, reports: []ReportSummary{{Kind: "evaluation", ID: "run-9", Title: "run-9"}}})
	detail, _ = press(t, detail, "enter")
	detail, _ = apply(t, detail, reportRunLoadedMsg{seq: detail.seq, err: errors.New("report unreadable")})
	if detail.err == nil {
		t.Fatal("report error not recorded")
	}
	detail, cmd = press(t, detail, "r")
	if detail.err != nil || !detail.loading || cmd == nil || detail.loadLabel != "Loading evaluation report..." {
		t.Fatalf("report retry err=%v loading=%v label=%q cmd=%v", detail.err, detail.loading, detail.loadLabel, cmd)
	}
}

func TestSettingsAgentsFlow(t *testing.T) {
	settings := SettingsView{
		ProjectDir:           "/tmp/project",
		ConfigPath:           ".apex/config.yaml",
		ConfigExists:         false,
		SchemaVersion:        1,
		TimeoutSeconds:       120,
		MaxOutputBytes:       1048576,
		PythonEnabled:        false,
		PythonCommand:        "python3",
		PythonTimeoutSeconds: 30,
		Adapters: []AgentAdapterView{{
			ID: "opencode", Description: "Runs OpenCode", Binary: "opencode", Available: false, Note: "Not found on PATH.",
		}},
		Notes: []string{"Settings are read-only in the TUI."},
	}
	m := readyModel(t)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 140, Height: 50})
	m, _ = press(t, m, "7")
	m, _ = apply(t, m, settingsLoadedMsg{seq: m.seq, settings: settings})
	if m.loading || m.settings == nil {
		t.Fatalf("settings state loading=%v settings=%v", m.loading, m.settings)
	}
	requireContains(t, m.View(),
		"Project settings and agents",
		"Configuration not found",
		"read-only",
		"opencode — not available",
		"Not found on PATH",
		"Press i to initialize",
		"Execution permissions",
		"do not grant permission",
		"--allow-commands",
		"--allow-agent-execution",
		"not a sandbox",
	)

	m, cmd := press(t, m, "i")
	if !m.loading || cmd == nil || m.loadLabel != "Initializing APEX project..." {
		t.Fatalf("init state loading=%v label=%q cmd=%v", m.loading, m.loadLabel, cmd)
	}
	oldSeq := m.seq
	message := "Initialized APEX-SkillBench project in .apex"
	m, _ = apply(t, m, projectInitializedMsg{seq: m.seq, message: message})
	if m.notice != message || m.noticeIsError {
		t.Fatalf("init notice=%q error=%v, want success message", m.notice, m.noticeIsError)
	}
	if !m.loading || m.seq <= oldSeq {
		t.Fatalf("init did not reload settings: loading=%v seq=%d old=%d", m.loading, m.seq, oldSeq)
	}
	updatedSettings := settings
	updatedSettings.ConfigExists = true
	updatedSettings.DirExists = true
	updatedSettings.Adapters = []AgentAdapterView{{
		ID: "opencode", Description: "Runs OpenCode", Binary: "/usr/bin/opencode", Available: true,
	}}
	m, _ = apply(t, m, settingsLoadedMsg{seq: m.seq, settings: updatedSettings})
	if m.loading || !m.settings.ConfigExists {
		t.Fatalf("reloaded settings loading=%v configExists=%v", m.loading, m.settings.ConfigExists)
	}
	requireContains(t, m.View(), "✓ "+message, "Configuration found", "opencode — detected locally")
	// Detection must still not be presented as permission.
	requireContains(t, m.View(), "do not grant permission", "Execution permissions")

	m, cmd = press(t, m, "i")
	if cmd != nil || m.loading || !strings.Contains(m.notice, "already initialized") {
		t.Fatalf("second init loading=%v cmd=%v notice=%q", m.loading, cmd, m.notice)
	}
	m, _ = press(t, m, "esc")
	if m.screen != ScreenOverview {
		t.Fatalf("esc from settings screen=%v, want overview", m.screen)
	}
}

func TestLoadingErrorRetryCancelAndStaleResponses(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "2")
	oldSeq := m.seq
	m, _ = press(t, m, "esc")
	if m.screen != ScreenBenchmarkLab || m.loading {
		t.Fatalf("cancel loading screen=%v loading=%v", m.screen, m.loading)
	}
	staleSeq := m.seq
	if m.seq == oldSeq {
		t.Fatal("cancelling did not advance sequence")
	}
	m, _ = apply(t, m, suitesLoadedMsg{seq: oldSeq, suites: []SuiteSummary{{Path: "stale"}}})
	if len(m.suites) != 0 || m.screen != ScreenBenchmarkLab {
		t.Fatalf("stale message was applied: suites=%v screen=%v", m.suites, m.screen)
	}
	m, _ = press(t, m, "2")
	if m.seq <= staleSeq {
		t.Fatal("new load did not advance sequence")
	}
	loadSeq := m.seq
	m, _ = apply(t, m, suitesLoadedMsg{seq: loadSeq, err: errors.New("boom: filesystem denied")})
	if m.err == nil || m.loading || !strings.Contains(m.err.Error(), "boom") {
		t.Fatalf("error state err=%v loading=%v", m.err, m.loading)
	}
	requireContains(t, m.View(), "Error", "boom: filesystem denied", "esc dismiss", "r retry")

	// Error mode does not interpret navigation or q as normal actions.
	m, cmd := press(t, m, "q")
	if m.err == nil || cmd != nil {
		t.Fatalf("q in error mode err=%v cmd=%v, want still error with no cmd", m.err, cmd)
	}
	m, cmd = press(t, m, "r")
	if m.err != nil || !m.loading || cmd == nil || m.loadLabel != "Discovering benchmark suites..." {
		t.Fatalf("retry state err=%v loading=%v label=%q cmd=%v", m.err, m.loading, m.loadLabel, cmd)
	}
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, err: errors.New("second failure")})
	if m.err == nil {
		t.Fatal("second error not recorded")
	}
	m, _ = press(t, m, "esc")
	if m.err != nil || m.loading {
		t.Fatalf("esc from error err=%v loading=%v, want cleared", m.err, m.loading)
	}
	if m.screen != ScreenBenchmarkLab {
		t.Fatalf("esc from error should remain on section, got %v", m.screen)
	}

	// Ctrl+C still quits while an error is displayed.
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, err: errors.New("again")})
	_, cmd = press(t, m, "ctrl+c")
	if !isQuitCmd(cmd) {
		t.Fatalf("ctrl+c in error mode returned %T, want quit", cmd)
	}
}

func TestResponsiveLayoutAndResize(t *testing.T) {
	sizes := [][2]int{{1, 1}, {2, 2}, {10, 4}, {20, 6}, {40, 12}, {60, 20}, {80, 24}, {120, 40}}
	for _, size := range sizes {
		w, h := size[0], size[1]
		m := New(Options{Backend: fakeBackend{}, Version: "test"})
		m, _ = apply(t, m, tea.WindowSizeMsg{Width: w, Height: h})
		if m.width != w || m.height != h {
			t.Fatalf("%dx%d: model size = %dx%d", w, h, m.width, m.height)
		}
		assertViewFits(t, m.View(), w, h)

		m, _ = apply(t, m, overviewLoadedMsg{seq: m.seq, overview: OverviewView{ConfigExists: true, TotalRuns: 3, EvaluatedRuns: 1}})
		assertViewFits(t, m.View(), w, h)
		if w == 64 && !strings.Contains(m.View(), "pg↑/↓ scroll") {
			t.Fatalf("64-column footer should expose scrolling for dense Overview content:\n%s", m.View())
		}
		if w == 80 {
			requireContains(t, m.View(), "↑↓ rows", "enter open", "pg↑/↓ scroll", "ctrl+b rail")
		}
	}

	m := readyModel(t)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	lay := m.layout()
	if !lay.sidebar || lay.sidebarWidth != 22 || lay.workspaceWidth != 97 {
		t.Fatalf("120x30 sidebar layout = %+v", lay)
	}
	if lay.split {
		t.Fatalf("overview should not use split layout: %+v", lay)
	}
	if m.viewport.Width != lay.detailWidth || m.viewport.Height != lay.detailHeight {
		t.Fatalf("viewport = %dx%d, want %dx%d", m.viewport.Width, m.viewport.Height, lay.detailWidth, lay.detailHeight)
	}
	requireContains(t, m.View(), "WORKSPACE", "Overview", "Agents & Settings")
	if strings.Contains(m.View(), "╭") || strings.Contains(m.View(), "╰") {
		t.Fatal("wide dashboard should use open surfaces rather than enclosing boxes")
	}

	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	lay = m.layout()
	if !lay.sidebar || lay.split {
		t.Fatalf("80x24 layout should have sidebar without split: %+v", lay)
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 79, Height: 24})
	if m.layout().sidebar {
		t.Fatal("sidebar should hide below 80 columns")
	}
	if !m.layout().compactNav {
		t.Fatal("compact nav should appear at 79 columns")
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 64, Height: 20})
	m, _ = press(t, m, "2")
	if !m.layout().stacked || m.layout().split {
		t.Fatalf("64x20 benchmark view should stack list and inspector: %+v", m.layout())
	}
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	if m.layout().sidebar {
		t.Fatal("sidebar should be hidden at 40x12")
	}
	assertViewFits(t, m.View(), 40, 12)
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 10, Height: 4})
	lay = m.layout()
	if lay.headerLines != 1 || lay.footerLines != 1 || lay.bodyHeight != 2 || lay.hasPanelHeading {
		t.Fatalf("tiny layout = %+v", lay)
	}
	assertViewFits(t, m.View(), 10, 4)

	// Detail screens resize their viewport too and remain within the window.
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m, _ = press(t, m, "2")
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, suites: []SuiteSummary{{Path: "long"}}})
	m, _ = press(t, m, "enter")
	longDetail := SuiteDetail{
		Path:   "long",
		Status: "valid",
		Tasks: []TaskSummary{
			{ID: "task-1", Name: strings.Repeat("Long task name ", 10)},
			{ID: "task-2", Name: strings.Repeat("Another long name ", 10)},
		},
	}
	m, _ = apply(t, m, suiteInspectedMsg{seq: m.seq, path: "long", detail: longDetail})
	for _, size := range [][2]int{{1, 1}, {15, 5}, {30, 8}, {40, 12}, {60, 20}, {80, 24}, {90, 25}, {120, 40}} {
		w, h := size[0], size[1]
		m, _ = apply(t, m, tea.WindowSizeMsg{Width: w, Height: h})
		assertViewFits(t, m.View(), w, h)
	}
}

func TestViewportScrollKeysAndCursorVisibility(t *testing.T) {
	m := readyModel(t)
	m, _ = press(t, m, "2")
	m, _ = apply(t, m, suitesLoadedMsg{seq: m.seq, suites: []SuiteSummary{{Path: "s"}}})
	m, _ = press(t, m, "enter")
	detail := SuiteDetail{Path: "s", Status: "valid"}
	for i := 0; i < 30; i++ {
		detail.Tasks = append(detail.Tasks, TaskSummary{ID: "task-" + string(rune('a'+i)), Name: "Task " + string(rune('a'+i))})
	}
	m, _ = apply(t, m, suiteInspectedMsg{seq: m.seq, path: "s", detail: detail})
	m, _ = apply(t, m, tea.WindowSizeMsg{Width: 80, Height: 16})
	lay := m.layout()
	if lay.split {
		t.Fatalf("unexpected split at 80x16: %+v", lay)
	}
	if m.viewport.Height != lay.detailHeight || m.viewport.Height < 4 {
		t.Fatalf("viewport height = %d, layout detail height = %d", m.viewport.Height, lay.detailHeight)
	}
	before := m.viewport.YOffset
	m, _ = press(t, m, "pgdown")
	if m.viewport.YOffset <= before {
		t.Fatalf("pgdown did not scroll: offset %d -> %d", before, m.viewport.YOffset)
	}
	m, _ = press(t, m, "home")
	if m.viewport.YOffset != 0 {
		t.Fatalf("home offset = %d, want 0", m.viewport.YOffset)
	}
	m, _ = press(t, m, "end")
	if m.viewport.YOffset == 0 {
		t.Fatal("end did not scroll to bottom")
	}
	m, _ = press(t, m, "home")
	for i := 0; i < 29; i++ {
		m, _ = press(t, m, "down")
	}
	if m.taskCursor != 29 {
		t.Fatalf("task cursor = %d, want 29", m.taskCursor)
	}
	if m.viewport.YOffset == 0 {
		t.Fatal("cursor selection did not reveal the selected task in the viewport")
	}
}

func assertViewFits(t *testing.T, view string, width, height int) {
	t.Helper()
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	lines := strings.Split(view, "\n")
	if len(lines) > height {
		t.Fatalf("view has %d lines, want <= %d:\n%q", len(lines), height, view)
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got > width {
			t.Fatalf("line %d width = %d, want <= %d: %q", i, got, width, line)
		}
	}
}
