package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const skillSafetyNote = "Note: this check covers format and structure only. A valid result does not show that a Skill is safe to run."

type contentBuilder struct {
	width int
	lines []string
}

func newContentBuilder(width int) *contentBuilder {
	return &contentBuilder{width: maxInt(4, width)}
}

func (b *contentBuilder) add(style lipgloss.Style, format string, args ...any) {
	raw := fmt.Sprintf(format, args...)
	for _, paragraph := range strings.Split(raw, "\n") {
		if strings.TrimSpace(paragraph) == "" {
			b.lines = append(b.lines, "")
			continue
		}
		wrapped := ansi.Wrap(paragraph, b.width, " ")
		for _, line := range strings.Split(wrapped, "\n") {
			b.lines = append(b.lines, style.Render(line))
		}
	}
}

func (b *contentBuilder) blank() {
	b.lines = append(b.lines, "")
}

func (b *contentBuilder) String() string {
	return strings.Join(b.lines, "\n")
}

func statusBadge(status string) string {
	if strings.TrimSpace(status) == "" {
		return ""
	}
	icon := "○"
	switch strings.ToLower(status) {
	case "valid", "passed", "completed", "agent completed", "ready":
		icon = "●"
	case "valid_with_warnings", "valid with warnings", "pending", "preparing", "evaluating", "skipped", "unavailable", "warning":
		icon = "◐"
	case "invalid", "failed", "error", "timed_out", "cancelled", "interrupted", "unreadable", "agent failed", "agent timed_out", "agent cancelled", "agent running":
		icon = "✕"
	}
	return statusStyle(status).Render(icon + " " + status)
}

func statusStyle(status string) lipgloss.Style {
	switch strings.ToLower(status) {
	case "valid", "valid_with_warnings":
		if strings.EqualFold(status, "valid_with_warnings") {
			return warnStyle
		}
		return okStyle
	case "invalid":
		return errStyle
	case "passed", "completed", "agent completed":
		return okStyle
	case "failed", "error", "timed_out", "cancelled", "interrupted", "unreadable", "agent failed", "agent timed_out", "agent cancelled", "agent running":
		return errStyle
	case "valid with warnings", "ready", "pending", "preparing", "evaluating", "skipped", "unavailable", "warning":
		return warnStyle
	default:
		return normalStyle
	}
}

func findingStyle(severity string) lipgloss.Style {
	switch strings.ToLower(severity) {
	case "error", "high", "critical":
		return errStyle
	case "warning", "medium":
		return warnStyle
	case "low", "info":
		return mutedStyle
	default:
		return normalStyle
	}
}

func buildOverviewContent(overview *OverviewView, width, activityCursor, evaluationCursor int, focusEvaluations bool) string {
	if overview == nil {
		return ""
	}
	b := newContentBuilder(width)
	if overview.ConfigExists {
		b.add(okStyle, "●  Project configured")
	} else {
		b.add(warnStyle, "○  Project not initialized · defaults are in use · inspect Agents & Settings")
	}
	b.blank()
	b.add(mutedStyle, "RESEARCH SNAPSHOT")

	stats := []struct {
		label string
		value int
	}{
		{"Total runs", overview.TotalRuns},
		{"Evaluated runs", overview.EvaluatedRuns},
		{"Available suites", overview.Suites},
		{"Registered Skills", overview.Skills},
		{"Comparisons", overview.Comparisons},
		{"Valid comparisons", overview.ValidComparisons},
	}
	columns := 2
	if width >= 90 {
		columns = 3
	}
	b.lines = append(b.lines, metricGrid(stats, width, columns)...)
	if overview.UnreadableRuns > 0 {
		b.add(warnStyle, "!  Unreadable run entries: %d · evaluation status unavailable", overview.UnreadableRuns)
	}
	for _, note := range overview.Notes {
		b.add(mutedStyle, "   %s", note)
	}
	b.blank()
	b.lines = append(b.lines, strings.Split(buildActivitySection(overview.RecentActivity, width, activityCursor, !focusEvaluations), "\n")...)
	b.blank()
	b.lines = append(b.lines, strings.Split(buildEvaluationSection(overview.LatestEvaluations, width, evaluationCursor, focusEvaluations), "\n")...)
	if overview.ConfigExists {
		b.blank()
		b.add(mutedStyle, "Snapshot from persisted project artifacts · no runs, evaluations, or comparisons are inferred.")
	}
	return b.String()
}

func metricGrid(stats []struct {
	label string
	value int
}, width, columns int) []string {
	if columns < 1 {
		columns = 1
	}
	cellWidth := maxInt(1, (width-(columns-1)*3)/columns)
	lines := make([]string, 0, (len(stats)+columns-1)/columns)
	for row := 0; row < len(stats); row += columns {
		var line strings.Builder
		for col := 0; col < columns; col++ {
			idx := row + col
			if idx >= len(stats) {
				break
			}
			stat := stats[idx]
			cell := mutedStyle.Render(stat.label+": ") + statValueStyle.Render(fmt.Sprintf("%d", stat.value))
			line.WriteString(ansi.Truncate(cell, cellWidth, "…"))
			if col < columns-1 && idx+1 < len(stats) {
				padding := maxInt(3, cellWidth-ansi.StringWidth(cell)+3)
				line.WriteString(strings.Repeat(" ", padding))
			}
		}
		lines = append(lines, line.String())
	}
	return lines
}

