package tui

import (
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// Screen identifies the active top-level dashboard section.
type Screen int

const (
	ScreenOverview Screen = iota
	ScreenBenchmarkLab
	ScreenABExperiments
	ScreenSkillLibrary
	ScreenResultsAnalytics
	ScreenReports
	ScreenSettingsAgents
)

type sectionInfo struct {
	Screen      Screen
	Title       string
	Short       string
	Description string
}

var sections = []sectionInfo{
	{
		Screen:      ScreenOverview,
		Title:       "Overview",
		Short:       "Overview",
		Description: "Project dashboard with real run, suite, Skill, and comparison totals",
	},
	{
		Screen:      ScreenBenchmarkLab,
		Title:       "Benchmark Lab",
		Short:       "Lab",
		Description: "Browse suites, inspect tasks, and prepare runs",
	},
	{
		Screen:      ScreenABExperiments,
		Title:       "A/B Experiments",
		Short:       "A/B",
		Description: "Compare a baseline run with a Skill-enabled run",
	},
	{
		Screen:      ScreenSkillLibrary,
		Title:       "Skill Library",
		Short:       "Skills",
		Description: "Inspect Skill validation and metadata",
	},
	{
		Screen:      ScreenResultsAnalytics,
		Title:       "Results & Analytics",
		Short:       "Results",
		Description: "Review runs, evaluations, and comparisons",
	},
	{
		Screen:      ScreenReports,
		Title:       "Reports",
		Short:       "Reports",
		Description: "Open persisted evaluation and comparison reports",
	},
	{
		Screen:      ScreenSettingsAgents,
		Title:       "Agents & Settings",
		Short:       "Settings",
		Description: "Review configuration, adapters, and execution permissions",
	},
}

type benchmarkMode int

const (
	rbList benchmarkMode = iota
	rbDetail
	rbPrepared
)

type abMode int

const (
	abPickBaseline abMode = iota
	abPickCandidate
	abResult
)

type skillsMode int

const (
	skillsList skillsMode = iota
	skillsDetail
)

type resultsMode int

const (
	resultsRuns resultsMode = iota
	resultsRunDetail
	resultsComparisons
	resultsComparisonDetail
)

type reportsMode int

const (
	reportsList reportsMode = iota
	reportsDetail
)

type resultsSort int

const (
	runSortRecent resultsSort = iota
	runSortScore
	runSortStatus
)

type resultsFilter int

const (
	runFilterAll resultsFilter = iota
	runFilterEvaluated
	runFilterUnevaluated
)

type inputTarget int

const (
	inputNone inputTarget = iota
	inputSuitePath
	inputSkillPath
)

const (
	defaultWidth  = 80
	defaultHeight = 24
)

// Options configures a TUI model.
type Options struct {
	Backend Backend
	Version string
}

// Model is the Bubble Tea model. It contains only presentation and navigation
// state and reaches domain behavior exclusively through Backend.
type Model struct {
	backend Backend
	version string

	width  int
	height int

	screen           Screen
	focusSidebar     bool
	sidebarCollapsed bool
	sidebarCursor    int

	activityCursor      int
	evaluationCursor    int
	overviewFocusEval   bool
	overviewReturn      bool
	overviewPendingKind string
	overviewPendingID   string

	seq           int
	loading       bool
	loadLabel     string
	err           error
	notice        string
	noticeIsError bool

	spinner       spinner.Model
	viewport      viewport.Model
	detailContent string

	inputTarget inputTarget
	pathInput   textinput.Model

	overview            *OverviewView
	projectConfigKnown  bool
	projectConfigExists bool

	rbMode              benchmarkMode
	suites              []SuiteSummary
	suiteCursor         int
	suitePreview        *SuiteDetail
	suitePreviewPath    string
	suitePreviewSeq     int
	suitePreviewLoading bool
	suitePreviewErr     error
	suiteDetail         *SuiteDetail
	suiteDetailPath     string
	taskCursor          int
	prepared            *PrepareResult

	abMode        abMode
	abCursor      int
	abBaseline    int
	evaluatedRuns []EvaluatedRun
	comparison    *ComparisonView

	skillsMode      skillsMode
	skills          []SkillSummary
	skillCursor     int
	skillDetail     *SkillDetail
	skillDetailPath string

	resultsMode       resultsMode
	runs              []RunSummary
	runsLoaded        bool
	runCursor         int
	runSort           resultsSort
	runFilter         resultsFilter
	runDetail         *RunDetail
	comparisons       []ComparisonSummary
	comparisonsLoaded bool
	comparisonCursor  int
	comparisonDetail  *ComparisonView

	reports                []ReportSummary
	reportCursor           int
	reportMode             reportsMode
	reportKind             string
	reportID               string
	reportRunDetail        *RunDetail
	reportComparisonDetail *ComparisonView

	settings *SettingsView
}

// New constructs the TUI model. It starts on the Overview dashboard with the
// initial overview load scheduled by Init.
func New(opts Options) Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot

	ti := textinput.New()
	ti.CharLimit = 512
	ti.Prompt = "> "
	ti.Placeholder = "path/to/directory"

	vp := viewport.New(defaultWidth, maxInt(1, defaultHeight-3))
	vp.MouseWheelEnabled = false

	m := Model{
		backend:       opts.Backend,
		version:       opts.Version,
		width:         defaultWidth,
		height:        defaultHeight,
		screen:        ScreenOverview,
		abBaseline:    -1,
		loading:       opts.Backend != nil,
		loadLabel:     "Loading project overview...",
		spinner:       sp,
		viewport:      vp,
		pathInput:     ti,
		sidebarCursor: sectionIndex(ScreenOverview),
	}
	m.updateViewportSize()
	return m
}

