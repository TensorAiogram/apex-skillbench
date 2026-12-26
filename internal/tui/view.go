package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	// A restrained research-console palette: cool blue for interaction, teal for
	// verified success, amber for caution, and coral for failures.
	accentColor = lipgloss.AdaptiveColor{Light: "#365FA8", Dark: "#8AAEFF"}
	mutedColor  = lipgloss.AdaptiveColor{Light: "#687386", Dark: "#8995A8"}
	okColor     = lipgloss.AdaptiveColor{Light: "#18794E", Dark: "#72C9A0"}
	warnColor   = lipgloss.AdaptiveColor{Light: "#8B5D10", Dark: "#E6B86C"}
	errColor    = lipgloss.AdaptiveColor{Light: "#A23D47", Dark: "#E98288"}

	dividerColor            = lipgloss.AdaptiveColor{Light: "#C6CBD3", Dark: "#394252"}
	headerSectionForeground = lipgloss.AdaptiveColor{Light: "#18202D", Dark: "#E8EDF5"}
	panelTitleForeground    = lipgloss.AdaptiveColor{Light: "#202938", Dark: "#D9E1ED"}
	activeBackground        = lipgloss.AdaptiveColor{Light: "#E4ECFA", Dark: "#202B40"}

	titleStyle           = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	headingStyle         = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	headerSectionStyle   = lipgloss.NewStyle().Bold(true).Foreground(headerSectionForeground)
	mutedStyle           = lipgloss.NewStyle().Foreground(mutedColor)
	okStyle              = lipgloss.NewStyle().Bold(true).Foreground(okColor)
	warnStyle            = lipgloss.NewStyle().Bold(true).Foreground(warnColor)
	errStyle             = lipgloss.NewStyle().Bold(true).Foreground(errColor)
	accentStyle          = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	selectedStyle        = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	normalStyle          = lipgloss.NewStyle()
	boldStyle            = lipgloss.NewStyle().Bold(true)
	keyStyle             = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	dividerStyle         = lipgloss.NewStyle().Foreground(dividerColor)
	panelTitleStyle      = lipgloss.NewStyle().Bold(true).Foreground(panelTitleForeground)
	panelTitleFocusStyle = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	navActiveStyle       = lipgloss.NewStyle().Bold(true).Foreground(accentColor).Background(activeBackground)
	selectedRowStyle     = lipgloss.NewStyle().Background(activeBackground)
	statValueStyle       = lipgloss.NewStyle().Bold(true).Foreground(accentColor)
)

type layoutInfo struct {
	width  int
	height int

	headerLines int
	footerLines int
	bodyHeight  int

	sidebar      bool
	sidebarWidth int

	compactNav      bool
	workspaceWidth  int
	workspaceHeight int

	hasNotice     bool
	contentHeight int

	split      bool
	splitLeft  int
	splitRight int

	stacked           bool
	stackTopHeight    int
	stackBottomHeight int

	hasPanelHeading bool

	detailOuterWidth  int
	detailOuterHeight int
	detailWidth       int
	detailHeight      int
}

func (m Model) splitEligible() bool {
	switch m.screen {
	case ScreenOverview, ScreenSettingsAgents:
		return false
	case ScreenABExperiments:
		return m.abMode != abResult
	case ScreenResultsAnalytics:
		return !m.overviewReturn
	case ScreenBenchmarkLab, ScreenSkillLibrary, ScreenReports:
		return true
	}
	return false
}