func buildActivitySection(items []ActivityItem, width, cursor int, focused bool) string {
	b := newContentBuilder(width)
	headerText := "Recent activity"
	if focused {
		headerText = "▸ " + headerText
	}
	header := headingStyle.Render(headerText)
	hint := mutedStyle.Render("↑↓ select · enter inspect")
	if width >= 36 {
		header += strings.Repeat(" ", maxInt(1, width-ansi.StringWidth(header)-ansi.StringWidth(hint))) + hint
	}
	b.lines = append(b.lines, ansi.Truncate(header, width, "…"))
	if len(items) == 0 {
		b.add(mutedStyle, "No runs or comparisons recorded yet.")
		return b.String()
	}
	if cursor < 0 || cursor >= len(items) {
		cursor = 0
	}
	withID := width >= 92
	columns := activityColumnWidths(width, withID)
	b.lines = append(b.lines, renderActivityTableHeader(columns, withID))
	for i, item := range items {
		selected := i == cursor && focused
		row := renderActivityRow(item, columns, withID, selected)
		if selected {
			row = selectedRowStyle.Render(row)
		}
		b.lines = append(b.lines, row)
	}
	return b.String()
}

type activityColumns struct {
	kind, id, task, suite, status, timestamp int
}

func activityColumnWidths(width int, withID bool) activityColumns {
	c := activityColumns{kind: 4, task: 18, suite: 14, status: 10, timestamp: 12}
	if width < 72 {
		c.task, c.suite, c.status, c.timestamp = 15, 11, 8, 11
	}
	if width < 56 {
		c.kind, c.task, c.suite, c.status, c.timestamp = 4, 12, 9, 8, 9
	}
	if withID {
		c.id = 16
		if width >= 112 {
			c.id = 20
		}
	}
	gaps := 4 + boolInt(withID) // one-cell gutter between each visible column
	used := c.kind + c.id + c.task + c.suite + c.status + c.timestamp + gaps
	for used > width && c.task > 9 {
		c.task--
		used--
	}
	for used > width && c.id > 9 {
		c.id--
		used--
	}
	return c
}

func renderActivityTableHeader(c activityColumns, withID bool) string {
	parts := []string{
		mutedStyle.Render(fixedColumn("TYPE", c.kind)),
	}
	if withID {
		parts = append(parts, mutedStyle.Render(fixedColumn("RUN ID", c.id)))
	}
	parts = append(parts,
		mutedStyle.Render(fixedColumn("TASK", c.task)),
		mutedStyle.Render(fixedColumn("SUITE", c.suite)),
		mutedStyle.Render(fixedColumn("STATUS", c.status)),
		mutedStyle.Render(fixedColumn("UPDATED", c.timestamp)),
	)
	return strings.Join(parts, " ")
}

func renderActivityRow(item ActivityItem, c activityColumns, withID, selected bool) string {
	kind := "RUN"
	if item.Kind == "comparison" {
		kind = "CMP"
	}
	if selected {
		kind = "›" + kind[:c.kind-1]
	}
	task := item.TaskID
	if task == "" {
		task = item.Detail
	}
	suite := item.SuiteID
	if suite == "" {
		suite = "—"
	}
	status := item.Status
	if status == "" {
		status = "unavailable"
	}
	stamp := shortTimestamp(item.Timestamp)
	if c.timestamp < 12 {
		stamp = compactTimestamp(stamp, c.timestamp)
	}
	if stamp == "" {
		stamp = "—"
	}
	fields := []string{statusStyle(status).Render(fixedColumn(kind, c.kind))}
	if withID {
		fields = append(fields, boldStyle.Render(fixedColumn(middleTruncate(item.ID, c.id), c.id)))
	}
	fields = append(fields,
		fixedColumn(task, c.task),
		fixedColumn(suite, c.suite),
		statusStyle(status).Render(fixedColumn(status, c.status)),
		mutedStyle.Render(fixedColumn(stamp, c.timestamp)),
	)
	return strings.Join(fields, " ")
}

func fixedColumn(value string, width int) string {
	if width <= 0 {
		return ""
	}
	value = ansi.Truncate(value, width, "…")
	return padLine(value, width)
}

func middleTruncate(value string, width int) string {
	if width <= 0 || ansi.StringWidth(value) <= width {
		return value
	}
	if width < 5 {
		return ansi.Truncate(value, width, "…")
	}
	left := (width - 1) / 2
	right := width - left - 1
	return ansi.Truncate(value, left, "") + "…" + ansi.Truncate(value[len(value)-right:], right, "")
}