// Init implements tea.Model. It schedules the initial overview load.
func (m Model) Init() tea.Cmd {
	if m.backend == nil || !m.loading || m.screen != ScreenOverview || m.overview != nil {
		return nil
	}
	seq := m.seq
	backend := m.backend
	cmd := func() tea.Msg {
		overview, err := backend.Overview()
		return overviewLoadedMsg{seq: seq, overview: overview, err: err}
	}
	return tea.Batch(m.spinner.Tick, cmd)
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		m.updateViewportSize()
		return m, nil

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
		return m, nil

	case overviewLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		overview := msg.overview
		m.overview = &overview
		m.activityCursor = clampInt(m.activityCursor, 0, maxInt(0, len(overview.RecentActivity)-1))
		m.evaluationCursor = clampInt(m.evaluationCursor, 0, maxInt(0, len(overview.LatestEvaluations)-1))
		m.projectConfigKnown = true
		m.projectConfigExists = overview.ConfigExists
		m.refreshViewport()
		return m, nil

	case overviewRunDetailLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.runDetail = &detail
		m.resultsMode = resultsRunDetail
		m.screen = ScreenResultsAnalytics
		m.sidebarCursor = sectionIndex(m.screen)
		m.overviewReturn = true
		m.overviewPendingKind = ""
		m.overviewPendingID = ""
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case overviewComparisonDetailLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.comparisonDetail = &detail
		m.resultsMode = resultsComparisonDetail
		m.screen = ScreenResultsAnalytics
		m.sidebarCursor = sectionIndex(m.screen)
		m.overviewReturn = true
		m.overviewPendingKind = ""
		m.overviewPendingID = ""
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case suitesLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.suites = msg.suites
		m.suiteCursor = clampInt(m.suiteCursor, 0, maxInt(0, len(m.suites)-1))
		m.rbMode = rbList
		m.suitePreview = nil
		m.suitePreviewPath = ""
		m.suitePreviewErr = nil
		m.refreshViewport()
		return m.requestSuitePreview()

	case suitePreviewLoadedMsg:
		if msg.seq != m.suitePreviewSeq || m.screen != ScreenBenchmarkLab || m.rbMode != rbList {
			return m, nil
		}
		if len(m.suites) == 0 || m.suites[clampInt(m.suiteCursor, 0, len(m.suites)-1)].Path != msg.path || m.suitePreviewPath != msg.path {
			return m, nil
		}
		m.suitePreviewLoading = false
		m.suitePreviewErr = msg.err
		if msg.err == nil {
			detail := msg.detail
			m.suitePreview = &detail
		}
		return m, nil

	case suiteInspectedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.suiteDetail = &detail
		m.suiteDetailPath = msg.path
		m.suitePreviewLoading = false
		m.taskCursor = 0
		m.rbMode = rbDetail
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case runPreparedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		result := msg.result
		m.prepared = &result
		m.rbMode = rbPrepared
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case evaluatedRunsLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.evaluatedRuns = msg.runs
		m.abCursor = 0
		m.abBaseline = -1
		m.abMode = abPickBaseline
		m.comparison = nil
		m.refreshViewport()
		return m, nil

	case comparisonCreatedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		comparison := msg.comparison
		m.comparison = &comparison
		m.abMode = abResult
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case runsLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.runs = msg.runs
		m.runsLoaded = true
		m.runCursor = clampInt(m.runCursor, 0, maxInt(0, len(m.visibleRuns())-1))
		m.resultsMode = resultsRuns
		m.runDetail = nil
		m.refreshViewport()
		return m, nil

	case runDetailLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.runDetail = &detail
		m.resultsMode = resultsRunDetail
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case comparisonsLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.comparisons = msg.comparisons
		m.comparisonsLoaded = true
		m.comparisonCursor = clampInt(m.comparisonCursor, 0, maxInt(0, len(m.comparisons)-1))
		m.resultsMode = resultsComparisons
		m.comparisonDetail = nil
		m.refreshViewport()
		return m, nil

	case comparisonLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.comparisonDetail = &detail
		m.resultsMode = resultsComparisonDetail
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case skillsLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.skills = msg.skills
		m.skillCursor = clampInt(m.skillCursor, 0, maxInt(0, len(m.skills)-1))
		m.skillsMode = skillsList
		m.refreshViewport()
		return m, nil

	case skillInspectedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.skillDetail = &detail
		m.skillDetailPath = msg.path
		m.skillsMode = skillsDetail
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case reportsLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.reports = msg.reports
		m.reportCursor = clampInt(m.reportCursor, 0, maxInt(0, len(m.reports)-1))
		m.reportMode = reportsList
		m.reportRunDetail = nil
		m.reportComparisonDetail = nil
		m.reportKind = ""
		m.reportID = ""
		m.refreshViewport()
		return m, nil

	case reportRunLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.reportKind = "evaluation"
		m.reportID = detail.Summary.ID
		m.reportRunDetail = &detail
		m.reportComparisonDetail = nil
		m.reportMode = reportsDetail
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case reportComparisonLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		detail := msg.detail
		m.reportKind = "comparison"
		m.reportID = detail.ComparisonID
		m.reportRunDetail = nil
		m.reportComparisonDetail = &detail
		m.reportMode = reportsDetail
		m.refreshViewport()
		m.viewport.GotoTop()
		return m, nil

	case settingsLoadedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		settings := msg.settings
		m.settings = &settings
		m.projectConfigKnown = true
		m.projectConfigExists = settings.ConfigExists
		m.refreshViewport()
		return m, nil

	case projectInitializedMsg:
		if msg.seq != m.seq {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.refreshViewport()
			return m, nil
		}
		m.notice = msg.message
		m.noticeIsError = false
		return m.loadSettingsKeepingNotice()

	case tea.KeyMsg:
		return m.handleKeyMsg(msg)
	}
	return m, nil
}

