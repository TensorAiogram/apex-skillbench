package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/config"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/runner"
)

type benchmarkPrepareArgs struct {
	path string
	task string
	json bool
	help bool
}

func parseBenchmarkPrepareArgs(args []string) (benchmarkPrepareArgs, error) {
	var out benchmarkPrepareArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			out.json = true
		case arg == "-h" || arg == "--help":
			out.help = true
		case arg == "--task":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || args[i+1] == "" {
				return out, usagef("--task requires a task id")
			}
			i++
			if out.task != "" {
				return out, usagef("--task may be given only once")
			}
			out.task = args[i]
		case strings.HasPrefix(arg, "--task="):
			value := strings.TrimPrefix(arg, "--task=")
			if value == "" {
				return out, usagef("--task requires a task id")
			}
			if out.task != "" {
				return out, usagef("--task may be given only once")
			}
			out.task = value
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

type benchmarkEvaluateArgs struct {
	path          string
	allowCommands bool
	json          bool
	help          bool
}

func parseBenchmarkEvaluateArgs(args []string) (benchmarkEvaluateArgs, error) {
	var out benchmarkEvaluateArgs
	for _, arg := range args {
		switch {
		case arg == "--json":
			out.json = true
		case arg == "--allow-commands":
			out.allowCommands = true
		case arg == "-h" || arg == "--help":
			out.help = true
		case strings.HasPrefix(arg, "-"):
			return out, usagef("unknown flag %q", arg)
		default:
			if out.path != "" {
				return out, usagef("expected exactly one run path, got %q and %q", out.path, arg)
			}
			out.path = arg
		}
	}
	return out, nil
}

type benchmarkRecoverArgs struct {
	path string
	json bool
	help bool
}

func parseBenchmarkRecoverArgs(args []string) (benchmarkRecoverArgs, error) {
	var out benchmarkRecoverArgs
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
				return out, usagef("expected exactly one run path, got %q and %q", out.path, arg)
			}
			out.path = arg
		}
	}
	return out, nil
}

func loadProjectConfig(workDir string) (config.Config, error) {
	path := filepath.Join(workDir, config.DirName, config.FileName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return config.Default(), nil
	}
	if err != nil {
		return config.Config{}, &core.Error{Code: core.CodeConfig, Message: "cannot inspect configuration " + path, Err: err}
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return config.Config{}, &core.Error{Code: core.CodeConfig, Message: "configuration must be a regular file: " + path}
	}
	return config.Load(path)
}

func resolvePath(workDir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(workDir, p)
}

func runBenchmarkPrepare(env Env, args []string) error {
	opts, err := parseBenchmarkPrepareArgs(args)
	if err != nil {
		return err
	}
	if opts.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkPrepareUsage)
		return nil
	}
	if opts.path == "" {
		return usagef("missing suite path\nUsage: %s", benchmarkPrepareUsage)
	}
	if opts.task == "" {
		return usagef("missing --task <task-id>\nUsage: %s", benchmarkPrepareUsage)
	}

	cfg, err := loadProjectConfig(env.WorkDir)
	if err != nil {
		return err
	}
	runsDir := filepath.Join(env.WorkDir, config.DirName, "runs")
	run, err := runner.Prepare(runner.PrepareOptions{
		SuitePath: resolvePath(env.WorkDir, opts.path),
		TaskID:    opts.task,
		RunsDir:   runsDir,
		Config:    cfg,
	})
	if err != nil {
		return err
	}
	runDir := filepath.Join(runsDir, run.ID)
	workspacePath := filepath.Join(runDir, filepath.FromSlash(run.Workspace.Directory))

	if opts.json {
		if err := writeJSON(env.Stdout, run); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot write report", Err: err}
		}
		return nil
	}
	ew := &errWriter{w: env.Stdout}
	ew.printf("Run ID:       %s\n", run.ID)
	ew.printf("Status:       %s\n", run.Status)
	version := run.Suite.Version
	if version == "" {
		version = "-"
	}
	ew.printf("Suite:        %s (%s)\n", run.Suite.ID, version)
	ew.printf("Task:         %s\n", run.TaskID)
	ew.printf("Run path:     %s\n", runDir)
	ew.printf("Workspace:    %s\n", workspacePath)
	ew.printf("Manifest:     %s\n", run.FixtureManifestHash)
	ew.printf("Workspace files: %d (%d bytes)\n", run.Workspace.FileCount, run.Workspace.TotalBytes)
	ew.printf("\nPreparation did not execute any benchmark commands.\n")
	if ew.err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot write output", Err: ew.err}
	}
	return nil
}