func buildEvaluationSection(items []EvaluationOutcome, width, cursor int, focused bool) string {
	b := newContentBuilder(width)
	headerText := "Latest evaluations"
	if focused {
		headerText = "▸ " + headerText
	}
	header := headingStyle.Render(headerText)
	hint := mutedStyle.Render("tab: evaluation rows")
	if width >= 36 {
		header += strings.Repeat(" ", maxInt(1, width-ansi.StringWidth(header)-ansi.StringWidth(hint))) + hint
	}
	b.lines = append(b.lines, ansi.Truncate(header, width, "…"))
	if len(items) == 0 {
		b.add(mutedStyle, "No evaluated runs yet.")
		b.add(mutedStyle, "After a run is ready, evaluate its directory with:")
		b.add(accentStyle, "apex benchmark evaluate RUN_DIRECTORY")
		return b.String()
	}
	if cursor < 0 || cursor >= len(items) {
		cursor = 0
	}
	barWidth := minInt(12, maxInt(4, width/18))
	for i, outcome := range items {
		bar := scoreBar(outcome.Score, barWidth)
		idWidth := minInt(25, maxInt(10, width/4))
		marker := "  "
		if i == cursor && focused {
			marker = "▶ "
		}
		line := fmt.Sprintf("%s%s  %6.2f%%  %-10s  %s", marker, bar, outcome.Score, outcome.Status, middleTruncate(outcome.RunID, idWidth))
		if i == cursor && focused {
			line = selectedRowStyle.Render(line)
		}
		b.lines = append(b.lines, ansi.Truncate(line, width, "…"))
		meta := outcome.SuiteID + "/" + outcome.TaskID
		if outcome.SkillID != "" {
			meta += " · Skill " + outcome.SkillID
		}
		if outcome.Model != "" {
			meta += " · " + outcome.Model
		}
		if outcome.Timestamp != "" {
			meta += " · " + shortTimestamp(outcome.Timestamp)
		}
		b.add(mutedStyle, "   %s", meta)
	}
	return b.String()
}

func scoreBar(score float64, width int) string {
	if width < 1 {
		return ""
	}
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	filled := int(score*float64(width)/100 + 0.5)
	return okStyle.Render(strings.Repeat("━", filled)) + mutedStyle.Render(strings.Repeat("─", width-filled))
}

func compactTimestamp(value string, width int) string {
	if width < 1 || value == "" {
		return value
	}
	if width >= 11 {
		return strings.Replace(value, " ", "", 1)
	}
	if width >= 8 && len(value) >= 8 {
		return value[len(value)-8:]
	}
	return ansi.Truncate(value, width, "…")
}

func shortTimestamp(value string) string {
	if value == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Format("Jan 02 15:04")
		}
	}
	return value
}

func joinContentColumns(left, right string, leftWidth, rightWidth int) []string {
	leftLines := strings.Split(left, "\n")
	rightLines := strings.Split(right, "\n")
	height := maxInt(len(leftLines), len(rightLines))
	lines := make([]string, height)
	for i := 0; i < height; i++ {
		l, r := "", ""
		if i < len(leftLines) {
			l = ansi.Truncate(leftLines[i], leftWidth, "…")
		}
		if i < len(rightLines) {
			r = ansi.Truncate(rightLines[i], rightWidth, "…")
		}
		lines[i] = padLine(l, leftWidth) + " " + dividerStyle.Render("│") + " " + padLine(r, rightWidth)
	}
	return lines
}

func buildSuitePreview(detail *SuiteDetail, loading bool, previewErr error, selectedPath string, width int) string {
	b := newContentBuilder(width)
	if loading {
		b.add(mutedStyle, "◌  Inspecting selected suite metadata…")
		b.add(mutedStyle, "%s", selectedPath)
		return b.String()
	}
	if previewErr != nil {
		b.add(errStyle, "Preview unavailable: %s", previewErr)
		b.add(mutedStyle, "Press Enter to retry full inspection.")
		return b.String()
	}
	if detail == nil {
		b.add(mutedStyle, "Choose a suite to inspect its metadata and task inventory.")
		return b.String()
	}
	if detail.Name != "" {
		b.add(boldStyle, "%s", detail.Name)
	}
	b.add(mutedStyle, "Path: %s", detail.Path)
	b.add(statusStyle(detail.Status), "Validation: %s · %d errors · %d warnings", detail.Status, detail.ErrorCount, detail.WarningCount)
	if detail.Description != "" && width >= 76 {
		b.add(normalStyle, "%s", detail.Description)
	}
	b.blank()
	b.add(headingStyle, "Tasks · %d", len(detail.Tasks))
	if len(detail.Tasks) == 0 {
		b.add(mutedStyle, "No tasks reported by this suite.")
	} else {
		for i, task := range detail.Tasks {
			name := task.Name
			if name == "" {
				name = task.ID
			}
			kind := "checks"
			if task.HasAgent {
				kind = "agent task"
			}
			row := fmt.Sprintf("%s  %s · %d %s", task.ID, name, task.CheckCount, kind)
			b.lines = append(b.lines, normalStyle.Render(ansi.Truncate(row, width, "…")))
			if i >= 5 && len(detail.Tasks) > i+1 {
				b.add(mutedStyle, "… %d more tasks · Enter to inspect all", len(detail.Tasks)-i-1)
				break
			}
		}
	}
	if len(detail.Findings) > 0 {
		b.blank()
		b.add(warnStyle, "Validation findings · %d", len(detail.Findings))
		for _, finding := range detail.Findings[:minInt(len(detail.Findings), 3)] {
			b.add(findingStyle(finding.Severity), "%-7s %s", strings.ToUpper(finding.Severity), finding.Code)
		}
	}
	return b.String()
}