func (m Model) handleKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if key == "ctrl+c" {
		return m, tea.Quit
	}

	// Path entry owns all keys except ctrl+c so typing "q" does not quit.
	if m.inputTarget != inputNone && m.err == nil && !m.loading {
		switch key {
		case "esc":
			m.inputTarget = inputNone
			m.pathInput.Blur()
			m.clearNotice()
			return m, nil
		case "enter":
			value := strings.TrimSpace(m.pathInput.Value())
			if value == "" {
				m.setNotice("Path is required.", true)
				return m, nil
			}
			target := m.inputTarget
			m.inputTarget = inputNone
			m.pathInput.Blur()
			if target == inputSuitePath {
				updated, cmd := m.inspectSuite(value)
				return updated, cmd
			}
			updated, cmd := m.inspectSkill(value)
			return updated, cmd
		}
		var cmd tea.Cmd
		m.pathInput, cmd = m.pathInput.Update(msg)
		return m, cmd
	}

	if m.err != nil {
		switch key {
		case "esc":
			m.err = nil
			m.seq++
			m.loading = false
			m.overviewPendingKind = ""
			m.overviewPendingID = ""
			m.refreshViewport()
			return m, nil
		case "r":
			m.err = nil
			return m.retryAfterError()
		}
		return m, nil
	}

	if m.loading {
		switch key {
		case "esc":
			m.seq++
			m.loading = false
			m.overviewPendingKind = ""
			m.overviewPendingID = ""
			m.refreshViewport()
			return m, nil
		}
		return m, nil
	}

	if key == "q" {
		return m, tea.Quit
	}

	if key == "ctrl+b" && m.width >= 80 && m.height >= 16 {
		m.sidebarCollapsed = !m.sidebarCollapsed
		m.focusSidebar = false
		m.refreshViewport()
		return m, nil
	}

	if idx, ok := digitSection(key); ok {
		return m.switchScreen(sections[idx].Screen)
	}
	switch key {
	case "]":
		next := (sectionIndex(m.screen) + 1) % len(sections)
		return m.switchScreen(sections[next].Screen)
	case "[":
		prev := sectionIndex(m.screen) - 1
		if prev < 0 {
			prev = len(sections) - 1
		}
		return m.switchScreen(sections[prev].Screen)
	}

	lay := m.layout()
	if m.focusSidebar && lay.sidebar {
		return m.handleSidebarKey(key)
	}
	if lay.sidebar && (key == "left" || key == "h") {
		m.focusSidebar = true
		m.sidebarCursor = sectionIndex(m.screen)
		return m, nil
	}

	return m.handleScreenKey(key)
}

func (m Model) handleSidebarKey(key string) (Model, tea.Cmd) {
	switch key {
	case "up", "k":
		moveCursor(&m.sidebarCursor, len(sections), -1)
	case "down", "j":
		moveCursor(&m.sidebarCursor, len(sections), 1)
	case "enter":
		target := sections[clampInt(m.sidebarCursor, 0, len(sections)-1)].Screen
		m.focusSidebar = false
		if target == m.screen && m.isRootMode() {
			return m, nil
		}
		return m.switchScreen(target)
	case "right", "l", "esc":
		m.focusSidebar = false
	}
	return m, nil
}

func (m Model) handleScreenKey(key string) (Model, tea.Cmd) {
	switch m.screen {
	case ScreenOverview:
		return m.handleOverviewKey(key)
	case ScreenBenchmarkLab:
		return m.handleBenchmarkKey(key)
	case ScreenABExperiments:
		return m.handleABKey(key)
	case ScreenSkillLibrary:
		return m.handleSkillsKey(key)
	case ScreenResultsAnalytics:
		return m.handleResultsKey(key)
	case ScreenReports:
		return m.handleReportsKey(key)
	case ScreenSettingsAgents:
		return m.handleSettingsKey(key)
	}
	return m, nil
}

func (m Model) handleOverviewKey(key string) (Model, tea.Cmd) {
	if m.overview == nil {
		if key == "r" {
			return m.loadOverview()
		}
		return m, nil
	}
	switch key {
	case "tab":
		m.overviewFocusEval = !m.overviewFocusEval
		m.refreshViewport()
		m.revealOverviewSelection()
	case "up", "k":
		if m.overviewFocusEval {
			moveCursor(&m.evaluationCursor, len(m.overview.LatestEvaluations), -1)
		} else {
			moveCursor(&m.activityCursor, len(m.overview.RecentActivity), -1)
		}
		m.refreshViewport()
		m.revealOverviewSelection()
	case "down", "j":
		if m.overviewFocusEval {
			moveCursor(&m.evaluationCursor, len(m.overview.LatestEvaluations), 1)
		} else {
			moveCursor(&m.activityCursor, len(m.overview.RecentActivity), 1)
		}
		m.refreshViewport()
		m.revealOverviewSelection()
	case "enter":
		return m.openOverviewSelection()
	case "pgup", "pgdown", "home", "end", "ctrl+u", "ctrl+d":
		m.scrollViewport(key)
	case "r":
		return m.loadOverview()
	case "esc":
		m.clearNotice()
	}
	return m, nil
}

func (m *Model) revealOverviewSelection() {
	if m.overview == nil {
		return
	}
	marker := "▸ Recent activity"
	if m.overviewFocusEval {
		marker = "▸ Latest evaluations"
		if len(m.overview.LatestEvaluations) > 0 {
			marker = "▶"
		}
	} else if len(m.overview.RecentActivity) > 0 {
		item := m.overview.RecentActivity[clampInt(m.activityCursor, 0, len(m.overview.RecentActivity)-1)]
		marker = "›RUN"
		if item.Kind == "comparison" {
			marker = "›CMP"
		}
	}
	m.revealMarker(marker)
}

