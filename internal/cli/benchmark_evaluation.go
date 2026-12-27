package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apex-skillbench/apex-skillbench/internal/agent"
	"github.com/apex-skillbench/apex-skillbench/internal/evaluation"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

func parseOneRunArgs(args []string) (path string, jsonOutput bool, help bool, err error) {
	if len(args) > 0 && args[0] == "inspect" {
		args = args[1:]
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			help = true
		case "inspect":
			return "", false, false, usagef("unexpected positional %q", args[i])
		default:
			if strings.HasPrefix(args[i], "-") {
				return "", false, false, usagef("unknown flag %q", args[i])
			}
			if path != "" {
				return "", false, false, usagef("expected exactly one run path")
			}
			path = args[i]
		}
	}
	return path, jsonOutput, help, nil
}

func resolveRunPath(workDir, path string) string {
	resolved := path
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(workDir, resolved)
	}
	if info, err := os.Stat(resolved); err == nil && !info.IsDir() && filepath.Base(resolved) == runner.RunFileName {
		resolved = filepath.Dir(resolved)
	}
	return resolved
}

func runBenchmarkEvaluation(env Env, args []string) error {
	path, jsonOutput, help, err := parseOneRunArgs(args)
	if err != nil {
		return err
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkEvaluationUsage)
		return nil
	}
	if path == "" {
		return usagef("missing run path\nUsage: %s", benchmarkEvaluationUsage)
	}
	runDir := resolveRunPath(env.WorkDir, path)
	r, err := evaluation.ReadEvaluationStrict(runDir)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return fmt.Errorf("evaluation not found for run %q; run apex benchmark evaluate first", runDir)
		}
		return err
	}
	if jsonOutput {
		return writeEvaluationJSON(env.Stdout, r)
	}
	if err := renderEvaluationHuman(env.Stdout, r); err != nil {
		return errorWrite(err)
	}
	return nil
}

func renderEvaluationHuman(w io.Writer, r *evaluation.Result) error {
	earned := r.Task.Score * r.Task.MaximumScore / 100
	coverage := evaluation.ComputeEvidenceCoverage(r)
	eligibility := evaluation.ComputeAnalysisEligibility(r)
	coverageText := "unavailable"
	if coverage.CoverageAvailable && coverage.CoveragePercent != nil {
		coverageText = fmt.Sprintf("%.2f%% (%d/%d)", *coverage.CoveragePercent, coverage.ObservedChecks, coverage.ExpectedChecks)
	}
	reasons := "none"
	if len(eligibility.Reasons) > 0 {
		reasons = strings.Join(eligibility.Reasons, ",")
	}
	_, err := io.WriteString(w, fmt.Sprintf("Evaluation: %s\nBenchmark: %s\nTask: %s\nRun: %s\nStatus: %s\nScore: %.2f%%\nEarned weight: %.2f\nMaximum weight: %.2f\nObserved coverage: %s\nObserved checks: %d/%d (passed=%d failed=%d errored=%d skipped=%d unavailable=%d)\nObserved weight: %d\nAnalysis eligible: %t\nEligibility reasons: %s\n",
		r.EvaluationID, r.BenchmarkID, r.TaskID, r.RunID, r.Status, r.Task.Score, earned, r.Task.MaximumScore,
		coverageText, coverage.ObservedChecks, coverage.ExpectedChecks, coverage.PassedChecks, coverage.FailedChecks,
		coverage.ErroredChecks, coverage.SkippedChecks, coverage.UnavailableChecks, coverage.ObservedWeight,
		eligibility.Eligible, reasons))
	return err
}

func runBenchmarkReportArtifact(env Env, args []string) error {
	path := ""
	jsonOutput := false
	markdown := false
	help := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--markdown":
			markdown = true
		case "--help", "-h":
			help = true
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown flag %q", arg)
			}
			if path != "" {
				return usagef("expected exactly one run path")
			}
			path = arg
		}
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkReportUsage)
		return nil
	}
	if path == "" {
		return usagef("missing run path\nUsage: %s", benchmarkReportUsage)
	}
	runDir := resolveRunPath(env.WorkDir, path)
	r, err := evaluation.ReadEvaluationStrict(runDir)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return fmt.Errorf("evaluation not found for run %q; run apex benchmark evaluate first", runDir)
		}
		return err
	}
	if jsonOutput || !markdown {
		if err := writeEvaluationJSON(env.Stdout, r); err != nil {
			return err
		}
		return nil
	}
	data, err := evaluation.RenderMarkdown(r)
	if err != nil {
		return err
	}
	if _, err := env.Stdout.Write(data); err != nil {
		return errorWrite(err)
	}
	return nil
}

func writeEvaluationJSON(w io.Writer, r *evaluation.Result) error {
	data, err := evaluation.MarshalJSON(r)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	if err != nil {
		return errorWrite(err)
	}
	return nil
}

func runBenchmarkCompare(env Env, args []string) error {
	baseline, skill, jsonOutput, help, err := parseCompareArgs(args)
	if err != nil {
		return err
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkCompareUsage)
		return nil
	}
	if baseline == "" || skill == "" {
		return usagef("baseline and Skill-enabled run paths are required\nUsage: %s", benchmarkCompareUsage)
	}
	baseDir := resolveRunPath(env.WorkDir, baseline)
	skillDir := resolveRunPath(env.WorkDir, skill)
	base, err := evaluation.ReadEvaluationStrict(baseDir)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return fmt.Errorf("baseline evaluation not found; run apex benchmark evaluate first")
		}
		return err
	}
	skillResult, err := evaluation.ReadEvaluationStrict(skillDir)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return fmt.Errorf("Skill-enabled evaluation not found; run apex benchmark evaluate first")
		}
		return err
	}
	comparison, err := evaluation.Compare(base, skillResult, time.Now())
	if err != nil {
		return err
	}
	apexDir := filepath.Join(env.WorkDir, ".apex")
	if err := evaluation.WriteComparisonAtomically(apexDir, comparison); err != nil {
		return err
	}
	if jsonOutput {
		data, err := evaluation.MarshalComparisonJSON(comparison)
		if err != nil {
			return err
		}
		if _, err := env.Stdout.Write(data); err != nil {
			return errorWrite(err)
		}
		return nil
	}
	data, err := evaluation.RenderComparisonMarkdown(comparison)
	if err != nil {
		return err
	}
	if _, err := env.Stdout.Write(data); err != nil {
		return errorWrite(err)
	}
	return nil
}

func parseCompareArgs(args []string) (baseline, skill string, jsonOutput, help bool, err error) {
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			help = true
		default:
			if strings.HasPrefix(arg, "-") {
				return "", "", false, false, usagef("unknown flag %q", arg)
			}
			if baseline == "" {
				baseline = arg
			} else if skill == "" {
				skill = arg
			} else {
				return "", "", false, false, usagef("expected exactly two run paths")
			}
		}
	}
	return baseline, skill, jsonOutput, help, nil
}

var runIDFilterPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var comparisonIDFilterPattern = regexp.MustCompile(`^comparison-[0-9a-f]{16}$`)

type inventoryFilters struct {
	jsonOutput bool
	help       bool
	id         string
	limit      int
	limitSet   bool
	sortBy     string
	order      string
	since      *time.Time
	until      *time.Time
}