func buildABSetupPreview(m Model, width int) string {
	b := newContentBuilder(width)
	if m.abMode == abPickBaseline {
		b.add(accentStyle, "Step 1 of 2 — choose the baseline run")
	} else {
		b.add(accentStyle, "Step 2 of 2 — choose the Skill-enabled run")
	}
	b.blank()
	if m.abBaseline >= 0 && m.abBaseline < len(m.evaluatedRuns) {
		base := m.evaluatedRuns[m.abBaseline]
		b.add(headingStyle, "Baseline")
		b.add(normalStyle, "Run: %s", base.ID)
		b.add(mutedStyle, "%s/%s · score %.2f%% · %s", base.SuiteID, base.TaskID, base.Score, base.Status)
	} else {
		b.add(mutedStyle, "Baseline: not selected yet")
	}
	b.blank()
	if m.abCursor >= 0 && m.abCursor < len(m.evaluatedRuns) && m.abMode == abPickCandidate {
		cand := m.evaluatedRuns[m.abCursor]
		b.add(headingStyle, "Candidate")
		b.add(normalStyle, "Run: %s", cand.ID)
		b.add(mutedStyle, "%s/%s · score %.2f%% · %s", cand.SuiteID, cand.TaskID, cand.Score, cand.Status)
		if cand.SkillID != "" {
			b.add(mutedStyle, "Skill: %s", cand.SkillID)
		}
	} else {
		b.add(mutedStyle, "Candidate: choose an evaluated run from the list")
	}
	b.blank()
	b.add(headingStyle, "How it works")
	b.add(mutedStyle, "Only runs with verified evaluation artifacts are listed.")
	b.add(mutedStyle, "The comparison is computed from those persisted evaluations and stored as a comparison artifact. No benchmark or agent is executed.")
	if m.abMode == abPickCandidate {
		b.blank()
		b.add(mutedStyle, "Press Enter to compare the candidate against the baseline. Esc returns to baseline selection.")
	}
	return b.String()
}

func buildSkillPreview(skill SkillSummary, width int) string {
	b := newContentBuilder(width)
	if skill.Name != "" {
		b.add(normalStyle, "Name: %s", skill.Name)
	}
	b.add(normalStyle, "Path: %s", skill.Path)
	b.add(statusStyle(skill.Status), "Validation status: %s", skill.Status)
	if skill.Description != "" {
		b.add(normalStyle, "Description: %s", skill.Description)
	} else {
		b.add(mutedStyle, "Description: not reported in SKILL.md")
	}
	if skill.AllowedTools != "" {
		b.add(mutedStyle, "Allowed tools: %s", skill.AllowedTools)
	}
	if skill.Files > 0 {
		b.add(mutedStyle, "Files: %d", skill.Files)
	}
	b.blank()
	b.add(mutedStyle, "Press Enter to inspect full metadata, findings, and content hash.")
	b.add(mutedStyle, skillSafetyNote)
	return b.String()
}

func buildRunPreview(run RunSummary, width int) string {
	b := newContentBuilder(width)
	b.add(normalStyle, "Run ID: %s", run.ID)
	if run.ReadError != "" {
		b.add(errStyle, "Read error: %s", run.ReadError)
		return b.String()
	}
	suite := run.SuiteID
	if run.SuiteVersion != "" {
		suite += " (" + run.SuiteVersion + ")"
	}
	b.add(normalStyle, "Suite: %s", suite)
	b.add(normalStyle, "Task: %s", run.TaskID)
	b.add(statusStyle(run.Status), "Run status: %s", run.Status)
	if run.HasEvaluation {
		b.add(statusStyle(run.EvaluationStatus), "Evaluation: %s · score %.2f%%", run.EvaluationStatus, run.EvaluationScore)
	} else {
		b.add(mutedStyle, "Evaluation: no evaluation artifact")
	}
	if run.AgentTask {
		b.add(mutedStyle, "Agent task: yes")
	}
	if run.AgentStatus != "" {
		b.add(mutedStyle, "Agent status: %s", run.AgentStatus)
	}
	if run.SkillID != "" {
		b.add(mutedStyle, "Skill: %s", run.SkillID)
	}
	if run.AgentID != "" {
		b.add(mutedStyle, "Agent: %s", run.AgentID)
	}
	if run.Model != "" {
		b.add(mutedStyle, "Model: %s", run.Model)
	}
	b.add(mutedStyle, "Created: %s", run.CreatedAt)
	b.add(mutedStyle, "Updated: %s", run.UpdatedAt)
	b.blank()
	b.add(mutedStyle, "Press Enter to load checks, findings, workspace, and report details.")
	return b.String()
}