func (m Model) openOverviewSelection() (Model, tea.Cmd) {
	if m.overview == nil || m.backend == nil {
		return m, nil
	}
	kind, id := "", ""
	if m.overviewFocusEval {
		if len(m.overview.LatestEvaluations) == 0 {
			return m, nil
		}
		kind = "run"
		id = m.overview.LatestEvaluations[clampInt(m.evaluationCursor, 0, len(m.overview.LatestEvaluations)-1)].RunID
	} else {
		if len(m.overview.RecentActivity) == 0 {
			return m, nil
		}
		item := m.overview.RecentActivity[clampInt(m.activityCursor, 0, len(m.overview.RecentActivity)-1)]
		kind, id = item.Kind, item.ID
	}
	if id == "" {
		return m, nil
	}
	m.overviewPendingKind = kind
	m.overviewPendingID = id
	backend := m.backend
	if kind == "comparison" {
		return m.startLoad("Opening comparison details...", func(seq int) tea.Cmd {
			return func() tea.Msg {
				detail, err := backend.ComparisonDetail(id)
				return overviewComparisonDetailLoadedMsg{seq: seq, detail: detail, err: err}
			}
		})
	}
	return m.startLoad("Opening run details...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.RunDetail(id)
			return overviewRunDetailLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) handleBenchmarkKey(key string) (Model, tea.Cmd) {
	teardown := func() (Model, tea.Cmd) {
		m.screen = ScreenOverview
		return m.switchScreen(ScreenOverview)
	}
	switch m.rbMode {
	case rbList:
		switch {
		case key == "up" || key == "k":
			previous := m.suiteCursor
			moveCursor(&m.suiteCursor, len(m.suites), -1)
			if previous != m.suiteCursor {
				return m.requestSuitePreview()
			}
		case key == "down" || key == "j":
			previous := m.suiteCursor
			moveCursor(&m.suiteCursor, len(m.suites), 1)
			if previous != m.suiteCursor {
				return m.requestSuitePreview()
			}
		case key == "enter":
			if len(m.suites) == 0 {
				return m, nil
			}
			updated, cmd := m.inspectSuite(m.suites[m.suiteCursor].Path)
			return updated, cmd
		case key == "p" || key == "/":
			m.beginPathInput(inputSuitePath, "path/to/suite")
		case key == "r":
			updated, cmd := m.loadSuites()
			return updated, cmd
		case key == "esc":
			return teardown()
		}
	case rbDetail:
		switch {
		case key == "up" || key == "k":
			if m.suiteDetail != nil {
				moveCursor(&m.taskCursor, len(m.suiteDetail.Tasks), -1)
				m.refreshViewport()
				m.revealMarker("▶")
			}
		case key == "down" || key == "j":
			if m.suiteDetail != nil {
				moveCursor(&m.taskCursor, len(m.suiteDetail.Tasks), 1)
				m.refreshViewport()
				m.revealMarker("▶")
			}
		case key == "enter":
			if m.suiteDetail == nil {
				return m, nil
			}
			if m.suiteDetail.Status == "invalid" {
				m.setNotice("This suite is invalid and cannot be prepared. Fix the findings first.", true)
				return m, nil
			}
			if len(m.suiteDetail.Tasks) == 0 {
				m.setNotice("This suite has no tasks to prepare.", true)
				return m, nil
			}
			taskID := m.suiteDetail.Tasks[m.taskCursor].ID
			updated, cmd := m.prepareRun(m.suiteDetail.Path, taskID)
			return updated, cmd
		case scrollViewportKey(key):
			m.scrollViewport(key)
		case key == "r":
			if m.suiteDetail != nil {
				updated, cmd := m.inspectSuite(m.suiteDetail.Path)
				return updated, cmd
			}
		case key == "esc":
			m.rbMode = rbList
			m.suiteDetail = nil
			m.suiteDetailPath = ""
			m.clearNotice()
			m.viewport.GotoTop()
			m.refreshViewport()
		}
	case rbPrepared:
		switch {
		case key == "esc":
			m.rbMode = rbDetail
			m.clearNotice()
			m.refreshViewport()
		case key == "enter":
			m.rbMode = rbList
			m.prepared = nil
			m.clearNotice()
			m.refreshViewport()
		case scrollViewportKey(key):
			m.scrollViewport(key)
		}
	}
	return m, nil
}

func (m Model) handleABKey(key string) (Model, tea.Cmd) {
	switch m.abMode {
	case abPickBaseline, abPickCandidate:
		switch {
		case key == "up" || key == "k":
			moveCursor(&m.abCursor, len(m.evaluatedRuns), -1)
			m.refreshViewport()
		case key == "down" || key == "j":
			moveCursor(&m.abCursor, len(m.evaluatedRuns), 1)
			m.refreshViewport()
		case key == "enter":
			if len(m.evaluatedRuns) == 0 {
				return m, nil
			}
			if m.abMode == abPickBaseline {
				m.abBaseline = m.abCursor
				m.abMode = abPickCandidate
				m.clearNotice()
				if len(m.evaluatedRuns) > 1 && m.abCursor == 0 {
					m.abCursor = 1
				}
				m.refreshViewport()
				return m, nil
			}
			if m.abBaseline < 0 || m.abBaseline >= len(m.evaluatedRuns) {
				m.abMode = abPickBaseline
				m.setNotice("Choose a baseline run first.", true)
				return m, nil
			}
			baselineID := m.evaluatedRuns[m.abBaseline].ID
			candidateID := m.evaluatedRuns[m.abCursor].ID
			if baselineID == candidateID {
				m.setNotice("Baseline and Skill-enabled runs must be different.", true)
				return m, nil
			}
			updated, cmd := m.compareRuns(baselineID, candidateID)
			return updated, cmd
		case key == "r":
			updated, cmd := m.loadEvaluatedRuns()
			return updated, cmd
		case key == "esc":
			if m.abMode == abPickCandidate {
				m.abMode = abPickBaseline
				m.abCursor = clampInt(m.abBaseline, 0, maxInt(0, len(m.evaluatedRuns)-1))
				m.clearNotice()
				m.refreshViewport()
				return m, nil
			}
			return m.switchScreen(ScreenOverview)
		}
	case abResult:
		switch {
		case detailScrollKey(key):
			m.scrollDetail(key)
		case key == "esc":
			m.abMode = abPickBaseline
			m.abBaseline = -1
			m.comparison = nil
			m.abCursor = 0
			m.clearNotice()
			m.viewport.GotoTop()
			m.refreshViewport()
		case key == "r":
			updated, cmd := m.loadEvaluatedRuns()
			return updated, cmd
		}
	}
	return m, nil
}

func (m Model) handleSkillsKey(key string) (Model, tea.Cmd) {
	switch m.skillsMode {
	case skillsList:
		switch {
		case key == "up" || key == "k":
			moveCursor(&m.skillCursor, len(m.skills), -1)
		case key == "down" || key == "j":
			moveCursor(&m.skillCursor, len(m.skills), 1)
		case key == "enter":
			if len(m.skills) == 0 {
				return m, nil
			}
			updated, cmd := m.inspectSkill(m.skills[m.skillCursor].Path)
			return updated, cmd
		case key == "p" || key == "/":
			m.beginPathInput(inputSkillPath, "path/to/skill")
		case key == "r":
			updated, cmd := m.loadSkills()
			return updated, cmd
		case key == "esc":
			return m.switchScreen(ScreenOverview)
		}
	case skillsDetail:
		switch {
		case detailScrollKey(key):
			m.scrollDetail(key)
		case key == "esc":
			m.skillsMode = skillsList
			m.skillDetail = nil
			m.skillDetailPath = ""
			m.clearNotice()
			m.viewport.GotoTop()
			m.refreshViewport()
		case key == "r":
			if m.skillDetail != nil {
				updated, cmd := m.inspectSkill(m.skillDetail.Path)
				return updated, cmd
			}
		}
	}
	return m, nil
}

func (m Model) handleResultsKey(key string) (Model, tea.Cmd) {
	switch m.resultsMode {
	case resultsRuns:
		switch {
		case key == "up" || key == "k":
			moveCursor(&m.runCursor, len(m.visibleRuns()), -1)
		case key == "down" || key == "j":
			moveCursor(&m.runCursor, len(m.visibleRuns()), 1)
		case key == "enter":
			runs := m.visibleRuns()
			if len(runs) == 0 {
				return m, nil
			}
			updated, cmd := m.loadRunDetail(runs[m.runCursor].ID)
			return updated, cmd
		case key == "tab" || key == "c":
			return m.switchToComparisons()
		case key == "s":
			m.runSort = (m.runSort + 1) % 3
			m.runCursor = clampInt(m.runCursor, 0, maxInt(0, len(m.visibleRuns())-1))
			m.refreshViewport()
		case key == "f":
			m.runFilter = (m.runFilter + 1) % 3
			m.runCursor = clampInt(m.runCursor, 0, maxInt(0, len(m.visibleRuns())-1))
			m.refreshViewport()
		case key == "r":
			updated, cmd := m.loadRuns()
			return updated, cmd
		case key == "esc":
			return m.switchScreen(ScreenOverview)
		}
	case resultsRunDetail:
		switch {
		case detailScrollKey(key):
			m.scrollDetail(key)
		case key == "esc":
			if m.overviewReturn {
				m.overviewReturn = false
				m.runDetail = nil
				return m.switchScreen(ScreenOverview)
			}
			m.resultsMode = resultsRuns
			m.runDetail = nil
			m.clearNotice()
			m.viewport.GotoTop()
			m.refreshViewport()
		case key == "r":
			if m.runDetail != nil {
				updated, cmd := m.loadRunDetail(m.runDetail.Summary.ID)
				return updated, cmd
			}
		}
	case resultsComparisons:
		switch {
		case key == "up" || key == "k":
			moveCursor(&m.comparisonCursor, len(m.comparisons), -1)
		case key == "down" || key == "j":
			moveCursor(&m.comparisonCursor, len(m.comparisons), 1)
		case key == "enter":
			if len(m.comparisons) == 0 {
				return m, nil
			}
			updated, cmd := m.loadComparisonDetail(m.comparisons[m.comparisonCursor].ComparisonID)
			return updated, cmd
		case key == "tab" || key == "c":
			return m.switchToRuns()
		case key == "r":
			updated, cmd := m.loadComparisons()
			return updated, cmd
		case key == "esc":
			return m.switchScreen(ScreenOverview)
		}
	case resultsComparisonDetail:
		switch {
		case detailScrollKey(key):
			m.scrollDetail(key)
		case key == "esc":
			if m.overviewReturn {
				m.overviewReturn = false
				m.comparisonDetail = nil
				return m.switchScreen(ScreenOverview)
			}
			m.resultsMode = resultsComparisons
			m.comparisonDetail = nil
			m.clearNotice()
			m.viewport.GotoTop()
			m.refreshViewport()
		case key == "r":
			if m.comparisonDetail != nil {
				updated, cmd := m.loadComparisonDetail(m.comparisonDetail.ComparisonID)
				return updated, cmd
			}
		}
	}
	return m, nil
}

func (m Model) handleReportsKey(key string) (Model, tea.Cmd) {
	switch m.reportMode {
	case reportsList:
		switch {
		case key == "up" || key == "k":
			moveCursor(&m.reportCursor, len(m.reports), -1)
		case key == "down" || key == "j":
			moveCursor(&m.reportCursor, len(m.reports), 1)
		case key == "enter":
			if len(m.reports) == 0 {
				return m, nil
			}
			entry := m.reports[m.reportCursor]
			if entry.Kind == "comparison" {
				updated, cmd := m.loadComparisonReport(entry.ID)
				return updated, cmd
			}
			updated, cmd := m.loadRunReport(entry.ID)
			return updated, cmd
		case key == "r":
			updated, cmd := m.loadReports()
			return updated, cmd
		case key == "esc":
			return m.switchScreen(ScreenOverview)
		}
	case reportsDetail:
		switch {
		case detailScrollKey(key):
			m.scrollDetail(key)
		case key == "esc":
			m.reportMode = reportsList
			m.reportKind = ""
			m.reportID = ""
			m.reportRunDetail = nil
			m.reportComparisonDetail = nil
			m.clearNotice()
			m.viewport.GotoTop()
			m.refreshViewport()
		case key == "r":
			if m.reportKind == "comparison" && m.reportID != "" {
				updated, cmd := m.loadComparisonReport(m.reportID)
				return updated, cmd
			}
			if m.reportKind == "evaluation" && m.reportID != "" {
				updated, cmd := m.loadRunReport(m.reportID)
				return updated, cmd
			}
		}
	}
	return m, nil
}

func (m Model) handleSettingsKey(key string) (Model, tea.Cmd) {
	switch {
	case detailScrollKey(key):
		m.scrollDetail(key)
	case key == "i":
		if m.settings != nil && m.settings.ConfigExists {
			m.setNotice("Project is already initialized at "+m.settings.ConfigPath+".", false)
			return m, nil
		}
		updated, cmd := m.initializeProject()
		return updated, cmd
	case key == "r":
		updated, cmd := m.loadSettings()
		return updated, cmd
	case key == "esc":
		return m.switchScreen(ScreenOverview)
	}
	return m, nil
}

func (m Model) switchScreen(screen Screen) (Model, tea.Cmd) {
	m.seq++
	m.overviewReturn = false
	m.overviewPendingKind = ""
	m.overviewPendingID = ""
	m.suitePreviewSeq++
	m.suitePreviewLoading = false
	m.loading = false
	m.err = nil
	m.notice = ""
	m.noticeIsError = false
	m.inputTarget = inputNone
	m.pathInput.Blur()
	m.focusSidebar = false
	m.screen = screen
	m.sidebarCursor = sectionIndex(screen)
	m.viewport.GotoTop()
	switch screen {
	case ScreenOverview:
		return m.loadOverview()
	case ScreenBenchmarkLab:
		return m.loadSuites()
	case ScreenABExperiments:
		return m.loadEvaluatedRuns()
	case ScreenSkillLibrary:
		return m.loadSkills()
	case ScreenResultsAnalytics:
		m.runs = nil
		m.runsLoaded = false
		m.runCursor = 0
		m.runDetail = nil
		m.comparisons = nil
		m.comparisonsLoaded = false
		m.comparisonCursor = 0
		m.comparisonDetail = nil
		m.resultsMode = resultsRuns
		return m.loadRuns()
	case ScreenReports:
		m.reports = nil
		m.reportCursor = 0
		m.reportMode = reportsList
		m.reportKind = ""
		m.reportID = ""
		m.reportRunDetail = nil
		m.reportComparisonDetail = nil
		return m.loadReports()
	case ScreenSettingsAgents:
		m.settings = nil
		return m.loadSettings()
	}
	return m, nil
}

func (m Model) isRootMode() bool {
	switch m.screen {
	case ScreenOverview, ScreenSettingsAgents:
		return true
	case ScreenBenchmarkLab:
		return m.rbMode == rbList
	case ScreenABExperiments:
		return m.abMode == abPickBaseline
	case ScreenSkillLibrary:
		return m.skillsMode == skillsList
	case ScreenResultsAnalytics:
		return m.resultsMode == resultsRuns || m.resultsMode == resultsComparisons
	case ScreenReports:
		return m.reportMode == reportsList
	}
	return true
}

func (m *Model) setNotice(text string, isError bool) {
	m.notice = text
	m.noticeIsError = isError
	m.refreshViewport()
}

func (m *Model) clearNotice() {
	if m.notice == "" && !m.noticeIsError {
		return
	}
	m.notice = ""
	m.noticeIsError = false
	m.refreshViewport()
}

func (m Model) visibleRuns() []RunSummary {
	out := make([]RunSummary, 0, len(m.runs))
	for _, run := range m.runs {
		switch m.runFilter {
		case runFilterEvaluated:
			if !run.HasEvaluation {
				continue
			}
		case runFilterUnevaluated:
			if run.HasEvaluation {
				continue
			}
		}
		out = append(out, run)
	}
	sort.SliceStable(out, func(i, j int) bool {
		switch m.runSort {
		case runSortScore:
			if out[i].EvaluationScore != out[j].EvaluationScore {
				return out[i].EvaluationScore > out[j].EvaluationScore
			}
		case runSortStatus:
			si := strings.ToLower(out[i].EvaluationStatus)
			if si == "" {
				si = strings.ToLower(out[i].Status)
			}
			sj := strings.ToLower(out[j].EvaluationStatus)
			if sj == "" {
				sj = strings.ToLower(out[j].Status)
			}
			if si != sj {
				return si < sj
			}
		case runSortRecent:
			if timestampsDesc(out[i].CreatedAt, out[j].CreatedAt) {
				return true
			}
			if timestampsDesc(out[j].CreatedAt, out[i].CreatedAt) {
				return false
			}
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func (m *Model) cancelLoad() {
	m.seq++
	m.loading = false
	m.err = nil
	m.notice = ""
	m.noticeIsError = false
}

func (m *Model) beginPathInput(target inputTarget, placeholder string) {
	m.inputTarget = target
	m.pathInput.Reset()
	m.pathInput.Prompt = "> "
	m.pathInput.Placeholder = placeholder
	lay := m.layout()
	m.pathInput.Width = maxInt(8, lay.workspaceWidth-8)
	m.pathInput.CursorEnd()
	m.pathInput.Focus()
	m.notice = ""
	m.noticeIsError = false
	m.refreshViewport()
}

func (m Model) startLoad(label string, makeCmd func(seq int) tea.Cmd) (Model, tea.Cmd) {
	m.seq++
	seq := m.seq
	m.loading = true
	m.loadLabel = label
	m.err = nil
	m.notice = ""
	m.noticeIsError = false
	m.refreshViewport()
	return m, tea.Batch(m.spinner.Tick, makeCmd(seq))
}

func (m Model) loadOverview() (Model, tea.Cmd) {
	m.overview = nil
	backend := m.backend
	return m.startLoad("Loading project overview...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			overview, err := backend.Overview()
			return overviewLoadedMsg{seq: seq, overview: overview, err: err}
		}
	})
}

func (m Model) loadSuites() (Model, tea.Cmd) {
	m.suitePreviewSeq++
	m.suitePreview = nil
	m.suitePreviewPath = ""
	m.suitePreviewLoading = false
	m.suitePreviewErr = nil
	m.suites = nil
	m.suiteCursor = 0
	m.suiteDetail = nil
	m.suiteDetailPath = ""
	m.rbMode = rbList
	backend := m.backend
	return m.startLoad("Discovering benchmark suites...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			suites, err := backend.ListSuites()
			return suitesLoadedMsg{seq: seq, suites: suites, err: err}
		}
	})
}

func (m Model) requestSuitePreview() (Model, tea.Cmd) {
	if m.backend == nil || m.screen != ScreenBenchmarkLab || m.rbMode != rbList || len(m.suites) == 0 {
		m.suitePreviewLoading = false
		m.suitePreview = nil
		m.suitePreviewPath = ""
		m.suitePreviewErr = nil
		return m, nil
	}
	path := m.suites[clampInt(m.suiteCursor, 0, len(m.suites)-1)].Path
	m.suitePreviewSeq++
	seq := m.suitePreviewSeq
	m.suitePreviewPath = path
	m.suitePreview = nil
	m.suitePreviewErr = nil
	m.suitePreviewLoading = true
	backend := m.backend
	return m, func() tea.Msg {
		detail, err := backend.InspectSuite(path)
		return suitePreviewLoadedMsg{seq: seq, path: path, detail: detail, err: err}
	}
}

func (m Model) inspectSuite(path string) (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Inspecting benchmark suite...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.InspectSuite(path)
			return suiteInspectedMsg{seq: seq, path: path, detail: detail, err: err}
		}
	})
}