func parseListArgs(args []string, usage, idKind string) (inventoryFilters, error) {
	filters := inventoryFilters{sortBy: "id", order: "asc"}
	sortBySet := false
	orderSet := false
	sinceSet := false
	untilSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--json":
			filters.jsonOutput = true
		case "--help", "-h":
			filters.help = true
		case "--limit":
			if filters.limitSet {
				return inventoryFilters{}, usagef("--limit may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --limit\nUsage: %s", usage)
			}
			i++
			limit, err := strconv.Atoi(args[i])
			if err != nil || limit < 0 {
				return inventoryFilters{}, usagef("invalid --limit %q: expected a non-negative integer", args[i])
			}
			filters.limit = limit
			filters.limitSet = true
		case "--id":
			if filters.id != "" {
				return inventoryFilters{}, usagef("--id may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --id\nUsage: %s", usage)
			}
			i++
			id := args[i]
			valid := false
			if idKind == "run" {
				valid = len(id) <= 96 && runIDFilterPattern.MatchString(id)
			} else {
				valid = comparisonIDFilterPattern.MatchString(id)
			}
			if !valid {
				return inventoryFilters{}, usagef("invalid --id %q", id)
			}
			filters.id = id
		case "--sort-by":
			if sortBySet {
				return inventoryFilters{}, usagef("--sort-by may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --sort-by\nUsage: %s", usage)
			}
			i++
			if args[i] != "id" && args[i] != "created_at" {
				return inventoryFilters{}, usagef("invalid --sort-by %q: expected id or created_at", args[i])
			}
			filters.sortBy = args[i]
			sortBySet = true
		case "--order":
			if orderSet {
				return inventoryFilters{}, usagef("--order may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --order\nUsage: %s", usage)
			}
			i++
			if args[i] != "asc" && args[i] != "desc" {
				return inventoryFilters{}, usagef("invalid --order %q: expected asc or desc", args[i])
			}
			filters.order = args[i]
			orderSet = true
		case "--since":
			if sinceSet {
				return inventoryFilters{}, usagef("--since may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --since\nUsage: %s", usage)
			}
			i++
			parsed, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return inventoryFilters{}, usagef("invalid --since %q: expected RFC3339 timestamp", args[i])
			}
			parsed = parsed.UTC()
			filters.since = &parsed
			sinceSet = true
		case "--until":
			if untilSet {
				return inventoryFilters{}, usagef("--until may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --until\nUsage: %s", usage)
			}
			i++
			parsed, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return inventoryFilters{}, usagef("invalid --until %q: expected RFC3339 timestamp", args[i])
			}
			parsed = parsed.UTC()
			filters.until = &parsed
			untilSet = true
		default:
			if strings.HasPrefix(arg, "-") {
				return inventoryFilters{}, usagef("unknown flag %q", arg)
			}
			return inventoryFilters{}, usagef("unexpected positional %q\nUsage: %s", arg, usage)
		}
	}
	if filters.since != nil && filters.until != nil && filters.since.After(*filters.until) {
		return inventoryFilters{}, usagef("--since value is later than --until")
	}
	return filters, nil
}

func applyInventoryLimit[T any](items []T, filters inventoryFilters) []T {
	if filters.limitSet && filters.limit < len(items) {
		return items[:filters.limit]
	}
	return items
}

func inventoryDateFilterActive(filters inventoryFilters) bool {
	return filters.since != nil || filters.until != nil
}

func timestampInInventoryWindow(timestamp time.Time, filters inventoryFilters) bool {
	timestamp = timestamp.UTC()
	if filters.since != nil && timestamp.Before(*filters.since) {
		return false
	}
	if filters.until != nil && timestamp.After(*filters.until) {
		return false
	}
	return true
}

func sortRunsForInventory(runs []runner.Run, filters inventoryFilters) {
	sort.Slice(runs, func(i, j int) bool {
		if filters.sortBy == "id" {
			if runs[i].ID == runs[j].ID {
				return false
			}
			if filters.order == "asc" {
				return runs[i].ID < runs[j].ID
			}
			return runs[i].ID > runs[j].ID
		}

		iTime, iValid := authoritativeRunCreatedAt(runs[i])
		jTime, jValid := authoritativeRunCreatedAt(runs[j])
		if iValid != jValid {
			if filters.order == "asc" {
				return iValid
			}
			return jValid
		}
		if iValid && !iTime.Equal(jTime) {
			if filters.order == "asc" {
				return iTime.Before(jTime)
			}
			return iTime.After(jTime)
		}
		if runs[i].ID == runs[j].ID {
			return false
		}
		if filters.order == "asc" {
			return runs[i].ID < runs[j].ID
		}
		return runs[i].ID > runs[j].ID
	})
}

func authoritativeRunCreatedAt(r runner.Run) (time.Time, bool) {
	if r.CreatedAt.IsZero() {
		return time.Time{}, false
	}
	return r.CreatedAt.UTC(), true
}

func sortComparisonsForInventory(comparisons []evaluation.ComparisonResult, filters inventoryFilters) {
	sort.Slice(comparisons, func(i, j int) bool {
		if filters.sortBy == "id" {
			if comparisons[i].ComparisonID == comparisons[j].ComparisonID {
				return false
			}
			if filters.order == "asc" {
				return comparisons[i].ComparisonID < comparisons[j].ComparisonID
			}
			return comparisons[i].ComparisonID > comparisons[j].ComparisonID
		}

		iTime, iValid := authoritativeComparisonCreatedAt(comparisons[i])
		jTime, jValid := authoritativeComparisonCreatedAt(comparisons[j])
		if iValid != jValid {
			if filters.order == "asc" {
				return iValid
			}
			return jValid
		}
		if iValid && !iTime.Equal(jTime) {
			if filters.order == "asc" {
				return iTime.Before(jTime)
			}
			return iTime.After(jTime)
		}
		if comparisons[i].ComparisonID == comparisons[j].ComparisonID {
			return false
		}
		if filters.order == "asc" {
			return comparisons[i].ComparisonID < comparisons[j].ComparisonID
		}
		return comparisons[i].ComparisonID > comparisons[j].ComparisonID
	})
}

func authoritativeComparisonCreatedAt(c evaluation.ComparisonResult) (time.Time, bool) {
	if c.ComparedAt.IsZero() {
		return time.Time{}, false
	}
	return c.ComparedAt.UTC(), true
}

func runBenchmarkRuns(env Env, args []string) error {
	filters, err := parseListArgs(args, benchmarkRunsUsage, "run")
	if err != nil {
		return err
	}
	if filters.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkRunsUsage)
		return nil
	}

	runsDir := filepath.Join(env.WorkDir, ".apex", "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			entries = nil
		} else {
			return err
		}
	}

	runs := make([]runner.Run, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsDir() {
			continue
		}
		runDir := filepath.Join(runsDir, entry.Name())
		r, err := runner.LoadRun(runDir)
		if err != nil {
			return fmt.Errorf("cannot read run %q: %w", entry.Name(), err)
		}
		if filters.id != "" && r.ID != filters.id {
			continue
		}
		if inventoryDateFilterActive(filters) {
			timestamp, valid := authoritativeRunCreatedAt(*r)
			if !valid {
				return fmt.Errorf("cannot apply time-window filter: run %q has no reliable created_at timestamp", r.ID)
			}
			if !timestampInInventoryWindow(timestamp, filters) {
				continue
			}
		}
		runs = append(runs, *r)
	}
	sortRunsForInventory(runs, filters)
	runs = applyInventoryLimit(runs, filters)

	if filters.jsonOutput {
		return writeJSON(env.Stdout, runs)
	}
	if len(runs) == 0 {
		if filters.id != "" || filters.limitSet || inventoryDateFilterActive(filters) {
			fmt.Fprintln(env.Stdout, "No runs matched")
		} else {
			fmt.Fprintln(env.Stdout, "No runs prepared")
		}
		return nil
	}
	for _, r := range runs {
		fmt.Fprintf(env.Stdout, "Run: %s\nSuite: %s\nTask: %s\nStatus: %s\nCreated: %s\nUpdated: %s\n\n",
			r.ID, r.Suite.ID, r.TaskID, r.Status,
			r.CreatedAt.Format(time.RFC3339Nano), r.UpdatedAt.Format(time.RFC3339Nano))
	}
	return nil
}

func runBenchmarkComparisons(env Env, args []string) error {
	filters, err := parseListArgs(args, benchmarkComparisonsUsage, "comparison")
	if err != nil {
		return err
	}
	if filters.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkComparisonsUsage)
		return nil
	}

	apexDir := filepath.Join(env.WorkDir, ".apex")
	comparisonsDir := filepath.Join(apexDir, evaluation.ComparisonsDirName)
	entries, err := os.ReadDir(comparisonsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			entries = nil
		} else {
			return err
		}
	}

	comparisons := make([]evaluation.ComparisonResult, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsDir() {
			continue
		}
		comparison, err := evaluation.ReadComparisonStrict(apexDir, entry.Name())
		if err != nil {
			return fmt.Errorf("cannot read comparison %q: %w", entry.Name(), err)
		}
		if filters.id != "" && comparison.ComparisonID != filters.id {
			continue
		}
		if inventoryDateFilterActive(filters) {
			timestamp, valid := authoritativeComparisonCreatedAt(*comparison)
			if !valid {
				return fmt.Errorf("cannot apply time-window filter: comparison %q has no reliable compared_at timestamp", comparison.ComparisonID)
			}
			if !timestampInInventoryWindow(timestamp, filters) {
				continue
			}
		}
		comparisons = append(comparisons, *comparison)
	}
	sortComparisonsForInventory(comparisons, filters)
	comparisons = applyInventoryLimit(comparisons, filters)

	if filters.jsonOutput {
		return writeJSON(env.Stdout, comparisons)
	}
	if len(comparisons) == 0 {
		if filters.id != "" || filters.limitSet || inventoryDateFilterActive(filters) {
			fmt.Fprintln(env.Stdout, "No comparisons matched")
		} else {
			fmt.Fprintln(env.Stdout, "No comparisons created")
		}
		return nil
	}
	for _, comparison := range comparisons {
		fmt.Fprintf(env.Stdout, "Comparison: %s\nBenchmark: %s\nTask: %s\nValid: %t\nSample count: %d\nCompared: %s\n\n",
			comparison.ComparisonID, comparison.BenchmarkID, comparison.TaskID,
			comparison.Valid, comparison.SampleCount, comparison.ComparedAt.Format(time.RFC3339Nano))
	}
	return nil
}