func buildComparisonPreview(comparison ComparisonSummary, width int) string {
	b := newContentBuilder(width)
	b.add(mutedStyle, "Comparison ID:")
	b.add(normalStyle, "%s", comparison.ComparisonID)
	b.add(normalStyle, "Benchmark: %s", comparison.BenchmarkID)
	b.add(normalStyle, "Task: %s", comparison.TaskID)
	if comparison.SkillID != "" {
		b.add(normalStyle, "Skill: %s", comparison.SkillID)
	}
	if comparison.Valid {
		b.add(okStyle, "Validity: valid")
	} else {
		b.add(errStyle, "Validity: invalid")
	}
	b.add(mutedStyle, "Compared at: %s", comparison.ComparedAt)
	b.blank()
	b.add(mutedStyle, "Press Enter to load metric differences, findings, and the markdown report.")
	return b.String()
}

func buildReportPreview(entry ReportSummary, width int) string {
	b := newContentBuilder(width)
	kind := "Evaluation report"
	if entry.Kind == "comparison" {
		kind = "Comparison report"
	}
	b.add(headingStyle, kind)
	b.add(normalStyle, "ID: %s", entry.Title)
	if entry.Subtitle != "" {
		b.add(mutedStyle, "%s", entry.Subtitle)
	}
	b.add(statusStyle(entry.Status), "Status: %s", entry.Status)
	if entry.CreatedAt != "" {
		b.add(mutedStyle, "Created at: %s", entry.CreatedAt)
	}
	b.blank()
	b.add(mutedStyle, "Press Enter to open the full persisted report and its evidence.")
	return b.String()
}

func buildReportRunContent(detail *RunDetail, width int) string {
	b := newContentBuilder(width)
	b.add(titleStyle, "Evaluation report")
	b.blank()
	b.lines = append(b.lines, strings.Split(buildRunDetailContent(detail, width), "\n")...)
	return b.String()
}

func buildReportComparisonContent(comparison *ComparisonView, width int) string {
	b := newContentBuilder(width)
	b.add(titleStyle, "Comparison report")
	b.blank()
	b.lines = append(b.lines, strings.Split(buildComparisonContent(comparison, width), "\n")...)
	return b.String()
}

func buildSuiteDetailContent(detail *SuiteDetail, taskCursor, width int) string {
	b := newContentBuilder(width)
	b.add(titleStyle, "Benchmark suite")
	b.add(normalStyle, "Path: %s", detail.Path)
	if detail.SuiteID != "" {
		b.add(normalStyle, "Suite ID: %s", detail.SuiteID)
	}
	if detail.Name != "" {
		b.add(normalStyle, "Name: %s", detail.Name)
	}
	if detail.Version != "" {
		b.add(normalStyle, "Version: %s", detail.Version)
	}
	if detail.Description != "" {
		b.add(mutedStyle, "Description: %s", detail.Description)
	}
	b.add(statusStyle(detail.Status), "Status: %s", detail.Status)
	b.add(mutedStyle, "Findings: %d error(s), %d warning(s)", detail.ErrorCount, detail.WarningCount)

	if len(detail.Findings) > 0 {
		b.blank()
		b.add(headingStyle, "Findings")
		for _, f := range detail.Findings {
			location := f.Location
			if location == "" {
				location = "-"
			}
			b.add(findingStyle(f.Severity), "%-7s %s  %s", strings.ToUpper(f.Severity), f.Code, location)
			b.add(normalStyle, "        %s", f.Message)
			if f.Remediation != "" {
				b.add(mutedStyle, "        fix: %s", f.Remediation)
			}
		}
	}

	b.blank()
	b.add(headingStyle, "Tasks (%d)", len(detail.Tasks))
	if len(detail.Tasks) == 0 {
		b.add(mutedStyle, "No tasks reported.")
	} else {
		for i, task := range detail.Tasks {
			marker := "  "
			style := normalStyle
			if i == taskCursor {
				marker = "▶ "
				style = selectedStyle
			}
			name := task.Name
			if name == "" {
				name = task.ID
			}
			b.add(style, "%s%s  %s", marker, task.ID, name)
			meta := make([]string, 0, 5)
			if task.Category != "" {
				meta = append(meta, task.Category)
			}
			if task.Difficulty != "" {
				meta = append(meta, task.Difficulty)
			}
			if task.CheckCount > 0 {
				meta = append(meta, fmt.Sprintf("%d check(s)", task.CheckCount))
			}
			if task.HasAgent {
				meta = append(meta, "agent task")
			}
			if task.TimeoutSeconds > 0 {
				meta = append(meta, fmt.Sprintf("timeout %ds", task.TimeoutSeconds))
			}
			if len(meta) > 0 {
				b.add(mutedStyle, "      %s", strings.Join(meta, " • "))
			}
		}
	}

	b.blank()
	b.add(mutedStyle, "Enter prepares the selected task by copying its fixture and creating a run. It does not execute any agent or benchmark command.")
	return b.String()
}

