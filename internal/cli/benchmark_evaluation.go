package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	_, err := io.WriteString(w, fmt.Sprintf("Evaluation: %s\nBenchmark: %s\nTask: %s\nRun: %s\nStatus: %s\nScore: %.2f%%\nEarned weight: %.2f\nMaximum weight: %.2f\n", r.EvaluationID, r.BenchmarkID, r.TaskID, r.RunID, r.Status, r.Task.Score, earned, r.Task.MaximumScore))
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

func runBenchmarkComparison(env Env, args []string) error {
	if len(args) == 0 {
		return usagef("missing comparison ID\nUsage: %s", benchmarkComparisonUsage)
	}
	id := ""
	jsonOutput := false
	help := false
	for i, arg := range args {
		switch arg {
		case "inspect":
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
