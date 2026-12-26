// Package cli implements the apex command-line interface. It only parses
// arguments and renders output; the work itself lives in other packages.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

// Env carries the process-level dependencies of one CLI invocation.
type Env struct {
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	WorkDir string
}

// Command is a top-level apex subcommand.
type Command struct {
	Name    string
	Summary string
	Usage   string
	Run     func(ctx context.Context, env Env, args []string) error
}

// exitError ends a command with a specific exit status and no extra message.
// Commands use it when their output already explains the outcome, such as an
// invalid Skill report.
type exitError struct {
	code int
}

func (e exitError) Error() string {
	return fmt.Sprintf("exit status %d", e.code)
}

// Commands returns the registered subcommands in display order.
func Commands() []Command {
	return []Command{
		versionCommand(),
		initCommand(),
		skillCommand(),
		benchmarkCommand(),
		experimentCommand(),
		tuiCommand(),
	}
}

// Execute runs the CLI with args (excluding the program name) and returns the
// process exit status.
func Execute(ctx context.Context, args []string, env Env) int {
	commands := Commands()

	if len(args) == 0 && isInteractiveTerminal(env) {
		if err := launchTUI(ctx, env); err != nil {
			fmt.Fprintf(env.Stderr, "apex tui: %v\n", err)
			return core.ExitCode(err)
		}
		return core.ExitOK
	}

	if len(args) == 0 || isHelpFlag(args[0]) {
		if len(args) > 1 && args[0] == "help" {
			if len(args) > 2 {
				fmt.Fprintln(env.Stderr, "apex: help takes at most one command name")
				return core.ExitUsage
			}
			cmd, ok := lookupCommand(commands, args[1])
			if !ok {
				fmt.Fprintf(env.Stderr, "apex: unknown command %q\nRun 'apex help' to list available commands.\n", args[1])
				return core.ExitUsage
			}
			helpEnv := env
			helpEnv.Stderr = env.Stdout
			if err := cmd.Run(ctx, helpEnv, []string{"-h"}); err != nil {
				var status exitError
				if errors.As(err, &status) {
					return status.code
				}
				fmt.Fprintf(env.Stderr, "apex %s: %v\n", cmd.Name, err)
				return core.ExitCode(err)
			}
			return core.ExitOK
		}
		printRootUsage(env.Stdout, commands)
		return core.ExitOK
	}

	cmd, ok := lookupCommand(commands, args[0])
	if !ok {
		fmt.Fprintf(env.Stderr, "apex: unknown command %q\nRun 'apex help' to list available commands.\n", args[0])
		return core.ExitUsage
	}

	if err := cmd.Run(ctx, env, args[1:]); err != nil {
		var status exitError
		if errors.As(err, &status) {
			return status.code
		}
		fmt.Fprintf(env.Stderr, "apex %s: %v\n", cmd.Name, err)
		return core.ExitCode(err)
	}
	return core.ExitOK
}

func isHelpFlag(arg string) bool {
	return arg == "help" || arg == "-h" || arg == "--help"
}

func lookupCommand(commands []Command, name string) (Command, bool) {
	for _, cmd := range commands {
		if cmd.Name == name {
			return cmd, true
		}
	}
	return Command{}, false
}

func printRootUsage(w io.Writer, commands []Command) {
	fmt.Fprintln(w, "APEX-SkillBench: Test your AI Agent Skills. Measure what actually works.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  apex <command> [arguments]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, cmd := range commands {
		fmt.Fprintf(w, "  %-10s %s\n", cmd.Name, cmd.Summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run 'apex help <command>' or 'apex <command> -h' for command-specific help.")
}

// newFlagSet creates a FlagSet that reports errors and help to out.
func newFlagSet(name, usage string, out io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("apex "+name, flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() {
		fmt.Fprintf(out, "Usage: %s\n", usage)
	}
	return fs
}

// parseFlags parses command flags. It reports done=true when the user asked for
// help, in which case the command should return without doing any work.
func parseFlags(fs *flag.FlagSet, args []string) (done bool, err error) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, nil
		}
		return false, usagef("%v", err)
	}
	return false, nil
}

// usagef builds an error that maps to the usage exit status.
func usagef(format string, args ...any) error {
	return &core.Error{Code: core.CodeUsage, Message: fmt.Sprintf(format, args...)}
}