func buildPreparedContent(result *PrepareResult, width int) string {
	b := newContentBuilder(width)
	b.add(okStyle, "Run prepared")
	b.add(normalStyle, "Run ID: %s", result.RunID)
	b.add(normalStyle, "Run path: %s", result.RunPath)
	b.add(normalStyle, "Task: %s", result.TaskID)
	b.add(normalStyle, "Status: %s", result.Status)
	if result.AgentTask {
		b.add(normalStyle, "Task type: agent task")
	} else {
		b.add(normalStyle, "Task type: deterministic checks")
	}
	if len(result.NextSteps) > 0 {
		b.blank()
		b.add(headingStyle, "Next steps")
		for _, step := range result.NextSteps {
			b.add(normalStyle, "- %s", step)
		}
	}
	b.blank()
	b.add(mutedStyle, "Nothing was executed by the TUI. Agent execution and command checks still require explicit CLI flags.")
	return b.String()
}

func buildRunDetailContent(detail *RunDetail, width int) string {
	b := newContentBuilder(width)
	s := detail.Summary
	b.add(titleStyle, "Run details")
	b.add(normalStyle, "Run ID: %s", s.ID)
	if s.SuiteID != "" {
		version := ""
		if s.SuiteVersion != "" {
			version = " (" + s.SuiteVersion + ")"
		}
		b.add(normalStyle, "Suite: %s%s", s.SuiteID, version)
	}
	b.add(normalStyle, "Task: %s", s.TaskID)
	b.add(statusStyle(s.Status), "Status: %s", s.Status)
	b.add(mutedStyle, "Created: %s", s.CreatedAt)
	b.add(mutedStyle, "Updated: %s", s.UpdatedAt)
	if detail.RunDir != "" {
		b.add(mutedStyle, "Run directory: %s", detail.RunDir)
	}
	if s.AgentTask {
		b.add(normalStyle, "Agent task: yes")
	} else {
		b.add(normalStyle, "Agent task: no")
	}
	if detail.AgentState != "" {
		b.add(normalStyle, "Agent state: %s", detail.AgentState)
	}
	if detail.WorkspaceFiles > 0 || detail.WorkspaceBytes > 0 {
		b.add(mutedStyle, "Workspace: %d file(s), %d byte(s)", detail.WorkspaceFiles, detail.WorkspaceBytes)
	}
	for _, note := range detail.Notes {
		b.add(mutedStyle, "%s", note)
	}

	b.blank()
	b.add(headingStyle, "Evaluation")
	if detail.Evaluation == nil {
		b.add(mutedStyle, "No evaluation artifact found for this run.")
		if s.AgentTask {
			b.add(mutedStyle, "Agent tasks require 'apex benchmark agent-run ... --allow-agent-execution' before evaluation.")
		}
		b.add(mutedStyle, "After completing any required steps, evaluate the run directory with: apex benchmark evaluate RUN_DIRECTORY")
		return b.String()
	}

	e := detail.Evaluation
	b.add(statusStyle(e.Status), "Status: %s", e.Status)
	b.add(normalStyle, "Score: %.2f%% (maximum weight %.0f)", e.Score, e.MaximumScore)
	b.add(okStyle, "%s", scoreBar(e.Score, minInt(24, maxInt(8, width/5))))
	if e.EvaluationID != "" {
		b.add(mutedStyle, "Evaluation ID: %s", e.EvaluationID)
	}
	if e.BenchmarkID != "" {
		b.add(mutedStyle, "Benchmark: %s", e.BenchmarkID)
	}
	if e.AgentID != "" {
		agent := e.AgentID
		if e.AgentVersion != "" {
			agent += " (" + e.AgentVersion + ")"
		}
		b.add(mutedStyle, "Agent: %s", agent)
	}
	if e.Model != "" {
		b.add(mutedStyle, "Model: %s", e.Model)
	}
	b.add(mutedStyle, "Task checks: %d passed, %d failed, %d skipped, %d unavailable, %d error(s)",
		e.Passed, e.Failed, e.Skipped, e.Unavailable, e.Errors)

	if len(detail.Checks) > 0 {
		b.blank()
		b.add(headingStyle, "Checks")
		for _, check := range detail.Checks {
			label := check.ID
			if label == "" {
				label = check.Type
			}
			b.add(statusStyle(check.Status), "%-9s %s  weight=%d", check.Status, label, check.Weight)
			if check.Type != "" {
				b.add(mutedStyle, "          type=%s", check.Type)
			}
			if check.Explanation != "" {
				b.add(normalStyle, "          %s", check.Explanation)
			}
			if check.Error != "" {
				b.add(errStyle, "          error: %s", check.Error)
			}
		}
	}

	if len(detail.Findings) > 0 {
		b.blank()
		b.add(headingStyle, "Evaluation findings")
		for _, f := range detail.Findings {
			b.add(findingStyle(f.Severity), "%-7s %s", strings.ToUpper(f.Severity), f.Code)
			b.add(normalStyle, "        %s", f.Message)
		}
	}

	if e.ReportMarkdown != "" {
		b.blank()
		b.add(headingStyle, "Markdown report")
		b.add(normalStyle, "%s", e.ReportMarkdown)
	}
	return b.String()
}