func (m Model) prepareRun(suitePath, taskID string) (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Preparing benchmark run...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			result, err := backend.PrepareRun(suitePath, taskID)
			return runPreparedMsg{seq: seq, result: result, err: err}
		}
	})
}

func (m Model) loadEvaluatedRuns() (Model, tea.Cmd) {
	m.evaluatedRuns = nil
	m.abCursor = 0
	m.abBaseline = -1
	m.abMode = abPickBaseline
	m.comparison = nil
	backend := m.backend
	return m.startLoad("Loading evaluated runs...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			runs, err := backend.ListEvaluatedRuns()
			return evaluatedRunsLoadedMsg{seq: seq, runs: runs, err: err}
		}
	})
}

func (m Model) compareRuns(baselineID, candidateID string) (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Creating comparison...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			comparison, err := backend.CompareRuns(baselineID, candidateID)
			return comparisonCreatedMsg{seq: seq, comparison: comparison, err: err}
		}
	})
}

func (m Model) loadRuns() (Model, tea.Cmd) {
	m.resultsMode = resultsRuns
	m.runDetail = nil
	backend := m.backend
	return m.startLoad("Loading prepared runs...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			runs, err := backend.ListRuns()
			return runsLoadedMsg{seq: seq, runs: runs, err: err}
		}
	})
}