func runBenchmarkEvaluate(ctx context.Context, env Env, args []string) error {
	opts, err := parseBenchmarkEvaluateArgs(args)
	if err != nil {
		return err
	}
	if opts.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkEvaluateUsage)
		return nil
	}
	if opts.path == "" {
		return usagef("missing run path\nUsage: %s", benchmarkEvaluateUsage)
	}

	runPath := resolvePath(env.WorkDir, opts.path)
	info, statErr := os.Stat(runPath)
	if statErr == nil && !info.IsDir() && filepath.Base(runPath) == runner.RunFileName {
		runPath = filepath.Dir(runPath)
	}

	if opts.allowCommands {
		fmt.Fprintln(env.Stderr, "WARNING: --allow-commands executes benchmark commands directly with your user permissions.")
		fmt.Fprintln(env.Stderr, "         Subprocess execution is NOT a security sandbox. Review the suite before continuing.")
	}

	results, err := runner.Evaluate(ctx, runner.EvaluateOptions{
		RunDir:        runPath,
		AllowCommands: opts.allowCommands,
	})
	if err != nil {
		if errors.Is(err, runner.ErrCommandsUnauthorized) {
			return fmt.Errorf("refusing to evaluate: %w", err)
		}
		return err
	}

	if opts.json {
		if err := writeJSON(env.Stdout, results); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot write report", Err: err}
		}
	} else {
		if err := renderBenchmarkResults(env.Stdout, results); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot write output", Err: err}
		}
	}

	if results.Status == runner.StatusCompleted && results.Summary.Failed == 0 &&
		results.Summary.Skipped == 0 && results.Summary.TimedOut == 0 && results.Summary.Errors == 0 &&
		results.Summary.Total > 0 {
		return nil
	}
	return exitError{code: core.ExitFailure}
}

func runBenchmarkRecover(env Env, args []string) error {
	opts, err := parseBenchmarkRecoverArgs(args)
	if err != nil {
		return err
	}
	if opts.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", benchmarkRecoverUsage)
		return nil
	}
	if opts.path == "" {
		return usagef("missing run path\nUsage: %s", benchmarkRecoverUsage)
	}

	runPath := resolvePath(env.WorkDir, opts.path)
	info, statErr := os.Stat(runPath)
	if statErr == nil && !info.IsDir() && filepath.Base(runPath) == runner.RunFileName {
		runPath = filepath.Dir(runPath)
	}

	r, err := runner.Recover(runner.RecoverOptions{RunDir: runPath})
	if err != nil {
		return err
	}
	if opts.json {
		if err := writeJSON(env.Stdout, r); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot write report", Err: err}
		}
		return nil
	}
	ew := &errWriter{w: env.Stdout}
	ew.printf("Run ID:   %s\n", r.ID)
	ew.printf("Status:   %s\n", r.Status)
	ew.printf("Run path: %s\n", runPath)
	reported := false
	for _, e := range r.Errors {
		if e.Code == "evaluation_interrupted" {
			ew.printf("Error:    %s\n", e.Code)
			ew.printf("Detail:   %s\n", e.Message)
			reported = true
			break
		}
	}
	if !reported {
		ew.printf("Error:    evaluation_interrupted\n")
	}
	ew.printf("\nRecovery did not execute checks or discard existing results and trace data.\n")
	if ew.err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot write output", Err: ew.err}
	}
	return nil
}

func renderBenchmarkResults(w io.Writer, results *runner.Results) error {
	ew := &errWriter{w: w}
	ew.printf("Run ID:   %s\n", results.RunID)
	ew.printf("Status:   %s\n", results.Status)
	ew.printf("Checks (%d):\n", len(results.Checks))
	for _, res := range results.Checks {
		line := fmt.Sprintf("  %-9s %-24s %-13s %dms", strings.ToUpper(string(res.Status)), res.ID, res.Type, res.DurationMS)
		if res.ExitCode != nil {
			line += fmt.Sprintf(" exit=%d", *res.ExitCode)
		}
		if res.StdoutTruncated || res.StderrTruncated {
			line += " (output truncated)"
		}
		ew.printf("%s\n", line)
		if res.Message != "" {
			ew.printf("            detail: %s\n", res.Message)
		}
		if res.Error != "" {
			ew.printf("            error:  %s\n", res.Error)
		}
		if res.Stdout != "" {
			ew.printf("            stdout: %s\n", excerpt(res.Stdout))
		}
		if res.Stderr != "" {
			ew.printf("            stderr: %s\n", excerpt(res.Stderr))
		}
	}
	s := results.Summary
	ew.printf("\nSummary: %d total, %d passed, %d failed, %d skipped, %d timed_out, %d errors\n",
		s.Total, s.Passed, s.Failed, s.Skipped, s.TimedOut, s.Errors)
	if results.CommandsAuthorized {
		ew.printf("Note: command checks ran directly with your user permissions, without sandboxing.\n")
	}
	return ew.err
}

// excerpt bounds and quotes captured output for terminal display.
func excerpt(s string) string {
	const limit = 512
	if len(s) > limit {
		s = s[:limit] + "..."
	}
	return fmt.Sprintf("%q", s)
}