func parseSingleDetailArgs(args []string, usage, idKind string) (id string, jsonOutput, help bool, err error) {
	if len(args) > 0 && args[0] == "show" {
		args = args[1:]
	}
	for i, arg := range args {
		switch arg {
		case "show":
			return "", false, false, usagef("unexpected positional %q", arg)
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			help = true
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false, false, usagef("unknown flag %q", arg)
			}
			if id != "" {
				return "", false, false, usagef("expected exactly one %s ID", idKind)
			}
			id = arg
			_ = i
		}
	}
	return id, jsonOutput, help, nil
}

type runDetail struct {
	Run         *runner.Run         `json:"run"`
	Results     *runner.Results     `json:"results,omitempty"`
	Evaluation  *evaluation.Result  `json:"evaluation,omitempty"`
	AgentResult *agent.Result       `json:"agent_result,omitempty"`
	Trace       []runner.TraceEvent `json:"trace,omitempty"`
}

type runDiffIdentity struct {
	RunID        string  `json:"run_id"`
	SuiteID      string  `json:"suite_id"`
	TaskID       string  `json:"task_id"`
	CreatedAt    string  `json:"created_at"`
	Status       string  `json:"status"`
	EvaluationID *string `json:"evaluation_id"`
}

type runDiffMetricComparison struct {
	Compatibility      evaluationMetricCompatibility `json:"compatibility"`
	BaselineValue      *float64                      `json:"baseline_value"`
	CandidateValue     *float64                      `json:"candidate_value"`
	AbsoluteDifference *float64                      `json:"absolute_difference"`
}

type runDiffMetricPresence struct {
	Compatibility evaluationMetricCompatibility `json:"compatibility"`
	Value         *float64                      `json:"value"`
}

type runDiffResult struct {
	Baseline             runDiffIdentity              `json:"baseline"`
	Candidate            runDiffIdentity              `json:"candidate"`
	CompatibleMetrics    []runDiffMetricComparison    `json:"compatible_metrics"`
	BaselineOnlyMetrics  []runDiffMetricPresence      `json:"baseline_only_metrics"`
	CandidateOnlyMetrics []runDiffMetricPresence      `json:"candidate_only_metrics"`
	IncompatibleMetrics  []runDiffMetricCompatibility `json:"incompatible_metrics"`
}

type runDiffMetricCompatibility struct {
	Metric                 string                         `json:"metric"`
	BaselineCompatibility  *evaluationMetricCompatibility `json:"baseline,omitempty"`
	CandidateCompatibility *evaluationMetricCompatibility `json:"candidate,omitempty"`
}

type benchmarkSummary struct {
	TotalRuns                      int                            `json:"total_runs"`
	TotalComparisons               int                            `json:"total_comparisons"`
	RunStatusDistribution          map[string]int                 `json:"run_status_distribution"`
	EvaluationStatusDistribution   map[string]int                 `json:"evaluation_status_distribution"`
	ComparisonValidityDistribution map[string]int                 `json:"comparison_validity_distribution"`
	MetricGroups                   []evaluationMetricSummaryGroup `json:"metric_groups"`
	LatestRunID                    *string                        `json:"latest_run_id"`
	LatestComparisonID             *string                        `json:"latest_comparison_id"`
}

type evaluationSkillProvenance struct {
	ID          string `json:"id"`
	ContentHash string `json:"content_hash"`
}

type evaluationEnvironmentProvenance struct {
	Available          bool  `json:"available"`
	TimeoutSeconds     int   `json:"timeout_seconds,omitempty"`
	TaskTimeoutSeconds int   `json:"task_timeout_seconds,omitempty"`
	RunTimeoutSeconds  int   `json:"run_timeout_seconds,omitempty"`
	MaxOutputBytes     int64 `json:"max_output_bytes,omitempty"`
	ContinueOnFailure  bool  `json:"continue_on_failure,omitempty"`
}

// evaluationMetricProvenance records persisted execution configuration that
// affects metric comparability. Empty identity/version/model values mean the
// provenance is unknown and are never treated as wildcards matching known
// values. SamplingAvailable is false because run artifacts do not persist
// sampling configuration; unknown sampling is therefore distinct from any
// future known value.
type evaluationMetricProvenance struct {
	AgentID           string                          `json:"agent_id"`
	AgentVersion      string                          `json:"agent_version"`
	RequestedModel    string                          `json:"requested_model"`
	ResolvedModel     string                          `json:"resolved_model"`
	Model             string                          `json:"model"`
	Skills            []evaluationSkillProvenance     `json:"skills"`
	SamplingAvailable bool                            `json:"sampling_available"`
	Sampling          string                          `json:"sampling,omitempty"`
	Environment       evaluationEnvironmentProvenance `json:"environment"`
}

type evaluationMetricCompatibility struct {
	Metric     string                     `json:"metric"`
	Benchmark  string                     `json:"benchmark"`
	Version    string                     `json:"version"`
	Task       string                     `json:"task"`
	Definition string                     `json:"definition"`
	Unit       string                     `json:"unit"`
	Source     string                     `json:"source"`
	Provenance evaluationMetricProvenance `json:"provenance"`
}

type evaluationMetricSummaryGroup struct {
	Compatibility    evaluationMetricCompatibility `json:"compatibility"`
	ObservationCount int                           `json:"observation_count"`
	Minimum          *float64                      `json:"minimum"`
	Maximum          *float64                      `json:"maximum"`
}

type metricGroupAccumulatorValue struct {
	Compatibility    evaluationMetricCompatibility
	ObservationCount int
	Minimum          *float64
	Maximum          *float64
	Aggregatable     bool
	Reason           string
}

