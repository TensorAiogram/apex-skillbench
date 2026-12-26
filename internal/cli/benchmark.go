package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/benchmark"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

const (
	benchmarkUsage            = "apex benchmark <validate|inspect|prepare|evaluate|evaluation|report|compare|comparison|runs|comparisons|run|summary|trends|agent-run|recover> ..."
	benchmarkValidateUsage    = "apex benchmark validate <suite-path> [--json]"
	benchmarkInspectUsage     = "apex benchmark inspect <suite-path> [--json]"
	benchmarkPrepareUsage     = "apex benchmark prepare <suite-path> --task <task-id> [--json]"
	benchmarkEvaluateUsage    = "apex benchmark evaluate <run-path> [--allow-commands] [--json]"
	benchmarkAgentRunUsage    = "apex benchmark agent-run <run-path> --adapter opencode --allow-agent-execution [--model <model>] [--agent <profile>] [--skill <skill-dir>]... [--opencode-bin <path>] [--json]"
	benchmarkRecoverUsage     = "apex benchmark recover <run-path> [--json]"
	benchmarkEvaluationUsage  = "apex benchmark evaluation inspect <run-path> [--json]"
	benchmarkReportUsage      = "apex benchmark report <run-path> [--markdown|--json]"
	benchmarkCompareUsage     = "apex benchmark compare <baseline-run> <skill-run> [--json]"
	benchmarkRunsUsage        = "apex benchmark runs [--json] [--limit N] [--id ID] [--sort-by id|created_at] [--order asc|desc] [--since RFC3339] [--until RFC3339]"
	benchmarkComparisonsUsage = "apex benchmark comparisons [--json] [--limit N] [--id ID] [--sort-by id|created_at] [--order asc|desc] [--since RFC3339] [--until RFC3339]"
	benchmarkRunUsage         = "apex benchmark run show <run-id> [--json]"
	benchmarkRunDiffUsage     = "apex benchmark run diff <baseline-id> <candidate-id> [--json]"
	benchmarkComparisonUsage  = "apex benchmark comparison <inspect|show> <comparison-id> [--json]"
	benchmarkSummaryUsage     = "apex benchmark summary [--json] [--since RFC3339] [--until RFC3339]"
	benchmarkTrendsUsage      = "apex benchmark trends [--json] [--since RFC3339] [--until RFC3339] [--limit N]"
)

func benchmarkCommand() Command {
	return Command{
		Name:    "benchmark",
		Summary: "Validate, inspect, prepare and evaluate benchmark suites",
		Usage:   benchmarkUsage,
		Run: func(ctx context.Context, env Env, args []string) error {
			if len(args) == 0 {
				return usagef("benchmark requires a subcommand: validate, inspect, prepare, evaluate, evaluation, report, compare, comparison, runs, comparisons, run, summary, trends, agent-run or recover\nUsage: %s", benchmarkUsage)
			}
			switch args[0] {
			case "validate":
				return runBenchmarkReport(env, args[1:], benchmarkValidateUsage, renderBenchmarkValidate)
			case "inspect":
				return runBenchmarkReport(env, args[1:], benchmarkInspectUsage, renderBenchmarkInspect)
			case "prepare":
				return runBenchmarkPrepare(env, args[1:])
			case "evaluate":
				return runBenchmarkEvaluate(ctx, env, args[1:])
			case "agent-run":
				return runBenchmarkAgentRun(ctx, env, args[1:])
			case "evaluation":
				return runBenchmarkEvaluation(env, args[1:])
			case "report":
				return runBenchmarkReportArtifact(env, args[1:])
			case "compare":
				return runBenchmarkCompare(env, args[1:])
			case "comparison":
				return runBenchmarkComparison(env, args[1:])
			case "runs":
				return runBenchmarkRuns(env, args[1:])
			case "comparisons":
				return runBenchmarkComparisons(env, args[1:])
			case "run":
				if len(args) > 1 && args[1] == "diff" {
					return runBenchmarkRunDiff(env, args[2:])
				}
				return runBenchmarkRun(env, args[1:])
			case "summary":
				return runBenchmarkSummary(env, args[1:])
			case "trends":
				return runBenchmarkTrends(env, args[1:])
			case "recover":
				return runBenchmarkRecover(env, args[1:])
			case "help", "-h", "--help":
				fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkUsage)
				return nil
			default:
				return usagef("unknown benchmark subcommand %q\nUsage: %s", args[0], benchmarkUsage)
			}
		},
	}
}

// benchmarkRenderFunc writes a human-readable view of a benchmark report.
type benchmarkRenderFunc func(w io.Writer, report benchmark.Report) error

type benchmarkArgs struct {
	path string
	json bool
	help bool
}

// parseBenchmarkArgs accepts flags before or after the suite path.
func parseBenchmarkArgs(args []string) (benchmarkArgs, error) {
	var out benchmarkArgs
	for _, arg := range args {
		switch {
		case arg == "--json":
			out.json = true
		case arg == "-h" || arg == "--help":
			out.help = true
		case strings.HasPrefix(arg, "-"):
			return out, usagef("unknown flag %q", arg)
		default:
			if out.path != "" {
				return out, usagef("expected exactly one suite path, got %q and %q", out.path, arg)
			}
			out.path = arg
		}
	}
	return out, nil
}

// runBenchmarkReport inspects a suite and writes the report. It exits with
// ExitFailure when the suite is invalid; the report explains why. Validation
// never runs anything from the suite.
func runBenchmarkReport(env Env, args []string, usage string, render benchmarkRenderFunc) error {
	opts, err := parseBenchmarkArgs(args)
	if err != nil {
		return err
	}
	if opts.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", usage)
		return nil
	}
	if opts.path == "" {
		return usagef("missing suite path\nUsage: %s", usage)
	}

	location := opts.path
	if !filepath.IsAbs(location) {
		location = filepath.Join(env.WorkDir, location)
	}
	report := benchmark.Inspect(location)
	report.Path = opts.path

	if opts.json {
		err = writeJSON(env.Stdout, report)
	} else {
		err = render(env.Stdout, report)
	}
	if err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot write report", Err: err}
	}

	if report.Status == findings.StatusInvalid {
		return exitError{code: core.ExitFailure}
	}
	return nil
}
