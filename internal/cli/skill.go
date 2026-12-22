package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/skills"
)

const (
	skillUsage         = "apex skill <validate|inspect> <skill-directory> [--json]"
	skillValidateUsage = "apex skill validate <skill-directory> [--json]"
	skillInspectUsage  = "apex skill inspect <skill-directory> [--json]"
)

func skillCommand() Command {
	return Command{
		Name:    "skill",
		Summary: "Validate and inspect Agent Skill directories",
		Usage:   skillUsage,
		Run: func(_ context.Context, env Env, args []string) error {
			if len(args) == 0 {
				return usagef("skill requires a subcommand: validate or inspect\nUsage: %s", skillUsage)
			}
			switch args[0] {
			case "validate":
				return runSkillReport(env, args[1:], skillValidateUsage, renderValidate)
			case "inspect":
				return runSkillReport(env, args[1:], skillInspectUsage, renderInspect)
			case "help", "-h", "--help":
				fmt.Fprintf(env.Stdout, "Usage: %s\n", skillUsage)
				return nil
			default:
				return usagef("unknown skill subcommand %q\nUsage: %s", args[0], skillUsage)
			}
		},
	}
}

// renderFunc writes a human-readable view of a report.
type renderFunc func(w io.Writer, report skills.Report) error

type skillArgs struct {
	path string
	json bool
	help bool
}

// parseSkillArgs accepts flags before or after the directory argument.
func parseSkillArgs(args []string) (skillArgs, error) {
	var out skillArgs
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
				return out, usagef("expected exactly one skill directory, got %q and %q", out.path, arg)
			}
			out.path = arg
		}
	}
	return out, nil
}

// runSkillReport inspects a Skill directory and writes the report. It exits with
// ExitFailure when the Skill is invalid, while the report itself explains why.
func runSkillReport(env Env, args []string, usage string, render renderFunc) error {
	opts, err := parseSkillArgs(args)
	if err != nil {
		return err
	}
	if opts.help {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", usage)
		return nil
	}
	if opts.path == "" {
		return usagef("missing skill directory\nUsage: %s", usage)
	}

	dir := opts.path
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.WorkDir, dir)
	}
	report := skills.Inspect(dir)
	report.Path = opts.path

	if opts.json {
		err = writeJSON(env.Stdout, report)
	} else {
		err = render(env.Stdout, report)
	}
	if err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot write report", Err: err}
	}

	if report.Status == skills.StatusInvalid {
		return exitError{code: core.ExitFailure}
	}
	return nil
}