func buildComparisonContent(comparison *ComparisonView, width int) string {
	b := newContentBuilder(width)
	b.add(titleStyle, "Comparison")
	b.add(normalStyle, "Comparison ID: %s", comparison.ComparisonID)
	validText := fmt.Sprintf("Valid comparison: %t", comparison.Valid)
	if comparison.Valid {
		b.add(okStyle, "%s", validText)
	} else {
		b.add(errStyle, "%s", validText)
	}
	if comparison.BenchmarkID != "" {
		b.add(normalStyle, "Benchmark: %s", comparison.BenchmarkID)
	}
	if comparison.TaskID != "" {
		b.add(normalStyle, "Task: %s", comparison.TaskID)
	}
	if comparison.SkillID != "" {
		b.add(normalStyle, "Skill: %s", comparison.SkillID)
	}
	if comparison.AgentID != "" {
		b.add(mutedStyle, "Agent: %s", comparison.AgentID)
	}
	if comparison.Model != "" {
		b.add(mutedStyle, "Model: %s", comparison.Model)
	}
	if comparison.BaselineRunID != "" {
		b.add(mutedStyle, "Baseline run: %s", comparison.BaselineRunID)
	}
	if comparison.SkillRunID != "" {
		b.add(mutedStyle, "Skill-enabled run: %s", comparison.SkillRunID)
	}
	if comparison.ComparedAt != "" {
		b.add(mutedStyle, "Compared at: %s", comparison.ComparedAt)
	}
	b.add(mutedStyle, "Sample count: %d", comparison.SampleCount)

	b.blank()
	b.add(headingStyle, "Metric deltas")
	if len(comparison.Metrics) == 0 {
		b.add(mutedStyle, "No metrics were calculated.")
	} else {
		for _, metric := range comparison.Metrics {
			b.add(boldStyle, "%s", metric.Name)
			if !metric.Available {
				b.add(warnStyle, "Unavailable · comparison evidence is incomplete")
				continue
			}
			unit := ""
			if metric.Unit != "" {
				unit = " " + metric.Unit
			}
			b.add(mutedStyle, "Baseline  %s    Skill-enabled  %s",
				formatOptionalFloat(metric.Baseline, unit),
				formatOptionalFloat(metric.Skill, unit))
			b.add(accentStyle, "Δ  %s    Relative  %s",
				formatOptionalFloat(metric.Difference, unit),
				formatOptionalFloat(metric.Relative, "%"))
		}
	}

	if len(comparison.Findings) > 0 {
		b.blank()
		b.add(headingStyle, "Compatibility and missing-data findings")
		for _, f := range comparison.Findings {
			b.add(findingStyle(f.Severity), "%-7s %s", strings.ToUpper(f.Severity), f.Code)
			b.add(normalStyle, "        %s", f.Message)
		}
	}

	if !comparison.Valid {
		b.blank()
		b.add(warnStyle, "This comparison is not valid; the findings above explain why. No benchmark result was fabricated.")
	}
	if comparison.ReportMarkdown != "" {
		b.blank()
		b.add(headingStyle, "Markdown report")
		b.add(normalStyle, "%s", comparison.ReportMarkdown)
	}
	return b.String()
}