func (m Model) layout() layoutInfo {
	w := m.width
	h := m.height
	if w < 1 {
		w = defaultWidth
	}
	if h < 1 {
		h = defaultHeight
	}
	lay := layoutInfo{width: w, height: h}
	if h >= 8 {
		lay.headerLines = 2
	} else {
		lay.headerLines = 1
	}
	lay.footerLines = 1
	lay.bodyHeight = maxInt(1, h-lay.headerLines-lay.footerLines)

	lay.sidebar = w >= 80 && h >= 16
	if lay.sidebar {
		lay.sidebarWidth = 22
		if m.sidebarCollapsed {
			lay.sidebarWidth = 8
		}
		lay.workspaceWidth = maxInt(1, w-lay.sidebarWidth-1)
	} else {
		lay.workspaceWidth = w
	}

	lay.compactNav = !lay.sidebar && lay.bodyHeight >= 5 && lay.workspaceWidth >= 12
	lay.workspaceHeight = maxInt(1, lay.bodyHeight-boolInt(lay.compactNav))

	lay.hasNotice = m.notice != "" && m.err == nil && !m.loading && m.inputTarget == inputNone
	lay.contentHeight = maxInt(1, lay.workspaceHeight-boolInt(lay.hasNotice))

	lay.split = m.splitEligible() && lay.workspaceWidth >= 72 && lay.contentHeight >= 10
	if lay.split {
		paneWidth := lay.workspaceWidth - 3 // reserve breathing room around the divider
		lay.splitLeft = clampInt(paneWidth*36/100, 28, 40)
		if paneWidth-lay.splitLeft < 32 {
			lay.splitLeft = maxInt(28, paneWidth-32)
		}
		lay.splitRight = maxInt(1, paneWidth-lay.splitLeft)
		lay.detailOuterWidth = lay.splitRight
		lay.detailOuterHeight = lay.contentHeight
		lay.detailWidth = maxInt(4, lay.splitRight-4)
		lay.detailHeight = maxInt(1, lay.contentHeight-2)
		return lay
	}

	lay.stacked = !lay.sidebar && m.splitEligible() && lay.workspaceWidth >= 52 && lay.workspaceWidth < 72 && lay.contentHeight >= 14
	if lay.stacked {
		lay.stackTopHeight = maxInt(6, lay.contentHeight*44/100)
		lay.stackBottomHeight = maxInt(1, lay.contentHeight-lay.stackTopHeight-1)
	}

	lay.hasPanelHeading = lay.workspaceWidth >= 36 && lay.contentHeight >= 6
	lay.detailOuterWidth = lay.workspaceWidth
	lay.detailOuterHeight = lay.contentHeight
	if lay.hasPanelHeading {
		lay.detailWidth = maxInt(4, lay.workspaceWidth-4)
		lay.detailHeight = maxInt(1, lay.contentHeight-2)
	} else {
		lay.detailWidth = maxInt(1, lay.workspaceWidth)
		lay.detailHeight = maxInt(1, lay.contentHeight)
	}
	return lay
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// View implements tea.Model. It always renders a full-screen frame.
func (m Model) View() string {
	lay := m.layout()
	header := m.renderHeader(lay)
	footer := m.renderFooter(lay)
	body := m.renderBody(lay)
	return fitScreen(header+"\n"+body+"\n"+footer, lay.width, lay.height)
}

func (m Model) projectStatus() (string, string, lipgloss.Style) {
	switch {
	case !m.projectConfigKnown:
		return "…", "checking project", mutedStyle
	case m.projectConfigExists:
		return "●", "project configured", okStyle
	default:
		return "○", "project not initialized", warnStyle
	}
}

func (m Model) projectStatusShort() (string, string, lipgloss.Style) {
	switch {
	case !m.projectConfigKnown:
		return "…", "checking", mutedStyle
	case m.projectConfigExists:
		return "●", "configured", okStyle
	default:
		return "○", "no config", warnStyle
	}
}

func (m Model) renderHeader(lay layoutInfo) string {
	sec := sectionByScreen(m.screen)
	glyph, statusText, statusStyle := m.projectStatus()
	if lay.width < 70 {
		glyph, statusText, statusStyle = m.projectStatusShort()
	}
	status := statusStyle.Render(glyph + " " + statusText)

	brand := titleStyle.Render("APEX")
	if lay.width >= 52 {
		brand += " " + mutedStyle.Render("/ SKILLBENCH")
	}
	if m.version != "" && lay.width >= 72 {
		brand += " " + mutedStyle.Render("· v"+m.version)
	}
	section := fmt.Sprintf("%02d  %s", sectionIndex(m.screen)+1, sec.Title)
	left := brand
	if lay.width >= 32 {
		left += "   " + mutedStyle.Render("/") + "   " + headerSectionStyle.Render(section)
	}

	leftW := ansi.StringWidth(left)
	rightW := ansi.StringWidth(status)
	if leftW+1+rightW > lay.width {
		availLeft := lay.width - rightW - 2
		if availLeft < 4 {
			status = ""
			rightW = 0
			availLeft = lay.width
		}
		left = ansi.Truncate(left, maxInt(1, availLeft), "…")
		leftW = ansi.StringWidth(left)
	}
	if status != "" {
		gap := lay.width - leftW - rightW
		if gap < 1 {
			gap = 1
		}
		left += strings.Repeat(" ", gap) + status
	}
	line := ansi.Truncate(left, lay.width, "…")
	if lay.headerLines == 1 {
		return line
	}
	context := mutedStyle.Render("  " + sec.Description)
	return line + "\n" + ansi.Truncate(context, lay.width, "…")
}

type keyHint struct {
	key   string
	label string
}

func (m Model) footerHints(lay layoutInfo) []keyHint {
	if m.err != nil {
		return []keyHint{{"esc", "dismiss"}, {"r", "retry"}, {"ctrl+c", "quit"}}
	}
	if m.loading {
		return []keyHint{{"esc", "cancel"}, {"ctrl+c", "quit"}}
	}
	if m.inputTarget != inputNone {
		return []keyHint{{"enter", "confirm"}, {"esc", "cancel"}}
	}
	if m.focusSidebar && lay.sidebar {
		return []keyHint{{"↑↓", "move"}, {"enter", "open"}, {"esc", "close"}, {"q", "quit"}}
	}
	nav := []keyHint{{"[ ]", "section"}}
	if lay.sidebar {
		toggle := "collapse"
		if m.sidebarCollapsed {
			toggle = "expand"
		}
		nav = []keyHint{{"←", "sidebar"}, {"ctrl+b", toggle}}
	}
	quit := keyHint{"q", "quit"}
	switch m.screen {
	case ScreenOverview:
		return append([]keyHint{{"↑↓", "select row"}, {"tab", "table"}, {"enter", "inspect"}, {"pgup/pgdn", "scroll"}, {"r", "refresh"}}, append(nav, quit)...)
	case ScreenBenchmarkLab:
		switch m.rbMode {
		case rbList:
			return append([]keyHint{{"↑↓", "select"}, {"enter", "inspect"}, {"esc", "overview"}, {"p", "path"}, {"r", "refresh"}}, append(nav, quit)...)
		case rbDetail:
			return append([]keyHint{{"↑↓", "task"}, {"enter", "prepare"}, {"pgup/pgdn", "scroll"}, {"r", "refresh"}}, append(nav, keyHint{"esc", "suites"}, quit)...)
		case rbPrepared:
			return []keyHint{{"↑↓/pgup", "scroll"}, {"enter", "suites"}, {"esc", "details"}, quit}
		}
	case ScreenABExperiments:
		switch m.abMode {
		case abPickBaseline:
			return append([]keyHint{{"↑↓", "select"}, {"enter", "set baseline"}, {"esc", "overview"}, {"r", "refresh"}}, append(nav, quit)...)
		case abPickCandidate:
			return []keyHint{{"↑↓", "select"}, {"enter", "compare"}, {"r", "refresh"}, {"esc", "baseline"}, quit}
		case abResult:
			return []keyHint{{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"r", "reload"}, {"esc", "choose again"}, quit}
		}
	case ScreenSkillLibrary:
		if m.skillsMode == skillsList {
			return append([]keyHint{{"↑↓", "select"}, {"enter", "inspect"}, {"esc", "overview"}, {"p", "path"}, {"r", "refresh"}}, append(nav, quit)...)
		}
		return []keyHint{{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"r", "refresh"}, {"esc", "skills"}, quit}
	case ScreenResultsAnalytics:
		switch m.resultsMode {
		case resultsRuns:
			return append([]keyHint{{"↑↓", "select"}, {"enter", "open"}, {"esc", "overview"}, {"tab", "comparisons"}, {"s", "sort"}, {"f", "filter"}, {"r", "refresh"}}, append(nav, quit)...)
		case resultsRunDetail:
			back := "results"
			if m.overviewReturn {
				back = "overview"
			}
			return []keyHint{{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"r", "reload"}, {"esc", back}, quit}
		case resultsComparisons:
			return append([]keyHint{{"↑↓", "select"}, {"enter", "open"}, {"esc", "overview"}, {"tab", "runs"}, {"r", "refresh"}}, append(nav, quit)...)
		case resultsComparisonDetail:
			back := "results"
			if m.overviewReturn {
				back = "overview"
			}
			return []keyHint{{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"r", "reload"}, {"esc", back}, quit}
		}
	case ScreenReports:
		if m.reportMode == reportsList {
			return append([]keyHint{{"↑↓", "select"}, {"enter", "open"}, {"esc", "overview"}, {"r", "refresh"}}, append(nav, quit)...)
		}
		return []keyHint{{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"r", "reload"}, {"esc", "reports"}, quit}
	case ScreenSettingsAgents:
		return append([]keyHint{{"↑↓", "scroll"}, {"pgup/pgdn", "page"}, {"i", "init"}, {"esc", "overview"}, {"r", "refresh"}}, append(nav, quit)...)
	}
	return []keyHint{quit}
}

func (m Model) renderFooter(lay layoutInfo) string {
	hints := append([]keyHint(nil), m.footerHints(lay)...)
	if lay.width < 100 {
		for i := range hints {
			hints[i] = compactHint(hints[i])
		}
	}
	for ansi.StringWidth(renderHints(hints)) > lay.width {
		remove := -1
		lowestPriority := 100
		for i, hint := range hints {
			if hint.key == "q" || hint.key == "ctrl+c" {
				continue
			}
			priority := footerHintPriority(hint)
			if priority < lowestPriority {
				lowestPriority = priority
				remove = i
			}
		}
		if remove < 0 {
			break
		}
		hints = append(hints[:remove], hints[remove+1:]...)
	}
	return ansi.Truncate(renderHints(hints), lay.width, "…")
}

func compactHint(hint keyHint) keyHint {
	switch hint.key {
	case "pgup/pgdn":
		hint.key = "pg↑/↓"
	}
	switch hint.label {
	case "select row", "select":
		hint.label = "rows"
	case "inspect", "open":
		hint.label = "open"
	case "table":
		hint.label = "focus"
	case "refresh":
		hint.label = "reload"
	case "section":
		hint.label = "nav"
	case "sidebar":
		hint.label = "nav"
	case "collapse", "expand":
		hint.label = "rail"
	}
	return hint
}

func renderHints(hints []keyHint) string {
	parts := make([]string, 0, len(hints))
	for _, hint := range hints {
		parts = append(parts, keyStyle.Render(hint.key)+" "+mutedStyle.Render(hint.label))
	}
	return strings.Join(parts, "  ")
}

func footerHintPriority(hint keyHint) int {
	switch hint.label {
	case "select row", "rows", "select", "inspect", "open", "prepare", "compare", "set baseline", "confirm", "cancel", "overview", "suites", "details", "results", "reports", "baseline", "dismiss", "retry", "move", "page", "scroll":
		return 30
	case "table", "focus":
		return 25
	case "collapse", "expand", "rail", "sidebar":
		return 20
	case "refresh", "reload":
		return 15
	case "quit":
		return 100
	default:
		return 1
	}
}

func (m Model) renderBody(lay layoutInfo) string {
	if lay.sidebar {
		sidebar := m.renderSidebar(lay)
		divider := renderVerticalDivider(lay.bodyHeight)
		workspace := m.renderWorkspace(lay)
		return fitLinesHeight(lipgloss.JoinHorizontal(lipgloss.Top, sidebar, divider, workspace), lay.bodyHeight)
	}
	parts := make([]string, 0, 2)
	if lay.compactNav {
		parts = append(parts, m.renderCompactNav(lay.width))
	}
	parts = append(parts, m.renderWorkspace(lay))
	return fitLinesHeight(strings.Join(parts, "\n"), lay.bodyHeight)
}

func (m Model) renderSidebar(lay layoutInfo) string {
	width := maxInt(1, lay.sidebarWidth)
	lines := make([]string, 0, lay.bodyHeight)
	if m.sidebarCollapsed {
		lines = append(lines, titleStyle.Render("APEX"), "")
		codes := []string{"OV", "LAB", "A/B", "SKL", "RES", "RPT", "CFG"}
		for i, sec := range sections {
			code := codes[i]
			switch {
			case m.focusSidebar && i == m.sidebarCursor:
				lines = append(lines, navActiveStyle.Width(width-1).Render("›"+code))
			case sec.Screen == m.screen:
				lines = append(lines, selectedStyle.Render("›"+code))
			default:
				lines = append(lines, mutedStyle.Render(" "+code))
			}
		}
		if len(lines)+3 <= lay.bodyHeight {
			lines = append(lines, "", mutedStyle.Render("●"))
			glyph, _, status := m.projectStatusShort()
			lines[len(lines)-1] = status.Render(glyph)
		}
	} else {
		lines = append(lines, mutedStyle.Render("WORKSPACE"), "")
		for i, sec := range sections {
			label := sec.Title
			switch {
			case m.focusSidebar && i == m.sidebarCursor:
				lines = append(lines, navActiveStyle.Width(width-1).Render("› "+label))
			case sec.Screen == m.screen:
				lines = append(lines, selectedStyle.Render("› "+label))
			default:
				lines = append(lines, mutedStyle.Render("  "+label))
			}
		}
		if len(lines)+3 <= lay.bodyHeight {
			lines = append(lines, "", mutedStyle.Render("PROJECT"))
			glyph, text, status := m.projectStatusShort()
			lines = append(lines, status.Render(ansi.Truncate(glyph+" "+text, width, "…")))
		}
	}
	for len(lines) < lay.bodyHeight {
		lines = append(lines, "")
	}
	if len(lines) > lay.bodyHeight {
		lines = lines[:lay.bodyHeight]
	}
	for i, line := range lines {
		lines[i] = padLine(ansi.Truncate(line, width, "…"), width)
	}
	return strings.Join(lines, "\n")
}

func renderVerticalDivider(height int) string {
	if height < 1 {
		return ""
	}
	lines := make([]string, height)
	for i := range lines {
		lines[i] = dividerStyle.Render("│")
	}
	return strings.Join(lines, "\n")
}

func joinPanes(left, right string, leftWidth, rightWidth, height int) string {
	return lipgloss.JoinHorizontal(lipgloss.Top,
		clipBlock(left, leftWidth, height),
		" ",
		renderVerticalDivider(height),
		" ",
		clipBlock(right, rightWidth, height),
	)
}

func joinStack(top, bottom string, width, topHeight, bottomHeight int) string {
	divider := dividerStyle.Render(strings.Repeat("─", maxInt(1, width)))
	return clipBlock(top, width, topHeight) + "\n" +
		ansi.Truncate(divider, width, "…") + "\n" +
		clipBlock(bottom, width, bottomHeight)
}

func (m Model) renderCompactNav(width int) string {
	activeIdx := sectionIndex(m.screen)
	parts := make([]string, 0, len(sections))
	for i, sec := range sections {
		label := fmt.Sprintf("%d %s", i+1, sec.Short)
		if sec.Screen == m.screen {
			parts = append(parts, selectedStyle.Render("▌"+label))
		} else {
			parts = append(parts, mutedStyle.Render(label))
		}
	}
	full := strings.Join(parts, mutedStyle.Render(" · "))
	if ansi.StringWidth(full) <= width {
		return full
	}
	sec := sections[clampInt(activeIdx, 0, len(sections)-1)]
	active := selectedStyle.Render(ansi.Truncate(fmt.Sprintf("▌ %d/%d %s", activeIdx+1, len(sections), sec.Title), width, "…"))
	hint := mutedStyle.Render("  [ ] switch")
	if ansi.StringWidth(active)+ansi.StringWidth(hint) <= width {
		return active + hint
	}
	return ansi.Truncate(active, width, "…")
}

func (m Model) renderWorkspace(lay layoutInfo) string {
	w, h := lay.workspaceWidth, lay.workspaceHeight
	if m.err != nil {
		return m.renderErrorOverlay(w, h)
	}
	if m.loading {
		return m.renderLoadingOverlay(w, h)
	}
	if m.inputTarget != inputNone {
		return m.renderInputOverlay(w, h, lay)
	}
	var body string
	if lay.hasNotice {
		body = m.renderNotice(w) + "\n" + m.renderScreen(lay)
	} else {
		body = m.renderScreen(lay)
	}
	return fitLinesHeight(body, h)
}

func (m Model) renderNotice(width int) string {
	style := okStyle
	prefix := "✓ "
	if m.noticeIsError {
		style = errStyle
		prefix = "! "
	}
	if width < 4 {
		prefix = ""
	}
	return style.Render(ansi.Truncate(prefix+m.notice, width, "…"))
}

func (m Model) renderLoadingOverlay(width, height int) string {
	content := m.spinner.View() + " " + mutedStyle.Render(ansi.Truncate(m.loadLabel, maxInt(8, width-10), "…"))
	if width >= 24 && height >= 5 {
		boxW := minInt(width-4, 60)
		box := renderPanel("Loading", content, boxW, 5, true)
		return lipgloss.Place(maxInt(1, width), maxInt(1, height), lipgloss.Center, lipgloss.Center, box)
	}
	return clipBlock(content, width, height)
}

func (m Model) renderErrorOverlay(width, height int) string {
	message := ""
	if m.err != nil {
		message = m.err.Error()
	}
	if width < 20 || height < 5 {
		lines := wrapPlain(message, maxInt(8, width))
		lines = append(lines, mutedStyle.Render(ansi.Truncate("esc dismiss · r retry", width, "…")))
		var b strings.Builder
		b.WriteString(errStyle.Render("Error"))
		for _, line := range lines {
			b.WriteString("\n")
			b.WriteString(line)
		}
		return clipBlock(b.String(), width, height)
	}
	boxW := minInt(width, 78)
	wrapW := maxInt(10, boxW-6)
	lines := wrapPlain(message, wrapW)
	lines = append(lines, "", mutedStyle.Render(ansi.Truncate("esc dismiss · r retry", wrapW, "…")))
	content := strings.Join(lines, "\n")
	innerH := len(lines)
	boxH := minInt(height, innerH+2)
	box := renderPanel("Error", content, boxW, boxH, true)
	return lipgloss.Place(maxInt(1, width), maxInt(1, height), lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderInputOverlay(width, height int, lay layoutInfo) string {
	title := "Open benchmark suite by path"
	if m.inputTarget == inputSkillPath {
		title = "Inspect Skill directory by path"
	}
	if width < 20 || height < 5 {
		lines := []string{
			headingStyle.Render(ansi.Truncate(title, width, "…")),
			ansi.Truncate(m.pathInput.View(), width, "…"),
			mutedStyle.Render(ansi.Truncate("enter confirm · esc cancel", width, "…")),
		}
		if m.notice != "" {
			style := okStyle
			if m.noticeIsError {
				style = errStyle
			}
			lines = append(lines, style.Render(ansi.Truncate(m.notice, width, "…")))
		}
		return clipBlock(strings.Join(lines, "\n"), width, height)
	}
	boxW := minInt(width, 80)
	wrapW := maxInt(10, boxW-6)
	lines := []string{
		mutedStyle.Render(ansi.Truncate("Enter an absolute path or a path relative to the project directory.", wrapW, "…")),
		"",
		ansi.Truncate(m.pathInput.View(), wrapW, "…"),
	}
	if m.notice != "" {
		style := okStyle
		if m.noticeIsError {
			style = errStyle
		}
		lines = append(lines, "", style.Render(ansi.Truncate(m.notice, wrapW, "…")))
	}
	lines = append(lines, "", mutedStyle.Render(ansi.Truncate("enter confirm · esc cancel", wrapW, "…")))
	content := strings.Join(lines, "\n")
	boxH := minInt(height, len(lines)+2)
	box := renderPanel(title, content, boxW, boxH, true)
	return lipgloss.Place(maxInt(1, width), maxInt(1, height), lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderScreen(lay layoutInfo) string {
	switch m.screen {
	case ScreenOverview:
		if m.overview == nil {
			return renderSinglePanel(lay, "Overview", renderEmptyState("No overview data loaded", "Press r to reload project data.", lay.detailWidth, lay.detailHeight))
		}
		return m.renderViewportSingle(lay, "Overview")
	case ScreenBenchmarkLab:
		return m.renderBenchmarkScreen(lay)
	case ScreenABExperiments:
		return m.renderABScreen(lay)
	case ScreenSkillLibrary:
		return m.renderSkillsScreen(lay)
	case ScreenResultsAnalytics:
		return m.renderResultsScreen(lay)
	case ScreenReports:
		return m.renderReportsScreen(lay)
	case ScreenSettingsAgents:
		if m.settings == nil {
			return renderSinglePanel(lay, "Agents & Settings", renderEmptyState("Settings unavailable", "Press r to reload project configuration.", lay.detailWidth, lay.detailHeight))
		}
		return m.renderViewportSingle(lay, "Agents & Settings")
	}
	return ""
}

func (m Model) renderBenchmarkScreen(lay layoutInfo) string {
	if m.rbMode == rbList && len(m.suites) == 0 {
		empty := renderEmptyState("No benchmark suites found", "No suite.yaml directories were discovered under this project.\nPress p to enter a suite path, or r to rescan.", lay.workspaceWidth-4, lay.contentHeight-2)
		return renderSinglePanel(lay, "Benchmark Lab", empty)
	}
	if lay.stacked && m.rbMode == rbList {
		top := renderPanel("Benchmark Suites", m.suiteListContent(lay.workspaceWidth-4, lay.stackTopHeight-2), lay.workspaceWidth, lay.stackTopHeight, true)
		selectedPath := m.suites[clampInt(m.suiteCursor, 0, len(m.suites)-1)].Path
		preview := buildSuitePreview(m.suitePreview, m.suitePreviewLoading, m.suitePreviewErr, selectedPath, lay.workspaceWidth-4)
		bottom := renderPanel("Suite Inspector", preview, lay.workspaceWidth, lay.stackBottomHeight, false)
		return joinStack(top, bottom, lay.workspaceWidth, lay.stackTopHeight, lay.stackBottomHeight)
	}
	if lay.split {
		leftContent := m.suiteListContent(lay.splitLeft-4, lay.contentHeight-2)
		left := renderPanel("Benchmark Suites", leftContent, lay.splitLeft, lay.contentHeight, m.rbMode == rbList)
		var rightTitle, rightContent string
		focused := true
		switch m.rbMode {
		case rbList:
			rightTitle = "Suite Inspector"
			selectedPath := ""
			if len(m.suites) > 0 {
				selectedPath = m.suites[clampInt(m.suiteCursor, 0, len(m.suites)-1)].Path
			}
			rightContent = buildSuitePreview(m.suitePreview, m.suitePreviewLoading, m.suitePreviewErr, selectedPath, lay.detailWidth)
			focused = false
		case rbDetail:
			rightTitle = "Suite Details"
			rightContent = m.viewport.View()
		case rbPrepared:
			rightTitle = "Run Prepared"
			rightContent = m.viewport.View()
		}
		right := renderPanel(rightTitle, rightContent, lay.splitRight, lay.contentHeight, focused)
		return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
	}
	switch m.rbMode {
	case rbList:
		return renderSinglePanel(lay, "Benchmark Lab", m.suiteListContent(lay.detailWidth, lay.detailHeight))
	case rbDetail:
		return m.renderViewportSingle(lay, "Suite Details")
	case rbPrepared:
		return m.renderViewportSingle(lay, "Run Prepared")
	}
	return ""
}

func (m Model) renderABScreen(lay layoutInfo) string {
	if m.abMode == abResult {
		return m.renderViewportSingle(lay, "Comparison Result")
	}
	if len(m.evaluatedRuns) == 0 {
		empty := renderEmptyState("No evaluated runs available", "A/B experiments compare two runs that have verified evaluation artifacts.\n\nPrepare a run in Benchmark Lab, complete any required agent step, then evaluate it in the CLI:\n  apex benchmark evaluate RUN_DIRECTORY\n\nThe TUI does not execute benchmarks or agents.", lay.workspaceWidth-4, lay.contentHeight-2)
		return renderSinglePanel(lay, "A/B Experiments", empty)
	}
	if lay.stacked {
		top := renderPanel("Evaluated Runs", m.abListContent(lay.workspaceWidth-4, lay.stackTopHeight-2), lay.workspaceWidth, lay.stackTopHeight, true)
		bottom := renderPanel("Experiment Setup", buildABSetupPreview(m, lay.workspaceWidth-4), lay.workspaceWidth, lay.stackBottomHeight, false)
		return joinStack(top, bottom, lay.workspaceWidth, lay.stackTopHeight, lay.stackBottomHeight)
	}
	if lay.split {
		leftContent := m.abListContent(lay.splitLeft-4, lay.contentHeight-2)
		left := renderPanel("Evaluated Runs", leftContent, lay.splitLeft, lay.contentHeight, true)
		right := renderPanel("Experiment Setup", buildABSetupPreview(m, lay.detailWidth), lay.splitRight, lay.contentHeight, false)
		return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
	}
	step := "Step 1 of 2 · choose the baseline run"
	if m.abMode == abPickCandidate {
		step = "Step 2 of 2 · choose the Skill-enabled run"
	}
	prefix := []string{headingStyle.Render(ansi.Truncate(step, lay.detailWidth, "…"))}
	if m.abMode == abPickCandidate && m.abBaseline >= 0 && m.abBaseline < len(m.evaluatedRuns) {
		prefix = append(prefix, mutedStyle.Render(ansi.Truncate("Baseline: "+m.evaluatedRuns[m.abBaseline].ID, lay.detailWidth, "…")))
	}
	prefix = append(prefix, "")
	listHeight := maxInt(1, lay.detailHeight-len(prefix))
	content := strings.Join(prefix, "\n") + "\n" + m.abListContent(lay.detailWidth, listHeight)
	return renderSinglePanel(lay, "A/B Experiments", content)
}

func (m Model) renderSkillsScreen(lay layoutInfo) string {
	if m.skillsMode == skillsList && len(m.skills) == 0 {
		empty := renderEmptyState("No Skills discovered", "No SKILL.md directories were found under this project.\nPress p to enter a Skill directory path, or r to rescan.\n\nInspection is read-only; Skills cannot be installed, edited, or removed from the TUI.", lay.workspaceWidth-4, lay.contentHeight-2)
		return renderSinglePanel(lay, "Skill Library", empty)
	}
	if lay.stacked && m.skillsMode == skillsList {
		top := renderPanel("Skill Library", m.skillsListContent(lay.workspaceWidth-4, lay.stackTopHeight-2), lay.workspaceWidth, lay.stackTopHeight, true)
		selected := m.skills[clampInt(m.skillCursor, 0, len(m.skills)-1)]
		bottom := renderPanel("Skill Preview", buildSkillPreview(selected, lay.workspaceWidth-4), lay.workspaceWidth, lay.stackBottomHeight, false)
		return joinStack(top, bottom, lay.workspaceWidth, lay.stackTopHeight, lay.stackBottomHeight)
	}
	if lay.split {
		leftContent := m.skillsListContent(lay.splitLeft-4, lay.contentHeight-2)
		left := renderPanel("Skill Library", leftContent, lay.splitLeft, lay.contentHeight, m.skillsMode == skillsList)
		rightTitle := "Skill Preview"
		rightContent := buildSkillPreview(m.skills[clampInt(m.skillCursor, 0, len(m.skills)-1)], lay.detailWidth)
		focused := false
		if m.skillsMode == skillsDetail {
			rightTitle = "Skill Details"
			rightContent = m.viewport.View()
			focused = true
		}
		right := renderPanel(rightTitle, rightContent, lay.splitRight, lay.contentHeight, focused)
		return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
	}
	if m.skillsMode == skillsDetail {
		return m.renderViewportSingle(lay, "Skill Details")
	}
	return renderSinglePanel(lay, "Skill Library", m.skillsListContent(lay.detailWidth, lay.detailHeight))
}

func (m Model) renderResultsScreen(lay layoutInfo) string {
	switch m.resultsMode {
	case resultsRuns:
		if len(m.runs) == 0 {
			return renderSinglePanel(lay, "Results & Analytics", m.runsListContent(lay.workspaceWidth-4, lay.contentHeight-2))
		}
		if lay.stacked {
			top := renderPanel("Runs", m.runsListContent(lay.workspaceWidth-4, lay.stackTopHeight-2), lay.workspaceWidth, lay.stackTopHeight, true)
			visible := m.visibleRuns()
			var preview string
			if len(visible) == 0 {
				preview = renderEmptyState("No runs match this filter", "Press f to change the filter.", lay.workspaceWidth-4, lay.stackBottomHeight-2)
			} else {
				preview = buildRunPreview(visible[clampInt(m.runCursor, 0, len(visible)-1)], lay.workspaceWidth-4)
			}
			bottom := renderPanel("Run Preview", preview, lay.workspaceWidth, lay.stackBottomHeight, false)
			return joinStack(top, bottom, lay.workspaceWidth, lay.stackTopHeight, lay.stackBottomHeight)
		}
		if lay.split {
			left := renderPanel("Runs", m.runsListContent(lay.splitLeft-4, lay.contentHeight-2), lay.splitLeft, lay.contentHeight, true)
			visible := m.visibleRuns()
			var rightContent string
			if len(visible) == 0 {
				rightContent = renderEmptyState("No runs match this filter", "Press f to change the filter.", lay.detailWidth, lay.detailHeight)
			} else {
				rightContent = buildRunPreview(visible[clampInt(m.runCursor, 0, len(visible)-1)], lay.detailWidth)
			}
			right := renderPanel("Run Preview", rightContent, lay.splitRight, lay.contentHeight, false)
			return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
		}
		return renderSinglePanel(lay, "Results & Analytics", m.runsListContent(lay.detailWidth, lay.detailHeight))
	case resultsRunDetail:
		if m.overviewReturn {
			return m.renderViewportSingle(lay, "Run inspector · Overview selection")
		}
		if lay.split {
			left := renderPanel("Runs", m.runsListContent(lay.splitLeft-4, lay.contentHeight-2), lay.splitLeft, lay.contentHeight, false)
			right := renderPanel("Run Details", m.viewport.View(), lay.splitRight, lay.contentHeight, true)
			return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
		}
		return m.renderViewportSingle(lay, "Run Details")
	case resultsComparisons:
		if len(m.comparisons) == 0 {
			return renderSinglePanel(lay, "Comparisons", m.comparisonsListContent(lay.workspaceWidth-4, lay.contentHeight-2))
		}
		if lay.stacked {
			top := renderPanel("Comparisons", m.comparisonsListContent(lay.workspaceWidth-4, lay.stackTopHeight-2), lay.workspaceWidth, lay.stackTopHeight, true)
			preview := buildComparisonPreview(m.comparisons[clampInt(m.comparisonCursor, 0, len(m.comparisons)-1)], lay.workspaceWidth-4)
			bottom := renderPanel("Comparison Preview", preview, lay.workspaceWidth, lay.stackBottomHeight, false)
			return joinStack(top, bottom, lay.workspaceWidth, lay.stackTopHeight, lay.stackBottomHeight)
		}
		if lay.split {
			left := renderPanel("Comparisons", m.comparisonsListContent(lay.splitLeft-4, lay.contentHeight-2), lay.splitLeft, lay.contentHeight, true)
			rightContent := buildComparisonPreview(m.comparisons[clampInt(m.comparisonCursor, 0, len(m.comparisons)-1)], lay.detailWidth)
			right := renderPanel("Comparison Preview", rightContent, lay.splitRight, lay.contentHeight, false)
			return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
		}
		return renderSinglePanel(lay, "Comparisons", m.comparisonsListContent(lay.detailWidth, lay.detailHeight))
	case resultsComparisonDetail:
		if m.overviewReturn {
			return m.renderViewportSingle(lay, "Comparison inspector · Overview selection")
		}
		if lay.split {
			left := renderPanel("Comparisons", m.comparisonsListContent(lay.splitLeft-4, lay.contentHeight-2), lay.splitLeft, lay.contentHeight, false)
			right := renderPanel("Comparison Details", m.viewport.View(), lay.splitRight, lay.contentHeight, true)
			return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
		}
		return m.renderViewportSingle(lay, "Comparison Details")
	}
	return ""
}

func (m Model) renderReportsScreen(lay layoutInfo) string {
	if m.reportMode == reportsList && len(m.reports) == 0 {
		empty := renderEmptyState("No reports available yet", "Evaluation reports appear after a run is evaluated.\nComparison reports appear after an A/B experiment is created.\n\nThe TUI does not execute evaluations or fabricate reports.", lay.workspaceWidth-4, lay.contentHeight-2)
		return renderSinglePanel(lay, "Reports", empty)
	}
	if m.reportMode == reportsDetail {
		if lay.split {
			left := renderPanel("Reports", m.reportsListContent(lay.splitLeft-4, lay.contentHeight-2), lay.splitLeft, lay.contentHeight, false)
			right := renderPanel("Report", m.viewport.View(), lay.splitRight, lay.contentHeight, true)
			return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
		}
		return m.renderViewportSingle(lay, "Report")
	}
	if lay.stacked {
		top := renderPanel("Reports", m.reportsListContent(lay.workspaceWidth-4, lay.stackTopHeight-2), lay.workspaceWidth, lay.stackTopHeight, true)
		entry := m.reports[clampInt(m.reportCursor, 0, len(m.reports)-1)]
		bottom := renderPanel("Report Preview", buildReportPreview(entry, lay.workspaceWidth-4), lay.workspaceWidth, lay.stackBottomHeight, false)
		return joinStack(top, bottom, lay.workspaceWidth, lay.stackTopHeight, lay.stackBottomHeight)
	}
	if lay.split {
		left := renderPanel("Reports", m.reportsListContent(lay.splitLeft-4, lay.contentHeight-2), lay.splitLeft, lay.contentHeight, true)
		entry := m.reports[clampInt(m.reportCursor, 0, len(m.reports)-1)]
		right := renderPanel("Report Preview", buildReportPreview(entry, lay.detailWidth), lay.splitRight, lay.contentHeight, false)
		return joinPanes(left, right, lay.splitLeft, lay.splitRight, lay.contentHeight)
	}
	return renderSinglePanel(lay, "Reports", m.reportsListContent(lay.detailWidth, lay.detailHeight))
}

func renderSinglePanel(lay layoutInfo, title, content string) string {
	if !lay.hasPanelHeading {
		return clipBlock(content, lay.workspaceWidth, lay.contentHeight)
	}
	return renderPanel(title, content, lay.workspaceWidth, lay.contentHeight, true)
}

func (m Model) renderViewportSingle(lay layoutInfo, title string) string {
	if !lay.hasPanelHeading {
		return clipBlock(m.viewport.View(), lay.workspaceWidth, lay.contentHeight)
	}
	return renderPanel(title, m.viewport.View(), lay.workspaceWidth, lay.contentHeight, true)
}

func (m Model) suiteListContent(width, height int) string {
	items := make([]listItem, 0, len(m.suites))
	for _, suite := range m.suites {
		items = append(items, listItem{Title: suite.Path, Description: "suite.yaml"})
	}
	return renderItemList(items, m.suiteCursor, width, height)
}

func (m Model) abListContent(width, height int) string {
	items := make([]listItem, 0, len(m.evaluatedRuns))
	for _, run := range m.evaluatedRuns {
		description := fmt.Sprintf("%s/%s · score %.2f%%", run.SuiteID, run.TaskID, run.Score)
		if run.SkillID != "" {
			description += " · skill " + run.SkillID
		}
		if run.AgentID != "" {
			description += " · agent " + run.AgentID
		}
		if run.Model != "" {
			description += " · model " + run.Model
		}
		items = append(items, listItem{Title: run.ID, Description: description, Status: run.Status})
	}
	return renderItemList(items, m.abCursor, width, height)
}

func (m Model) skillsListContent(width, height int) string {
	items := make([]listItem, 0, len(m.skills))
	for _, skill := range m.skills {
		title := skill.Name
		if title == "" {
			title = skill.Path
		}
		description := skill.Description
		if description == "" {
			description = skill.Path
		}
		if skill.Files > 0 {
			description += fmt.Sprintf(" · %d files", skill.Files)
		}
		items = append(items, listItem{Title: title, Description: description, Status: skill.Status})
	}
	return renderItemList(items, m.skillCursor, width, height)
}

func (m Model) runsListContent(width, height int) string {
	if len(m.runs) == 0 {
		return renderEmptyState("No prepared runs found", "Use Benchmark Lab or 'apex benchmark prepare' to create a run.", width, height)
	}
	header := mutedStyle.Render(ansi.Truncate(fmt.Sprintf("Sort: %s · Filter: %s", resultsSortLabel(m.runSort), resultsFilterLabel(m.runFilter)), width, "…"))
	visible := m.visibleRuns()
	if len(visible) == 0 {
		empty := renderEmptyState("No runs match this filter", fmt.Sprintf("Filter: %s · press f to change the filter.", resultsFilterLabel(m.runFilter)), width, maxInt(1, height-1))
		return header + "\n" + empty
	}
	items := make([]listItem, 0, len(visible))
	for _, run := range visible {
		status := run.Status
		if run.HasEvaluation {
			status = run.EvaluationStatus
		}
		description := fmt.Sprintf("%s/%s", run.SuiteID, run.TaskID)
		if run.ReadError != "" {
			description = "unreadable: " + run.ReadError
			status = "unreadable"
		} else if run.HasEvaluation {
			description += fmt.Sprintf(" · score %.2f%%", run.EvaluationScore)
		} else {
			description += " · no evaluation"
		}
		if run.SkillID != "" {
			description += " · skill " + run.SkillID
		}
		if run.AgentStatus != "" {
			description += " · agent " + run.AgentStatus
		}
		items = append(items, listItem{Title: run.ID, Description: description, Status: status})
	}
	list := renderItemList(items, m.runCursor, width, maxInt(1, height-1))
	return header + "\n" + list
}

func (m Model) comparisonsListContent(width, height int) string {
	if len(m.comparisons) == 0 {
		return renderEmptyState("No comparisons found", "Use A/B Experiments with two evaluated runs to create one.", width, height)
	}
	items := make([]listItem, 0, len(m.comparisons))
	for _, comparison := range m.comparisons {
		validity := "invalid"
		if comparison.Valid {
			validity = "valid"
		}
		description := fmt.Sprintf("%s/%s", comparison.BenchmarkID, comparison.TaskID)
		if comparison.SkillID != "" {
			description += " · skill " + comparison.SkillID
		}
		items = append(items, listItem{Title: comparison.ComparisonID, Description: description, Status: validity})
	}
	return renderItemList(items, m.comparisonCursor, width, height)
}

func (m Model) reportsListContent(width, height int) string {
	if len(m.reports) == 0 {
		return renderEmptyState("No reports available yet", "Evaluation reports appear after a run is evaluated.\nComparison reports appear after an A/B experiment is created.", width, height)
	}
	items := make([]listItem, 0, len(m.reports))
	for _, report := range m.reports {
		badge := "EVAL"
		if report.Kind == "comparison" {
			badge = "CMP"
		}
		items = append(items, listItem{
			Badge:       badge,
			Title:       report.Title,
			Description: report.Subtitle,
			Status:      report.Status,
		})
	}
	return renderItemList(items, m.reportCursor, width, height)
}

func resultsSortLabel(value resultsSort) string {
	switch value {
	case runSortScore:
		return "Score"
	case runSortStatus:
		return "Status"
	default:
		return "Recent"
	}
}

func resultsFilterLabel(value resultsFilter) string {
	switch value {
	case runFilterEvaluated:
		return "Evaluated"
	case runFilterUnevaluated:
		return "Unevaluated"
	default:
		return "All"
	}
}

type listItem struct {
	Badge       string
	Title       string
	Description string
	Status      string
}

func renderItemList(items []listItem, cursor, width, height int) string {
	if len(items) == 0 || height < 1 {
		return ""
	}
	maxRows := height
	scrollIndicators := len(items) > height && height >= 3
	if scrollIndicators {
		maxRows = height - 2
	}
	start, end := visibleWindow(len(items), cursor, maxRows)
	lines := make([]string, 0, height)
	if scrollIndicators && start > 0 {
		lines = append(lines, mutedStyle.Render(ansi.Truncate(fmt.Sprintf("  ▲ %d more above", start), width, "…")))
	} else if scrollIndicators {
		lines = append(lines, "")
	}
	for i := start; i < end; i++ {
		lines = append(lines, renderListItem(items[i], i == cursor, width))
	}
	if scrollIndicators && end < len(items) {
		lines = append(lines, mutedStyle.Render(ansi.Truncate(fmt.Sprintf("  ▼ %d more below", len(items)-end), width, "…")))
	} else if scrollIndicators {
		lines = append(lines, "")
	}
	return clipBlock(strings.Join(lines, "\n"), width, height)
}

func renderListItem(item listItem, selected bool, width int) string {
	if width < 1 {
		width = 1
	}
	markerView := "  "
	if selected {
		markerView = selectedStyle.Render("▌") + " "
	}
	available := width - 2

	statusView := ""
	statusW := 0
	if item.Status != "" {
		view := statusBadge(item.Status)
		w := ansi.StringWidth(view)
		if w+2 <= available-4 {
			statusView = view
			statusW = w
			available -= w + 2
		}
	}

	badgeView := ""
	if item.Badge != "" {
		plain := item.Badge + " "
		bw := ansi.StringWidth(plain)
		if available >= bw+8 {
			badgeView = mutedStyle.Render(plain)
			available -= bw
		}
	}

	titleMax := available
	showDescription := false
	if item.Description != "" && available >= 22 {
		titleWidth := ansi.StringWidth(item.Title)
		if available-titleWidth-2 >= 12 {
			titleMax = titleWidth
			showDescription = true
		} else if titleWidth <= available {
			// Keep long identifiers readable; drop the secondary description instead.
			titleMax = titleWidth
		} else {
			titleMax = maxInt(12, available*60/100)
			showDescription = true
		}
	}
	titleMax = clampInt(titleMax, 1, maxInt(1, available))
	titlePlain := ansi.Truncate(item.Title, maxInt(1, titleMax), "…")
	var titleView string
	if selected {
		titleView = selectedStyle.Render(titlePlain)
	} else {
		titleView = boldStyle.Render(titlePlain)
	}
	line := markerView + badgeView + titleView
	usedW := 2 + ansi.StringWidth(badgeView) + ansi.StringWidth(titleView)
	if showDescription {
		remaining := width - usedW - statusW
		if statusW > 0 {
			remaining -= 2
		}
		if remaining >= 5 {
			descPlain := ansi.Truncate(item.Description, remaining-2, "…")
			if descPlain != "" {
				line += "  " + mutedStyle.Render(descPlain)
				usedW += 2 + ansi.StringWidth(descPlain)
			}
		}
	}
	if statusView != "" {
		gap := width - usedW - statusW
		if gap < 1 {
			gap = 1
		}
		line += strings.Repeat(" ", gap) + statusView
	}
	return ansi.Truncate(line, width, "…")
}

func visibleWindow(count, cursor, maxRows int) (start, end int) {
	if maxRows < 1 {
		maxRows = 1
	}
	if count <= maxRows {
		return 0, count
	}
	cursor = clampInt(cursor, 0, count-1)
	start = cursor - maxRows/2
	if start < 0 {
		start = 0
	}
	if start+maxRows > count {
		start = count - maxRows
	}
	return start, start + maxRows
}

func renderEmptyState(title, body string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	wrapW := maxInt(1, minInt(width, 82))
	lines := []string{headingStyle.Render("○  " + ansi.Truncate(title, maxInt(1, wrapW-3), "…"))}
	if body != "" {
		lines = append(lines, "")
		for _, paragraph := range strings.Split(body, "\n") {
			if strings.TrimSpace(paragraph) == "" {
				lines = append(lines, "")
				continue
			}
			for _, line := range strings.Split(ansi.Wrap(paragraph, wrapW, " "), "\n") {
				lines = append(lines, mutedStyle.Render(ansi.Truncate(line, wrapW, "…")))
			}
		}
	}
	return clipBlock(strings.Join(lines, "\n"), width, height)
}

// renderPanel is a borderless surface with a typographic heading and a short
// rule. Side-by-side surfaces are separated by a single quiet divider instead
// of nested boxes, preserving useful width for real data.
func renderPanel(title, content string, width, height int, focused bool) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	if height == 1 {
		return ansi.Truncate(panelTitle(title, focused), width, "…")
	}

	innerW := maxInt(1, width-4)
	ruleW := minInt(maxInt(3, ansi.StringWidth(title)), maxInt(3, width-4))
	header := ansi.Truncate(panelTitle(title, focused), width, "…")
	lines := []string{header, dividerStyle.Render(strings.Repeat("─", ruleW))}
	if height > 2 {
		rawLines := strings.Split(content, "\n")
		for i := 0; i < height-2; i++ {
			line := ""
			if i < len(rawLines) {
				line = rawLines[i]
			}
			line = ansi.Truncate(line, innerW, "…")
			lines = append(lines, "  "+padLine(line, innerW))
		}
	}
	return strings.Join(lines, "\n")
}

func panelTitle(title string, focused bool) string {
	if focused {
		return panelTitleFocusStyle.Render("› " + title)
	}
	return panelTitleStyle.Render("  " + title)
}

func wrapPlain(text string, width int) []string {
	if width < 1 {
		width = 1
	}
	if text == "" {
		return nil
	}
	wrapped := ansi.Wrap(text, width, " ")
	return strings.Split(wrapped, "\n")
}

func clipBlock(s string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	raw := strings.Split(s, "\n")
	out := make([]string, height)
	for i := 0; i < height; i++ {
		if i < len(raw) {
			out[i] = ansi.Truncate(raw[i], width, "…")
		}
	}
	return strings.Join(out, "\n")
}

func fitLinesHeight(s string, height int) string {
	if height < 1 {
		height = 1
	}
	lines := strings.Split(s, "\n")
	out := make([]string, height)
	for i := 0; i < height; i++ {
		if i < len(lines) {
			out[i] = lines[i]
		}
	}
	return strings.Join(out, "\n")
}

func fitScreen(s string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	lines := strings.Split(s, "\n")
	out := make([]string, height)
	for i := 0; i < height; i++ {
		line := ""
		if i < len(lines) {
			line = ansi.Truncate(lines[i], width, "…")
		}
		out[i] = padLine(line, width)
	}
	return strings.Join(out, "\n")
}

func padLine(s string, width int) string {
	w := ansi.StringWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func (m *Model) updateViewportSize() {
	m.refreshViewport()
}

func (m *Model) refreshViewport() {
	lay := m.layout()
	m.viewport.Width = maxInt(1, lay.detailWidth)
	m.viewport.Height = maxInt(1, lay.detailHeight)
	m.pathInput.Width = maxInt(8, minInt(lay.workspaceWidth, 80)-8)
	content := m.detailContentFor(lay.detailWidth)
	m.detailContent = content
	m.viewport.SetContent(content)
}

func (m Model) detailContentFor(width int) string {
	switch m.screen {
	case ScreenOverview:
		if m.overview != nil {
			return buildOverviewContent(m.overview, width, m.activityCursor, m.evaluationCursor, m.overviewFocusEval)
		}
	case ScreenBenchmarkLab:
		switch m.rbMode {
		case rbDetail:
			if m.suiteDetail != nil {
				return buildSuiteDetailContent(m.suiteDetail, m.taskCursor, width)
			}
		case rbPrepared:
			if m.prepared != nil {
				return buildPreparedContent(m.prepared, width)
			}
		}
	case ScreenABExperiments:
		if m.abMode == abResult && m.comparison != nil {
			return buildComparisonContent(m.comparison, width)
		}
	case ScreenSkillLibrary:
		if m.skillsMode == skillsDetail && m.skillDetail != nil {
			return buildSkillDetailContent(m.skillDetail, width)
		}
	case ScreenResultsAnalytics:
		switch m.resultsMode {
		case resultsRunDetail:
			if m.runDetail != nil {
				return buildRunDetailContent(m.runDetail, width)
			}
		case resultsComparisonDetail:
			if m.comparisonDetail != nil {
				return buildComparisonContent(m.comparisonDetail, width)
			}
		}
	case ScreenReports:
		if m.reportMode == reportsDetail {
			if m.reportKind == "comparison" && m.reportComparisonDetail != nil {
				return buildReportComparisonContent(m.reportComparisonDetail, width)
			}
			if m.reportRunDetail != nil {
				return buildReportRunContent(m.reportRunDetail, width)
			}
		}
	case ScreenSettingsAgents:
		if m.settings != nil {
			return buildSettingsContent(m.settings, width)
		}
	}
	return ""
}

func (m *Model) revealMarker(marker string) {
	lines := strings.Split(m.detailContent, "\n")
	index := -1
	for i, line := range lines {
		if strings.Contains(line, marker) {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	height := maxInt(1, m.viewport.Height)
	top := m.viewport.YOffset
	if index < top {
		m.viewport.SetYOffset(index)
	} else if index >= top+height {
		m.viewport.SetYOffset(index - height + 1)
	}
}