func (m Model) loadRunDetail(id string) (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Loading run details...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.RunDetail(id)
			return runDetailLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) switchToComparisons() (Model, tea.Cmd) {
	m.resultsMode = resultsComparisons
	m.clearNotice()
	if !m.comparisonsLoaded {
		return m.loadComparisons()
	}
	m.refreshViewport()
	return m, nil
}

func (m Model) switchToRuns() (Model, tea.Cmd) {
	m.resultsMode = resultsRuns
	m.runDetail = nil
	m.clearNotice()
	if !m.runsLoaded {
		return m.loadRuns()
	}
	m.refreshViewport()
	return m, nil
}

func (m Model) loadComparisons() (Model, tea.Cmd) {
	m.resultsMode = resultsComparisons
	m.comparisonDetail = nil
	backend := m.backend
	return m.startLoad("Loading comparisons...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			comparisons, err := backend.ListComparisons()
			return comparisonsLoadedMsg{seq: seq, comparisons: comparisons, err: err}
		}
	})
}

func (m Model) loadComparisonDetail(id string) (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Loading comparison details...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.ComparisonDetail(id)
			return comparisonLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) loadSkills() (Model, tea.Cmd) {
	m.skills = nil
	m.skillCursor = 0
	m.skillDetail = nil
	m.skillDetailPath = ""
	m.skillsMode = skillsList
	backend := m.backend
	return m.startLoad("Discovering Skill directories...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			skills, err := backend.ListSkills()
			return skillsLoadedMsg{seq: seq, skills: skills, err: err}
		}
	})
}