type benchmarkTrendPoint struct {
	RunID     string   `json:"run_id"`
	Timestamp string   `json:"timestamp"`
	Value     *float64 `json:"value"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
}

type benchmarkTrendGroup struct {
	Compatibility    evaluationMetricCompatibility `json:"compatibility"`
	ObservationCount int                           `json:"observation_count"`
	TimestampedCount int                           `json:"timestamped_count"`
	Points           []benchmarkTrendPoint         `json:"points"`
	Sufficient       bool                          `json:"sufficient"`
}

type benchmarkTrendsResult struct {
	MetricGroups []benchmarkTrendGroup `json:"metric_groups"`
}

func parseTrendsArgs(args []string) (inventoryFilters, error) {
	filters := inventoryFilters{sortBy: "id", order: "asc"}
	sinceSet := false
	untilSet := false
	limitSet := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			filters.jsonOutput = true
		case "--help", "-h":
			filters.help = true
		case "--since":
			if sinceSet {
				return inventoryFilters{}, usagef("--since may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --since\nUsage: %s", benchmarkTrendsUsage)
			}
			i++
			parsed, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return inventoryFilters{}, usagef("invalid --since %q: expected RFC3339 timestamp", args[i])
			}
			parsed = parsed.UTC()
			filters.since = &parsed
			sinceSet = true
		case "--until":
			if untilSet {
				return inventoryFilters{}, usagef("--until may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --until\nUsage: %s", benchmarkTrendsUsage)
			}
			i++
			parsed, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return inventoryFilters{}, usagef("invalid --until %q: expected RFC3339 timestamp", args[i])
			}
			parsed = parsed.UTC()
			filters.until = &parsed
			untilSet = true
		case "--limit":
			if limitSet {
				return inventoryFilters{}, usagef("--limit may be specified only once")
			}
			if i+1 >= len(args) {
				return inventoryFilters{}, usagef("missing value for --limit\nUsage: %s", benchmarkTrendsUsage)
			}
			i++
			limit, err := strconv.Atoi(args[i])
			if err != nil || limit < 0 {
				return inventoryFilters{}, usagef("invalid --limit %q: expected a non-negative integer", args[i])
			}
			filters.limit = limit
			filters.limitSet = true
			limitSet = true
		default:
			arg := args[i]
			if strings.HasPrefix(arg, "-") {
				return inventoryFilters{}, usagef("unknown flag %q", arg)
			}
			return inventoryFilters{}, usagef("unexpected positional %q\nUsage: %s", arg, benchmarkTrendsUsage)
		}
	}
	if filters.since != nil && filters.until != nil && filters.since.After(*filters.until) {
		return inventoryFilters{}, usagef("--since value is later than --until")
	}
	return filters, nil
}

func runBenchmarkTrends(env Env, args []string) error {
	filters, err := parseTrendsArgs(args)
	if err != nil {
		return err
	}
	if filters.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkTrendsUsage)
		return nil
	}

	runsDir := filepath.Join(env.WorkDir, ".apex", "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		entries = nil
	}

	groups := make(map[string]*benchmarkTrendGroup)
	for _, entry := range entries {
		if !entry.Type().IsDir() {
			continue
		}
		runDir := filepath.Join(runsDir, entry.Name())
		r, err := runner.LoadRun(runDir)
		if err != nil {
			return fmt.Errorf("cannot read run %q: %w", entry.Name(), err)
		}
		timestamp, valid := authoritativeRunCreatedAt(*r)
		if !valid {
			if inventoryDateFilterActive(filters) {
				return fmt.Errorf("cannot apply time-window filter: run %q has no reliable created_at timestamp", r.ID)
			}
			continue
		}
		if inventoryDateFilterActive(filters) && !timestampInInventoryWindow(timestamp, filters) {
			continue
		}

		evaluationResult, err := evaluation.ReadEvaluationStrict(runDir)
		if err != nil {
			if errors.Is(err, evaluation.ErrNotFound) {
				continue
			}
			return fmt.Errorf("cannot read evaluation for run %q: %w", r.ID, err)
		}
		provenance, err := loadEvaluationProvenance(r, runDir, evaluationResult)
		if err != nil {
			return fmt.Errorf("cannot read provenance for run %q: %w", r.ID, err)
		}
		for metricName, measurement := range evaluationResult.Measurements {
			compatibility := evaluationCompatibilityFor(evaluationResult, provenance, metricName, measurement)
			key := metricCompatibilityKey(compatibility)
			group := groups[key]
			if group == nil {
				group = &benchmarkTrendGroup{Compatibility: compatibility, Points: make([]benchmarkTrendPoint, 0)}
				groups[key] = group
			}
			group.ObservationCount++
			point := benchmarkTrendPoint{
				RunID:     r.ID,
				Timestamp: timestamp.UTC().Format(time.RFC3339Nano),
				Available: measurement.Available && measurement.Value != nil,
			}
			if compatibility.Metric == "" || compatibility.Benchmark == "" || compatibility.Task == "" || compatibility.Definition == "" || compatibility.Unit == "" || compatibility.Source == "" {
				point.Available = false
				point.Reason = "compatibility information is missing"
				point.Value = nil
			} else if !measurement.Available {
				point.Reason = "measurement unavailable"
			} else if measurement.Value == nil {
				point.Reason = "measurement value missing"
			} else {
				value := *measurement.Value
				if math.IsNaN(value) || math.IsInf(value, 0) {
					point.Available = false
					point.Reason = "measurement value cannot be represented safely in JSON"
				} else {
					point.Value = &value
				}
			}
			group.Points = append(group.Points, point)
			group.TimestampedCount++
		}
	}

	result := benchmarkTrendsResult{MetricGroups: make([]benchmarkTrendGroup, 0, len(groups))}
	for _, group := range groups {
		sort.Slice(group.Points, func(i, j int) bool {
			left, leftErr := time.Parse(time.RFC3339Nano, group.Points[i].Timestamp)
			right, rightErr := time.Parse(time.RFC3339Nano, group.Points[j].Timestamp)
			if leftErr == nil && rightErr == nil && !left.Equal(right) {
				return left.Before(right)
			}
			if leftErr == nil && rightErr != nil {
				return true
			}
			if leftErr != nil && rightErr == nil {
				return false
			}
			if group.Points[i].Timestamp != group.Points[j].Timestamp {
				return group.Points[i].Timestamp < group.Points[j].Timestamp
			}
			return group.Points[i].RunID < group.Points[j].RunID
		})
		if filters.limitSet && filters.limit < len(group.Points) {
			group.Points = group.Points[:filters.limit]
		}
		group.TimestampedCount = len(group.Points)
		group.Sufficient = len(group.Points) >= 2
		result.MetricGroups = append(result.MetricGroups, *group)
	}
	sort.Slice(result.MetricGroups, func(i, j int) bool {
		return compareEvaluationMetricCompatibility(result.MetricGroups[i].Compatibility, result.MetricGroups[j].Compatibility) < 0
	})

	if filters.jsonOutput {
		return writeJSON(env.Stdout, result)
	}
	if len(result.MetricGroups) == 0 {
		fmt.Fprintln(env.Stdout, "No metric trends matched")
		return nil
	}
	for _, group := range result.MetricGroups {
		compatibility := group.Compatibility
		fmt.Fprintf(env.Stdout, "Metric: %s\nBenchmark: %s\nVersion: %s\nTask: %s\nDefinition: %s\nUnit: %s\nSource: %s\nProvenance: %s\nObservations: %d\nSufficient: %t\n",
			compatibility.Metric, compatibility.Benchmark, orDash(compatibility.Version), compatibility.Task,
			compatibility.Definition, orDash(compatibility.Unit), orDash(compatibility.Source),
			provenanceHuman(compatibility.Provenance), group.ObservationCount, group.Sufficient)
		if len(group.Points) == 0 {
			fmt.Fprintln(env.Stdout, "  No timestamped observations")
			continue
		}
		for _, point := range group.Points {
			if point.Available {
				fmt.Fprintf(env.Stdout, "  %s run=%s value=%s\n", point.Timestamp, point.RunID, runDiffFormatValue(point.Value))
			} else {
				fmt.Fprintf(env.Stdout, "  %s run=%s value=unavailable reason=%s\n", point.Timestamp, point.RunID, point.Reason)
			}
		}
		if !group.Sufficient {
			fmt.Fprintln(env.Stdout, "  Insufficient observations to establish a trend")
		}
	}
	return nil
}

func runBenchmarkSummary(env Env, args []string) error {
	jsonOutput := false
	help := false
	filters := inventoryFilters{sortBy: "id", order: "asc"}
	sinceSet := false
	untilSet := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			help = true
		case "--since":
			if sinceSet {
				return usagef("--since may be specified only once")
			}
			if i+1 >= len(args) {
				return usagef("missing value for --since\nUsage: %s", benchmarkSummaryUsage)
			}
			i++
			parsed, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return usagef("invalid --since %q: expected RFC3339 timestamp", args[i])
			}
			parsed = parsed.UTC()
			filters.since = &parsed
			sinceSet = true
		case "--until":
			if untilSet {
				return usagef("--until may be specified only once")
			}
			if i+1 >= len(args) {
				return usagef("missing value for --until\nUsage: %s", benchmarkSummaryUsage)
			}
			i++
			parsed, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return usagef("invalid --until %q: expected RFC3339 timestamp", args[i])
			}
			parsed = parsed.UTC()
			filters.until = &parsed
			untilSet = true
		default:
			arg := args[i]
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown flag %q", arg)
			}
			return usagef("unexpected positional %q\nUsage: %s", arg, benchmarkSummaryUsage)
		}
	}
	if filters.since != nil && filters.until != nil && filters.since.After(*filters.until) {
		return usagef("--since value is later than --until")
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkSummaryUsage)
		return nil
	}

	runsDir := filepath.Join(env.WorkDir, ".apex", "runs")
	entries, err := os.ReadDir(runsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	summary := benchmarkSummary{
		RunStatusDistribution:          make(map[string]int),
		EvaluationStatusDistribution:   make(map[string]int),
		ComparisonValidityDistribution: make(map[string]int),
		MetricGroups:                   make([]evaluationMetricSummaryGroup, 0),
	}
	metricGroupAccumulator := make(map[string]*metricGroupAccumulatorValue)
	var latestRunID string
	var latestRunCreated time.Time

	if err == nil {
		for _, entry := range entries {
			if !entry.Type().IsDir() {
				continue
			}
			runDir := filepath.Join(runsDir, entry.Name())
			r, err := runner.LoadRun(runDir)
			if err != nil {
				return fmt.Errorf("cannot read run %q: %w", entry.Name(), err)
			}
			if inventoryDateFilterActive(filters) {
				timestamp, valid := authoritativeRunCreatedAt(*r)
				if !valid {
					return fmt.Errorf("cannot apply time-window filter: run %q has no reliable created_at timestamp", r.ID)
				}
				if !timestampInInventoryWindow(timestamp, filters) {
					continue
				}
			}
			summary.TotalRuns++
			summary.RunStatusDistribution[string(r.Status)]++
			if latestRunID == "" || r.CreatedAt.After(latestRunCreated) ||
				(r.CreatedAt.Equal(latestRunCreated) && r.ID > latestRunID) {
				latestRunCreated = r.CreatedAt
				latestRunID = r.ID
			}

			evaluationResult, err := evaluation.ReadEvaluationStrict(runDir)
			if err == nil {
				summary.EvaluationStatusDistribution[evaluationResult.Status]++
				provenance, provenanceErr := loadEvaluationProvenance(r, runDir, evaluationResult)
				if provenanceErr != nil {
					return fmt.Errorf("cannot read provenance for run %q: %w", r.ID, provenanceErr)
				}
				for metricName, measurement := range evaluationResult.Measurements {
					compatibility := evaluationCompatibilityFor(evaluationResult, provenance, metricName, measurement)
					key := metricCompatibilityKey(compatibility)
					group := metricGroupAccumulator[key]
					if group == nil {
						group = &metricGroupAccumulatorValue{Compatibility: compatibility, Aggregatable: true}
						metricGroupAccumulator[key] = group
					}

					group.ObservationCount++
					if !measurement.Available || measurement.Value == nil {
						group.Aggregatable = false
						group.Reason = "measurement is unavailable or missing a value"
						continue
					}
					value := *measurement.Value
					if math.IsNaN(value) || math.IsInf(value, 0) {
						group.Aggregatable = false
						group.Reason = "measurement value cannot be represented safely in JSON"
						continue
					}
					if compatibility.Metric == "" || compatibility.Benchmark == "" || compatibility.Task == "" || compatibility.Definition == "" || compatibility.Unit == "" || compatibility.Source == "" {
						group.Aggregatable = false
						group.Reason = "compatibility information is missing"
						continue
					}
					if group.Minimum == nil || value < *group.Minimum {
						v := value
						group.Minimum = &v
					}
					if group.Maximum == nil || value > *group.Maximum {
						v := value
						group.Maximum = &v
					}
				}
			} else if !errors.Is(err, evaluation.ErrNotFound) {
				return fmt.Errorf("cannot read evaluation for run %q: %w", r.ID, err)
			}
		}
	}

	for key, accumulator := range metricGroupAccumulator {
		_ = key
		group := evaluationMetricSummaryGroup{
			Compatibility:    accumulator.Compatibility,
			ObservationCount: accumulator.ObservationCount,
			Minimum:          accumulator.Minimum,
			Maximum:          accumulator.Maximum,
		}
		if !accumulator.Aggregatable && accumulator.ObservationCount > 0 {
			group.Minimum = nil
			group.Maximum = nil
		}
		summary.MetricGroups = append(summary.MetricGroups, group)
	}
	sort.Slice(summary.MetricGroups, func(i, j int) bool {
		return compareEvaluationMetricCompatibility(summary.MetricGroups[i].Compatibility, summary.MetricGroups[j].Compatibility) < 0
	})

	if latestRunID == "" {
		summary.LatestRunID = nil
	} else {
		summary.LatestRunID = &latestRunID
	}

	apexDir := filepath.Join(env.WorkDir, ".apex")
	comparisonsDir := filepath.Join(apexDir, evaluation.ComparisonsDirName)
	comparisonEntries, err := os.ReadDir(comparisonsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var latestComparisonID string
	var latestComparisonTime time.Time
	if err == nil {
		for _, entry := range comparisonEntries {
			if !entry.Type().IsDir() {
				continue
			}
			comparison, err := evaluation.ReadComparisonStrict(apexDir, entry.Name())
			if err != nil {
				return fmt.Errorf("cannot read comparison %q: %w", entry.Name(), err)
			}
			if inventoryDateFilterActive(filters) {
				timestamp, valid := authoritativeComparisonCreatedAt(*comparison)
				if !valid {
					return fmt.Errorf("cannot apply time-window filter: comparison %q has no reliable compared_at timestamp", comparison.ComparisonID)
				}
				if !timestampInInventoryWindow(timestamp, filters) {
					continue
				}
			}
			summary.TotalComparisons++
			if comparison.Valid {
				summary.ComparisonValidityDistribution["valid"]++
			} else {
				summary.ComparisonValidityDistribution["invalid"]++
			}
			if latestComparisonID == "" || comparison.ComparedAt.After(latestComparisonTime) ||
				(comparison.ComparedAt.Equal(latestComparisonTime) && comparison.ComparisonID > latestComparisonID) {
				latestComparisonTime = comparison.ComparedAt
				latestComparisonID = comparison.ComparisonID
			}
		}
	}
	if latestComparisonID == "" {
		summary.LatestComparisonID = nil
	} else {
		summary.LatestComparisonID = &latestComparisonID
	}

	if jsonOutput {
		return writeJSON(env.Stdout, summary)
	}
	fmt.Fprintf(env.Stdout, "Benchmark Summary\nTotal runs: %d\nTotal comparisons: %d\nLatest run: %s\nLatest comparison: %s\n",
		summary.TotalRuns, summary.TotalComparisons,
		orDashPointer(summary.LatestRunID), orDashPointer(summary.LatestComparisonID))
	if len(summary.RunStatusDistribution) > 0 {
		fmt.Fprintln(env.Stdout, "Run statuses:")
		keys := sortedMapKeys(summary.RunStatusDistribution)
		for _, key := range keys {
			fmt.Fprintf(env.Stdout, "  %s: %d\n", key, summary.RunStatusDistribution[key])
		}
	}
	if len(summary.EvaluationStatusDistribution) > 0 {
		fmt.Fprintln(env.Stdout, "Evaluation statuses:")
		keys := sortedMapKeys(summary.EvaluationStatusDistribution)
		for _, key := range keys {
			fmt.Fprintf(env.Stdout, "  %s: %d\n", key, summary.EvaluationStatusDistribution[key])
		}
	}
	if len(summary.ComparisonValidityDistribution) > 0 {
		fmt.Fprintln(env.Stdout, "Comparisons:")
		keys := sortedMapKeys(summary.ComparisonValidityDistribution)
		for _, key := range keys {
			fmt.Fprintf(env.Stdout, "  %s: %d\n", key, summary.ComparisonValidityDistribution[key])
		}
	}
	if len(summary.MetricGroups) > 0 {
		fmt.Fprintln(env.Stdout, "Metric observations:")
		for _, group := range summary.MetricGroups {
			compatibility := group.Compatibility
			if group.Minimum != nil && group.Maximum != nil {
				fmt.Fprintf(env.Stdout, "  %s: observations=%d benchmark=%s version=%s task=%s definition=%s unit=%s source=%s provenance=[%s] minimum=%g maximum=%g\n",
					compatibility.Metric, group.ObservationCount, compatibility.Benchmark, orDash(compatibility.Version), compatibility.Task,
					compatibility.Definition, compatibility.Unit, compatibility.Source, provenanceHuman(compatibility.Provenance), *group.Minimum, *group.Maximum)
			} else {
				fmt.Fprintf(env.Stdout, "  %s: observations=%d aggregate=unavailable benchmark=%s version=%s task=%s definition=%s unit=%s source=%s provenance=[%s]\n",
					compatibility.Metric, group.ObservationCount, compatibility.Benchmark, orDash(compatibility.Version), compatibility.Task,
					compatibility.Definition, compatibility.Unit, compatibility.Source, provenanceHuman(compatibility.Provenance))
			}
		}
	}
	return nil
}

func orDashPointer(value *string) string {
	if value == nil || *value == "" {
		return "-"
	}
	return *value
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func evaluationCompatibilityFor(result *evaluation.Result, provenance evaluationMetricProvenance, metricName string, measurement evaluation.Measurement) evaluationMetricCompatibility {
	return evaluationMetricCompatibility{
		Metric:     metricName,
		Benchmark:  result.BenchmarkID,
		Version:    result.BenchmarkVersion,
		Task:       result.TaskID,
		Definition: result.DefinitionHash,
		Unit:       measurement.Unit,
		Source:     measurement.Source,
		Provenance: provenance,
	}
}

func loadEvaluationProvenance(r *runner.Run, runDir string, result *evaluation.Result) (evaluationMetricProvenance, error) {
	p := evaluationMetricProvenance{Skills: make([]evaluationSkillProvenance, 0)}
	if result == nil {
		return p, nil
	}
	p.AgentID = result.Agent.ID
	p.AgentVersion = result.Agent.Version
	p.Model = result.Model
	seenSkills := make(map[evaluationSkillProvenance]bool)
	addSkill := func(id, contentHash string) {
		if id == "" && contentHash == "" {
			return
		}
		skill := evaluationSkillProvenance{ID: id, ContentHash: contentHash}
		if !seenSkills[skill] {
			seenSkills[skill] = true
			p.Skills = append(p.Skills, skill)
		}
	}
	for _, skill := range result.Skills {
		addSkill(skill.ID, skill.ContentHash)
	}
	if r != nil {
		if r.Skill != nil {
			addSkill(r.Skill.ID, r.Skill.ContentHash)
		}
		for _, skill := range r.Skills {
			addSkill(skill.ID, skill.ContentHash)
		}
		if r.AgentState != nil {
			for _, skill := range r.AgentState.Skills {
				addSkill(skill.ID, skill.ContentHash)
			}
		}
		p.Environment = evaluationEnvironmentProvenance{
			Available:          true,
			TimeoutSeconds:     r.Execution.TimeoutSeconds,
			TaskTimeoutSeconds: r.Execution.TaskTimeoutSeconds,
			RunTimeoutSeconds:  r.Execution.RunTimeoutSeconds,
			MaxOutputBytes:     r.Execution.MaxOutputBytes,
			ContinueOnFailure:  r.Execution.ContinueOnFailure,
		}
		if r.AgentState != nil {
			if p.AgentID == "" {
				p.AgentID = r.AgentState.Adapter
			}
			if p.AgentVersion == "" {
				p.AgentVersion = r.AgentState.AdapterVersion
			}
			agentResult, err := runner.LoadAgentResult(runDir, *r)
			if err != nil {
				return evaluationMetricProvenance{}, fmt.Errorf("cannot read agent result: %w", err)
			}
			if p.AgentID == "" {
				p.AgentID = agentResult.Adapter.ID
			}
			if p.AgentVersion == "" {
				p.AgentVersion = agentResult.Adapter.Version
			}
			p.RequestedModel = agentResult.RequestedModel
			p.ResolvedModel = agentResult.ResolvedModel
			if p.Model == "" {
				if p.ResolvedModel != "" {
					p.Model = p.ResolvedModel
				} else {
					p.Model = p.RequestedModel
				}
			}
		}
	}
	sort.Slice(p.Skills, func(i, j int) bool {
		if p.Skills[i].ID != p.Skills[j].ID {
			return p.Skills[i].ID < p.Skills[j].ID
		}
		return p.Skills[i].ContentHash < p.Skills[j].ContentHash
	})
	return p, nil
}

func appendCompatibilityKeyPart(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
}

func appendCompatibilityKeyBool(b *strings.Builder, value bool) {
	if value {
		b.WriteString("1:")
	} else {
		b.WriteString("0:")
	}
}

func evaluationProvenanceKey(p evaluationMetricProvenance) string {
	var b strings.Builder
	appendCompatibilityKeyPart(&b, p.AgentID)
	appendCompatibilityKeyPart(&b, p.AgentVersion)
	appendCompatibilityKeyPart(&b, p.RequestedModel)
	appendCompatibilityKeyPart(&b, p.ResolvedModel)
	appendCompatibilityKeyPart(&b, p.Model)
	skills := append([]evaluationSkillProvenance(nil), p.Skills...)
	sort.Slice(skills, func(i, j int) bool {
		if skills[i].ID != skills[j].ID {
			return skills[i].ID < skills[j].ID
		}
		return skills[i].ContentHash < skills[j].ContentHash
	})
	b.WriteString(strconv.Itoa(len(skills)))
	b.WriteByte(':')
	for _, skill := range skills {
		appendCompatibilityKeyPart(&b, skill.ID)
		appendCompatibilityKeyPart(&b, skill.ContentHash)
	}
	appendCompatibilityKeyBool(&b, p.SamplingAvailable)
	appendCompatibilityKeyPart(&b, p.Sampling)
	appendCompatibilityKeyBool(&b, p.Environment.Available)
	appendCompatibilityKeyPart(&b, strconv.Itoa(p.Environment.TimeoutSeconds))
	appendCompatibilityKeyPart(&b, strconv.Itoa(p.Environment.TaskTimeoutSeconds))
	appendCompatibilityKeyPart(&b, strconv.Itoa(p.Environment.RunTimeoutSeconds))
	appendCompatibilityKeyPart(&b, strconv.FormatInt(p.Environment.MaxOutputBytes, 10))
	appendCompatibilityKeyBool(&b, p.Environment.ContinueOnFailure)
	return b.String()
}

func metricCompatibilityKey(c evaluationMetricCompatibility) string {
	var b strings.Builder
	appendCompatibilityKeyPart(&b, c.Metric)
	appendCompatibilityKeyPart(&b, c.Benchmark)
	appendCompatibilityKeyPart(&b, c.Version)
	appendCompatibilityKeyPart(&b, c.Task)
	appendCompatibilityKeyPart(&b, c.Definition)
	appendCompatibilityKeyPart(&b, c.Unit)
	appendCompatibilityKeyPart(&b, c.Source)
	appendCompatibilityKeyPart(&b, evaluationProvenanceKey(c.Provenance))
	return b.String()
}

func compareEvaluationMetricCompatibility(a, b evaluationMetricCompatibility) int {
	for _, pair := range [][2]string{
		{a.Metric, b.Metric},
		{a.Benchmark, b.Benchmark},
		{a.Version, b.Version},
		{a.Task, b.Task},
		{a.Definition, b.Definition},
		{a.Unit, b.Unit},
		{a.Source, b.Source},
	} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	aKey, bKey := evaluationProvenanceKey(a.Provenance), evaluationProvenanceKey(b.Provenance)
	if aKey < bKey {
		return -1
	}
	if aKey > bKey {
		return 1
	}
	return 0
}

func provenanceHuman(p evaluationMetricProvenance) string {
	agent := orDash(p.AgentID)
	if p.AgentVersion != "" {
		agent += "@" + p.AgentVersion
	}
	skills := "-"
	if len(p.Skills) > 0 {
		parts := make([]string, 0, len(p.Skills))
		for _, skill := range p.Skills {
			parts = append(parts, skill.ID+"@"+orDash(skill.ContentHash))
		}
		skills = strings.Join(parts, ",")
	}
	sampling := "unknown"
	if p.SamplingAvailable {
		sampling = p.Sampling
	}
	environment := "unknown"
	if p.Environment.Available {
		environment = fmt.Sprintf("timeout=%d task_timeout=%d run_timeout=%d max_output_bytes=%d continue_on_failure=%t",
			p.Environment.TimeoutSeconds, p.Environment.TaskTimeoutSeconds, p.Environment.RunTimeoutSeconds,
			p.Environment.MaxOutputBytes, p.Environment.ContinueOnFailure)
	}
	return fmt.Sprintf("agent=%s requested_model=%s resolved_model=%s model=%s skills=%s sampling=%s environment=%s",
		agent, orDash(p.RequestedModel), orDash(p.ResolvedModel), orDash(p.Model), skills, sampling, environment)
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func runMetricMap(result *evaluation.Result, provenance evaluationMetricProvenance) map[string]evaluationMetricCompatibility {
	out := make(map[string]evaluationMetricCompatibility)
	if result == nil {
		return out
	}
	for metricName, measurement := range result.Measurements {
		compatibility := evaluationCompatibilityFor(result, provenance, metricName, measurement)
		out[metricCompatibilityKey(compatibility)] = compatibility
	}
	return out
}

func runMetricCompatibilityByName(result *evaluation.Result, name string, provenance evaluationMetricProvenance) (evaluationMetricCompatibility, bool) {
	if result == nil {
		return evaluationMetricCompatibility{}, false
	}
	measurement, ok := result.Measurements[name]
	if !ok {
		return evaluationMetricCompatibility{}, false
	}
	return evaluationCompatibilityFor(result, provenance, name, measurement), true
}

func runMeasurementValue(result *evaluation.Result, compatibility evaluationMetricCompatibility) *float64 {
	if result == nil {
		return nil
	}
	measurement, ok := result.Measurements[compatibility.Metric]
	if !ok || measurement.Unit != compatibility.Unit || measurement.Source != compatibility.Source {
		return nil
	}
	if !measurement.Available || measurement.Value == nil {
		return nil
	}
	value := *measurement.Value
	return &value
}

func runBenchmarkRunDiff(env Env, args []string) error {
	if len(args) == 0 {
		return usagef("missing baseline run ID\nUsage: %s", benchmarkRunDiffUsage)
	}
	if len(args) > 3 {
		return usagef("expected baseline and candidate run IDs\nUsage: %s", benchmarkRunDiffUsage)
	}

	baselineID := ""
	candidateID := ""
	jsonOutput := false
	help := false
	positional := make([]string, 0, 2)
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			help = true
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown flag %q", arg)
			}
			positional = append(positional, arg)
		}
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkRunDiffUsage)
		return nil
	}
	if len(positional) != 2 {
		return usagef("expected baseline and candidate run IDs\nUsage: %s", benchmarkRunDiffUsage)
	}
	baselineID, candidateID = positional[0], positional[1]
	for _, id := range []string{baselineID, candidateID} {
		if len(id) > 96 || !runIDFilterPattern.MatchString(id) {
			return usagef("invalid run ID %q", id)
		}
	}

	loadRun := func(id string) (*runner.Run, *evaluation.Result, evaluationMetricProvenance, error) {
		runsDir := filepath.Join(env.WorkDir, ".apex", "runs")
		runDir := filepath.Join(runsDir, id)
		if _, statErr := os.Lstat(filepath.Join(runDir, runner.RunFileName)); statErr != nil {
			if os.IsNotExist(statErr) {
				return nil, nil, evaluationMetricProvenance{}, fmt.Errorf("run %q not found", id)
			}
			return nil, nil, evaluationMetricProvenance{}, fmt.Errorf("cannot inspect run %q: %w", id, statErr)
		}
		r, err := runner.LoadRun(runDir)
		if err != nil {
			return nil, nil, evaluationMetricProvenance{}, fmt.Errorf("cannot read run %q: %w", id, err)
		}
		result, err := evaluation.ReadEvaluationStrict(runDir)
		if err != nil {
			if errors.Is(err, evaluation.ErrNotFound) {
				return r, nil, evaluationMetricProvenance{}, nil
			}
			return nil, nil, evaluationMetricProvenance{}, fmt.Errorf("cannot read evaluation for run %q: %w", id, err)
		}
		provenance, err := loadEvaluationProvenance(r, runDir, result)
		if err != nil {
			return nil, nil, evaluationMetricProvenance{}, fmt.Errorf("cannot read provenance for run %q: %w", id, err)
		}
		return r, result, provenance, nil
	}

	baselineRun, baselineEval, baselineProvenance, err := loadRun(baselineID)
	if err != nil {
		return err
	}
	candidateRun, candidateEval, candidateProvenance, err := loadRun(candidateID)
	if err != nil {
		return err
	}

	baselineIdentity := runDiffIdentity{RunID: baselineRun.ID, SuiteID: baselineRun.Suite.ID, TaskID: baselineRun.TaskID, CreatedAt: baselineRun.CreatedAt.UTC().Format(time.RFC3339Nano), Status: string(baselineRun.Status)}
	candidateIdentity := runDiffIdentity{RunID: candidateRun.ID, SuiteID: candidateRun.Suite.ID, TaskID: candidateRun.TaskID, CreatedAt: candidateRun.CreatedAt.UTC().Format(time.RFC3339Nano), Status: string(candidateRun.Status)}
	if baselineEval != nil {
		id := baselineEval.EvaluationID
		baselineIdentity.EvaluationID = &id
	}
	if candidateEval != nil {
		id := candidateEval.EvaluationID
		candidateIdentity.EvaluationID = &id
	}

	baselineMetrics := runMetricMap(baselineEval, baselineProvenance)
	candidateMetrics := runMetricMap(candidateEval, candidateProvenance)
	diff := runDiffResult{
		Baseline: baselineIdentity, Candidate: candidateIdentity,
		CompatibleMetrics:    make([]runDiffMetricComparison, 0),
		BaselineOnlyMetrics:  make([]runDiffMetricPresence, 0),
		CandidateOnlyMetrics: make([]runDiffMetricPresence, 0),
		IncompatibleMetrics:  make([]runDiffMetricCompatibility, 0),
	}

	keys := make([]string, 0, len(baselineMetrics)+len(candidateMetrics))
	seen := make(map[string]bool)
	for key := range baselineMetrics {
		seen[key] = true
		keys = append(keys, key)
	}
	for key := range candidateMetrics {
		if !seen[key] {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, key := range keys {
		baselineCompatibility, baselinePresent := baselineMetrics[key]
		candidateCompatibility, candidatePresent := candidateMetrics[key]
		if baselinePresent && candidatePresent {
			baselineValue := runMeasurementValue(baselineEval, baselineCompatibility)
			candidateValue := runMeasurementValue(candidateEval, candidateCompatibility)
			var absoluteDifference *float64
			if baselineValue != nil && candidateValue != nil {
				difference := *candidateValue - *baselineValue
				if !math.IsNaN(difference) && !math.IsInf(difference, 0) {
					absoluteDifference = &difference
				}
			}
			diff.CompatibleMetrics = append(diff.CompatibleMetrics, runDiffMetricComparison{
				Compatibility:      baselineCompatibility,
				BaselineValue:      baselineValue,
				CandidateValue:     candidateValue,
				AbsoluteDifference: absoluteDifference,
			})
			continue
		}
		if !baselinePresent && !candidatePresent {
			continue
		}

		_, baselineNamePresent := runMetricCompatibilityByName(baselineEval, candidateCompatibility.Metric, baselineProvenance)
		_, candidateNamePresent := runMetricCompatibilityByName(candidateEval, baselineCompatibility.Metric, candidateProvenance)
		namePresent := baselinePresent && candidateNamePresent
		if !namePresent {
			namePresent = candidatePresent && baselineNamePresent
		}
		if namePresent {
			if baselinePresent {
				other, _ := runMetricCompatibilityByName(candidateEval, baselineCompatibility.Metric, candidateProvenance)
				diff.IncompatibleMetrics = append(diff.IncompatibleMetrics, runDiffMetricCompatibility{Metric: baselineCompatibility.Metric, BaselineCompatibility: &baselineCompatibility, CandidateCompatibility: &other})
			} else {
				other, _ := runMetricCompatibilityByName(baselineEval, candidateCompatibility.Metric, baselineProvenance)
				diff.IncompatibleMetrics = append(diff.IncompatibleMetrics, runDiffMetricCompatibility{Metric: candidateCompatibility.Metric, BaselineCompatibility: &other, CandidateCompatibility: &candidateCompatibility})
			}
			continue
		}
		if baselinePresent {
			diff.BaselineOnlyMetrics = append(diff.BaselineOnlyMetrics, runDiffMetricPresence{Compatibility: baselineCompatibility, Value: runMeasurementValue(baselineEval, baselineCompatibility)})
		} else if candidatePresent {
			diff.CandidateOnlyMetrics = append(diff.CandidateOnlyMetrics, runDiffMetricPresence{Compatibility: candidateCompatibility, Value: runMeasurementValue(candidateEval, candidateCompatibility)})
		}
	}

	sort.Slice(diff.BaselineOnlyMetrics, func(i, j int) bool {
		return metricCompatibilityKey(diff.BaselineOnlyMetrics[i].Compatibility) < metricCompatibilityKey(diff.BaselineOnlyMetrics[j].Compatibility)
	})
	sort.Slice(diff.CandidateOnlyMetrics, func(i, j int) bool {
		return metricCompatibilityKey(diff.CandidateOnlyMetrics[i].Compatibility) < metricCompatibilityKey(diff.CandidateOnlyMetrics[j].Compatibility)
	})
	sort.Slice(diff.IncompatibleMetrics, func(i, j int) bool {
		return diff.IncompatibleMetrics[i].Metric < diff.IncompatibleMetrics[j].Metric
	})

	if jsonOutput {
		return writeJSON(env.Stdout, diff)
	}
	fmt.Fprintf(env.Stdout, "Run Diff\nBaseline: %s (suite=%s task=%s status=%s created=%s)\nCandidate: %s (suite=%s task=%s status=%s created=%s)\n",
		diff.Baseline.RunID, diff.Baseline.SuiteID, diff.Baseline.TaskID, diff.Baseline.Status, diff.Baseline.CreatedAt,
		diff.Candidate.RunID, diff.Candidate.SuiteID, diff.Candidate.TaskID, diff.Candidate.Status, diff.Candidate.CreatedAt)
	for _, metric := range diff.CompatibleMetrics {
		fmt.Fprintf(env.Stdout, "Metric: %s baseline=%s candidate=%s absolute_difference=%s unit=%s source=%s\n", metric.Compatibility.Metric,
			runDiffFormatValue(metric.BaselineValue), runDiffFormatValue(metric.CandidateValue), runDiffFormatValue(metric.AbsoluteDifference), metric.Compatibility.Unit, metric.Compatibility.Source)
	}
	for _, metric := range diff.BaselineOnlyMetrics {
		fmt.Fprintf(env.Stdout, "Baseline only: %s value=%s unit=%s source=%s\n", metric.Compatibility.Metric, runDiffFormatValue(metric.Value), metric.Compatibility.Unit, metric.Compatibility.Source)
	}
	for _, metric := range diff.CandidateOnlyMetrics {
		fmt.Fprintf(env.Stdout, "Candidate only: %s value=%s unit=%s source=%s\n", metric.Compatibility.Metric, runDiffFormatValue(metric.Value), metric.Compatibility.Unit, metric.Compatibility.Source)
	}
	for _, metric := range diff.IncompatibleMetrics {
		fmt.Fprintf(env.Stdout, "Incompatible: %s (baseline and candidate compatibility fields differ)\n", metric.Metric)
	}
	return nil
}

func runDiffFormatValue(value *float64) string {
	if value == nil {
		return "unavailable"
	}
	return strconv.FormatFloat(*value, 'g', -1, 64)
}

func runBenchmarkRun(env Env, args []string) error {
	id, jsonOutput, help, err := parseSingleDetailArgs(args, benchmarkRunUsage, "run")
	if err != nil {
		return err
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkRunUsage)
		return nil
	}
	if id == "" {
		return usagef("missing run ID\nUsage: %s", benchmarkRunUsage)
	}
	if len(id) > 96 || !runIDFilterPattern.MatchString(id) {
		return usagef("invalid run ID %q", id)
	}

	runsDir := filepath.Join(env.WorkDir, ".apex", "runs")
	runDir := filepath.Join(runsDir, id)
	if _, statErr := os.Lstat(filepath.Join(runDir, runner.RunFileName)); statErr != nil {
		if os.IsNotExist(statErr) {
			return fmt.Errorf("run %q not found", id)
		}
		return fmt.Errorf("cannot inspect run %q: %w", id, statErr)
	}
	r, err := runner.LoadRun(runDir)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("run %q not found", id)
		}
		return fmt.Errorf("cannot read run %q: %w", id, err)
	}

	detail := runDetail{Run: r}
	resultsPath := filepath.Join(runDir, runner.ResultsFileName)
	if data, readErr := os.ReadFile(resultsPath); readErr == nil {
		var results runner.Results
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&results); err != nil {
			return fmt.Errorf("cannot read results for run %q: corrupt results.json: %w", id, err)
		}
		var extra struct{}
		if err := decoder.Decode(&extra); err == nil {
			return fmt.Errorf("cannot read results for run %q: corrupt results.json: trailing JSON data", id)
		} else if err != io.EOF {
			return fmt.Errorf("cannot read results for run %q: corrupt results.json: %w", id, err)
		}
		detail.Results = &results
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("cannot read results for run %q: %w", id, readErr)
	}

	if evaluationResult, readErr := evaluation.ReadEvaluationStrict(runDir); readErr == nil {
		detail.Evaluation = evaluationResult
	} else if !errors.Is(readErr, evaluation.ErrNotFound) {
		return fmt.Errorf("cannot read evaluation for run %q: %w", id, readErr)
	}

	if r.AgentState != nil {
		agentResult, readErr := runner.LoadAgentResult(runDir, *r)
		if readErr != nil {
			return fmt.Errorf("cannot read agent result for run %q: %w", id, readErr)
		}
		detail.AgentResult = &agentResult
	}

	trace, readErr := runner.ReadTrace(filepath.Join(runDir, r.Files.Trace))
	if readErr != nil {
		return fmt.Errorf("cannot read trace for run %q: %w", id, readErr)
	}
	detail.Trace = trace

	if jsonOutput {
		return writeJSON(env.Stdout, detail)
	}
	fmt.Fprintf(env.Stdout, "Run: %s\nSuite: %s\nTask: %s\nStatus: %s\nCreated: %s\nUpdated: %s\nCompleted: ",
		r.ID, r.Suite.ID, r.TaskID, r.Status, r.CreatedAt.Format(time.RFC3339Nano), r.UpdatedAt.Format(time.RFC3339Nano))
	if r.CompletedAt == nil {
		fmt.Fprintln(env.Stdout, "-")
	} else {
		fmt.Fprintln(env.Stdout, r.CompletedAt.Format(time.RFC3339Nano))
	}
	if detail.Results != nil {
		fmt.Fprintf(env.Stdout, "Results: status=%s passed=%d failed=%d timed_out=%d errors=%d\n", detail.Results.Status, detail.Results.Summary.Passed, detail.Results.Summary.Failed, detail.Results.Summary.TimedOut, detail.Results.Summary.Errors)
	}
	if detail.Evaluation != nil {
		coverage := evaluation.ComputeEvidenceCoverage(detail.Evaluation)
		eligibility := evaluation.ComputeAnalysisEligibility(detail.Evaluation)
		fmt.Fprintf(env.Stdout, "Evaluation: %s status=%s score=%.2f%% observed_checks=%d/%d analysis_eligible=%t\n",
			detail.Evaluation.EvaluationID, detail.Evaluation.Status, detail.Evaluation.Task.Score,
			coverage.ObservedChecks, coverage.ExpectedChecks, eligibility.Eligible)
		if len(eligibility.Reasons) > 0 {
			fmt.Fprintf(env.Stdout, "Analysis eligibility reasons: %s\n", strings.Join(eligibility.Reasons, ","))
		}
	}
	if detail.AgentResult != nil {
		fmt.Fprintf(env.Stdout, "Agent: %s status=%s model=%s\n", detail.AgentResult.Adapter.ID, detail.AgentResult.Status, detail.AgentResult.ResolvedModel)
	}
	fmt.Fprintf(env.Stdout, "Trace events: %d\n", len(detail.Trace))
	return nil
}

func runBenchmarkComparison(env Env, args []string) error {
	if len(args) == 0 {
		return usagef("missing comparison ID\nUsage: %s", benchmarkComparisonUsage)
	}
	id := ""
	jsonOutput := false
	help := false
	for i, arg := range args {
		switch arg {
		case "inspect", "show":
			if i != 0 {
				return usagef("unexpected positional %q", arg)
			}
			continue
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			help = true
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown flag %q", arg)
			}
			if id != "" {
				return usagef("expected exactly one comparison ID")
			}
			id = arg
		}
	}
	if help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkComparisonUsage)
		return nil
	}
	if id == "" {
		return usagef("missing comparison ID\nUsage: %s", benchmarkComparisonUsage)
	}
	r, err := evaluation.ReadComparisonStrict(filepath.Join(env.WorkDir, ".apex"), id)
	if err != nil {
		if errors.Is(err, evaluation.ErrNotFound) {
			return fmt.Errorf("comparison %q not found", id)
		}
		return err
	}
	if jsonOutput {
		data, err := evaluation.MarshalComparisonJSON(r)
		if err != nil {
			return err
		}
		if _, err := env.Stdout.Write(data); err != nil {
			return errorWrite(err)
		}
		return nil
	}
	data, err := evaluation.RenderComparisonMarkdown(r)
	if err != nil {
		return err
	}
	if _, err := env.Stdout.Write(data); err != nil {
		return errorWrite(err)
	}
	return nil
}

type errorWriteError struct{ err error }

func (e *errorWriteError) Error() string { return "cannot write output: " + e.err.Error() }
func (e *errorWriteError) Unwrap() error { return e.err }
func errorWrite(err error) error         { return &errorWriteError{err: err} }
