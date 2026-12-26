package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"

	"github.com/apex-skillbench/apex-skillbench/internal/app"
	"github.com/apex-skillbench/apex-skillbench/internal/tui"
)

const tuiUsage = "apex tui"

func tuiCommand() Command {
	return Command{
		Name:    "tui",
		Summary: "Launch the interactive terminal UI",
		Usage:   tuiUsage,
		Run: func(ctx context.Context, env Env, args []string) error {
			for _, arg := range args {
				switch arg {
				case "-h", "--help":
					fmt.Fprintf(env.Stdout, "Usage: %s\n\nLaunch the interactive terminal UI in the current project directory.\n", tuiUsage)
					return nil
				default:
					if len(arg) > 0 && arg[0] == '-' {
						return usagef("unknown flag %q\nUsage: %s", arg, tuiUsage)
					}
					return usagef("unexpected argument %q\nUsage: %s", arg, tuiUsage)
				}
			}
			if !isInteractiveTerminal(env) {
				return fmt.Errorf("interactive terminal required: stdin and stdout must be connected to a TTY")
			}
			return launchTUI(ctx, env)
		},
	}
}

func isInteractiveTerminal(env Env) bool {
	in, inOK := env.Stdin.(*os.File)
	out, outOK := env.Stdout.(*os.File)
	if !inOK || !outOK || in == nil || out == nil {
		return false
	}
	return terminalFile(in) && terminalFile(out)
}

func terminalFile(f *os.File) bool {
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

func launchTUI(ctx context.Context, env Env) error {
	model := tui.New(tui.Options{
		Backend: newTUIBackend(env),
		Version: app.Current().Version,
	})
	program := tea.NewProgram(
		model,
		tea.WithAltScreen(),
		tea.WithContext(ctx),
		tea.WithInput(env.Stdin),
		tea.WithOutput(env.Stdout),
	)
	if _, err := program.Run(); err != nil {
		if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
			return nil
		}
		return err
	}
	return nil
}
