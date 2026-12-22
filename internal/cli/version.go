package cli

import (
	"context"
	"fmt"

	"github.com/apex-skillbench/apex-skillbench/internal/app"
)

func versionCommand() Command {
	const usage = "apex version"
	return Command{
		Name:    "version",
		Summary: "Print the APEX-SkillBench version",
		Usage:   usage,
		Run: func(_ context.Context, env Env, args []string) error {
			fs := newFlagSet("version", usage, env.Stderr)
			if done, err := parseFlags(fs, args); done || err != nil {
				return err
			}
			if fs.NArg() != 0 {
				return usagef("version takes no arguments")
			}

			info := app.Current()
			_, err := fmt.Fprintf(env.Stdout, "apex %s (%s %s/%s)\n",
				info.Version, info.GoVersion, info.OS, info.Arch)
			return err
		},
	}
}