func (m Model) inspectSkill(path string) (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Inspecting Skill directory...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.InspectSkill(path)
			return skillInspectedMsg{seq: seq, path: path, detail: detail, err: err}
		}
	})
}

func (m Model) loadReports() (Model, tea.Cmd) {
	m.reportMode = reportsList
	m.reportRunDetail = nil
	m.reportComparisonDetail = nil
	m.reportKind = ""
	m.reportID = ""
	backend := m.backend
	return m.startLoad("Loading reports...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			reports, err := backend.ListReports()
			return reportsLoadedMsg{seq: seq, reports: reports, err: err}
		}
	})
}

func (m Model) loadRunReport(id string) (Model, tea.Cmd) {
	m.reportKind = "evaluation"
	m.reportID = id
	backend := m.backend
	return m.startLoad("Loading evaluation report...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.RunDetail(id)
			return reportRunLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) loadComparisonReport(id string) (Model, tea.Cmd) {
	m.reportKind = "comparison"
	m.reportID = id
	backend := m.backend
	return m.startLoad("Loading comparison report...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.ComparisonDetail(id)
			return reportComparisonLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) loadSettings() (Model, tea.Cmd) {
	m.settings = nil
	backend := m.backend
	return m.startLoad("Loading settings...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			settings, err := backend.Settings()
			return settingsLoadedMsg{seq: seq, settings: settings, err: err}
		}
	})
}

func (m Model) loadSettingsKeepingNotice() (Model, tea.Cmd) {
	m.seq++
	seq := m.seq
	m.loading = true
	m.loadLabel = "Loading settings..."
	m.err = nil
	m.refreshViewport()
	backend := m.backend
	cmd := func() tea.Msg {
		settings, err := backend.Settings()
		return settingsLoadedMsg{seq: seq, settings: settings, err: err}
	}
	return m, tea.Batch(m.spinner.Tick, cmd)
}

func (m Model) initializeProject() (Model, tea.Cmd) {
	backend := m.backend
	return m.startLoad("Initializing APEX project...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			message, err := backend.InitializeProject()
			return projectInitializedMsg{seq: seq, message: message, err: err}
		}
	})
}