func buildSkillDetailContent(detail *SkillDetail, width int) string {
	b := newContentBuilder(width)
	b.add(titleStyle, "Skill details")
	b.add(normalStyle, "Path: %s", detail.Path)
	b.add(statusStyle(detail.Status), "Status: %s", detail.Status)
	b.add(mutedStyle, "Findings: %d error(s), %d warning(s)", detail.ErrorCount, detail.WarningCount)
	if detail.Name != "" {
		b.add(normalStyle, "Name: %s", detail.Name)
	}
	if detail.Description != "" {
		b.add(normalStyle, "Description: %s", detail.Description)
	}
	if detail.License != "" {
		b.add(normalStyle, "License: %s", detail.License)
	}
	if detail.Compatibility != "" {
		b.add(normalStyle, "Compatibility: %s", detail.Compatibility)
	}
	if detail.AllowedTools != "" {
		b.add(normalStyle, "Allowed tools: %s", detail.AllowedTools)
	}
	if detail.ContentHash != "" {
		b.add(mutedStyle, "Content hash (SHA-256): %s", detail.ContentHash)
	}
	if detail.BodyLines > 0 || detail.Files > 0 || detail.Symlinks > 0 {
		b.add(mutedStyle, "Body lines: %d • files: %d • symlinks: %d • total size: %d bytes",
			detail.BodyLines, detail.Files, detail.Symlinks, detail.TotalBytes)
	}
	if len(detail.Metadata) > 0 {
		b.blank()
		b.add(headingStyle, "Metadata")
		keys := make([]string, 0, len(detail.Metadata))
		for key := range detail.Metadata {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			b.add(normalStyle, "  %s: %s", key, detail.Metadata[key])
		}
	}
	if len(detail.UnknownFields) > 0 {
		b.blank()
		b.add(warnStyle, "Unknown fields: %s", strings.Join(detail.UnknownFields, ", "))
	}
	if len(detail.Findings) > 0 {
		b.blank()
		b.add(headingStyle, "Findings")
		for _, f := range detail.Findings {
			location := f.Location
			if location == "" {
				location = "-"
			}
			b.add(findingStyle(f.Severity), "%-7s %s  %s", strings.ToUpper(f.Severity), f.Code, location)
			b.add(normalStyle, "        %s", f.Message)
			if f.Remediation != "" {
				b.add(mutedStyle, "        fix: %s", f.Remediation)
			}
		}
	}
	b.blank()
	b.add(mutedStyle, "%s", skillSafetyNote)
	return b.String()
}

func buildSettingsContent(settings *SettingsView, width int) string {
	b := newContentBuilder(width)
	b.add(titleStyle, "Project settings and agents")
	b.add(normalStyle, "Project directory: %s", settings.ProjectDir)
	b.add(normalStyle, "Configuration: %s", settings.ConfigPath)
	if settings.ConfigExists {
		b.add(okStyle, "Configuration found")
	} else {
		b.add(warnStyle, "Configuration not found; defaults are in use")
		b.add(mutedStyle, "Press i to initialize the project with the existing 'apex init' behavior.")
	}
	if settings.DirExists != settings.ConfigExists {
		b.add(mutedStyle, "Project directory exists: %t", settings.DirExists)
	}

	b.blank()
	b.add(headingStyle, "Configuration (read-only)")
	b.add(normalStyle, "schema_version: %d", settings.SchemaVersion)
	b.add(normalStyle, "runner.timeout_seconds: %d", settings.TimeoutSeconds)
	b.add(normalStyle, "runner.max_output_bytes: %d", settings.MaxOutputBytes)
	b.add(normalStyle, "evaluator.python_enabled: %t", settings.PythonEnabled)
	b.add(normalStyle, "evaluator.python_command: %s", settings.PythonCommand)
	b.add(normalStyle, "evaluator.python_timeout_seconds: %d", settings.PythonTimeoutSeconds)

	b.blank()
	b.add(headingStyle, "Agent adapters (local detection)")
	if len(settings.Adapters) == 0 {
		b.add(mutedStyle, "No agent adapters reported.")
	}
	for _, adapter := range settings.Adapters {
		if adapter.Available {
			b.add(okStyle, "%s — detected locally", adapter.ID)
		} else {
			b.add(warnStyle, "%s — not available", adapter.ID)
		}
		if adapter.Description != "" {
			b.add(normalStyle, "  %s", adapter.Description)
		}
		if adapter.Binary != "" {
			b.add(mutedStyle, "  Binary: %s", adapter.Binary)
		}
		if adapter.Note != "" {
			b.add(mutedStyle, "  %s", adapter.Note)
		}
	}

	b.blank()
	b.add(headingStyle, "Execution permissions (not granted by detection)")
	b.add(mutedStyle, "Detected config and local binaries describe this machine; they do not grant permission to execute anything.")
	b.add(mutedStyle, "TUI actions stay read-only except 'i' (initialize project), preparing a run workspace, and creating a comparison from existing evaluations.")
	b.add(mutedStyle, "Command checks require the CLI flag --allow-commands.")
	b.add(mutedStyle, "Agent execution requires the CLI flag --allow-agent-execution.")
	b.add(mutedStyle, "The TUI never sets these flags and never runs benchmarks or agents.")
	b.add(mutedStyle, "Execution is not a sandbox: review the CLI documentation and permission model before enabling command or agent execution.")

	if len(settings.Notes) > 0 {
		b.blank()
		b.add(headingStyle, "Notes")
		for _, note := range settings.Notes {
			b.add(mutedStyle, "- %s", note)
		}
	}
	return b.String()
}

func formatOptionalFloat(value *float64, suffix string) string {
	if value == nil {
		return "unavailable"
	}
	return fmt.Sprintf("%.6g%s", *value, suffix)
}