func (m Model) retryOverviewRun() (Model, tea.Cmd) {
	backend, id := m.backend, m.overviewPendingID
	return m.startLoad("Opening run details...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.RunDetail(id)
			return overviewRunDetailLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) retryOverviewComparison() (Model, tea.Cmd) {
	backend, id := m.backend, m.overviewPendingID
	return m.startLoad("Opening comparison details...", func(seq int) tea.Cmd {
		return func() tea.Msg {
			detail, err := backend.ComparisonDetail(id)
			return overviewComparisonDetailLoadedMsg{seq: seq, detail: detail, err: err}
		}
	})
}

func (m Model) retryAfterError() (Model, tea.Cmd) {
	switch m.screen {
	case ScreenOverview:
		if m.overviewPendingKind == "comparison" && m.overviewPendingID != "" {
			return m.retryOverviewComparison()
		}
		if m.overviewPendingKind == "run" && m.overviewPendingID != "" {
			return m.retryOverviewRun()
		}
		return m.loadOverview()
	case ScreenBenchmarkLab:
		if m.rbMode == rbDetail && m.suiteDetailPath != "" {
			return m.inspectSuite(m.suiteDetailPath)
		}
		return m.loadSuites()
	case ScreenABExperiments:
		return m.loadEvaluatedRuns()
	case ScreenSkillLibrary:
		if m.skillsMode == skillsDetail && m.skillDetailPath != "" {
			return m.inspectSkill(m.skillDetailPath)
		}
		return m.loadSkills()
	case ScreenResultsAnalytics:
		switch m.resultsMode {
		case resultsRunDetail:
			if m.runDetail != nil {
				return m.loadRunDetail(m.runDetail.Summary.ID)
			}
		case resultsComparisonDetail:
			if m.comparisonDetail != nil {
				return m.loadComparisonDetail(m.comparisonDetail.ComparisonID)
			}
		case resultsComparisons:
			return m.loadComparisons()
		}
		return m.loadRuns()
	case ScreenReports:
		if m.reportID != "" {
			if m.reportKind == "comparison" {
				return m.loadComparisonReport(m.reportID)
			}
			if m.reportKind == "evaluation" {
				return m.loadRunReport(m.reportID)
			}
		}
		return m.loadReports()
	case ScreenSettingsAgents:
		return m.loadSettings()
	}
	return m, nil
}

func (m *Model) scrollViewport(key string) {
	switch key {
	case "pgup":
		m.viewport.ViewUp()
	case "pgdown":
		m.viewport.ViewDown()
	case "home":
		m.viewport.GotoTop()
	case "end":
		m.viewport.GotoBottom()
	case "ctrl+u":
		m.viewport.HalfViewUp()
	case "ctrl+d":
		m.viewport.HalfViewDown()
	}
}

func (m *Model) scrollDetail(key string) {
	switch key {
	case "up", "k":
		m.viewport.LineUp(1)
	case "down", "j":
		m.viewport.LineDown(1)
	default:
		m.scrollViewport(key)
	}
}

func scrollViewportKey(key string) bool {
	switch key {
	case "pgup", "pgdown", "home", "end", "ctrl+u", "ctrl+d":
		return true
	}
	return false
}

func detailScrollKey(key string) bool {
	switch key {
	case "up", "down", "j", "k":
		return true
	}
	return scrollViewportKey(key)
}

func digitSection(key string) (int, bool) {
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		idx := int(key[0] - '1')
		if idx >= 0 && idx < len(sections) {
			return idx, true
		}
	}
	return 0, false
}

func sectionIndex(screen Screen) int {
	for i, sec := range sections {
		if sec.Screen == screen {
			return i
		}
	}
	return 0
}

func sectionByScreen(screen Screen) sectionInfo {
	return sections[clampInt(sectionIndex(screen), 0, len(sections)-1)]
}

func timestampsDesc(a, b string) bool {
	at, aerr := time.Parse(time.RFC3339Nano, a)
	bt, berr := time.Parse(time.RFC3339Nano, b)
	if aerr == nil && berr == nil {
		return at.After(bt)
	}
	return a > b
}

func moveCursor(cursor *int, count, delta int) {
	if count <= 0 {
		*cursor = 0
		return
	}
	next := *cursor + delta
	if next < 0 {
		next = 0
	}
	if next >= count {
		next = count - 1
	}
	*cursor = next
}

func clampInt(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type overviewLoadedMsg struct {
	seq      int
	overview OverviewView
	err      error
}

type overviewRunDetailLoadedMsg struct {
	seq    int
	detail RunDetail
	err    error
}

type overviewComparisonDetailLoadedMsg struct {
	seq    int
	detail ComparisonView
	err    error
}

type suitesLoadedMsg struct {
	seq    int
	suites []SuiteSummary
	err    error
}

type suiteInspectedMsg struct {
	seq    int
	path   string
	detail SuiteDetail
	err    error
}

type suitePreviewLoadedMsg struct {
	seq    int
	path   string
	detail SuiteDetail
	err    error
}

type runPreparedMsg struct {
	seq    int
	result PrepareResult
	err    error
}

type evaluatedRunsLoadedMsg struct {
	seq  int
	runs []EvaluatedRun
	err  error
}

type comparisonCreatedMsg struct {
	seq        int
	comparison ComparisonView
	err        error
}

type runsLoadedMsg struct {
	seq  int
	runs []RunSummary
	err  error
}

type runDetailLoadedMsg struct {
	seq    int
	detail RunDetail
	err    error
}

type comparisonsLoadedMsg struct {
	seq         int
	comparisons []ComparisonSummary
	err         error
}

type comparisonLoadedMsg struct {
	seq    int
	detail ComparisonView
	err    error
}

type skillsLoadedMsg struct {
	seq    int
	skills []SkillSummary
	err    error
}

type skillInspectedMsg struct {
	seq    int
	path   string
	detail SkillDetail
	err    error
}

type reportsLoadedMsg struct {
	seq     int
	reports []ReportSummary
	err     error
}

type reportRunLoadedMsg struct {
	seq    int
	detail RunDetail
	err    error
}

type reportComparisonLoadedMsg struct {
	seq    int
	detail ComparisonView
	err    error
}

type settingsLoadedMsg struct {
	seq      int
	settings SettingsView
	err      error
}

type projectInitializedMsg struct {
	seq     int
	message string
	err     error
}
