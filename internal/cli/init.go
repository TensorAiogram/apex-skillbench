package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/apex-skillbench/apex-skillbench/internal/config"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

func initCommand() Command {
	const usage = "apex init [directory]"
	return Command{
		Name:    "init",
		Summary: "Create a .apex project directory with default configuration",
		Usage:   usage,
		Run: func(_ context.Context, env Env, args []string) error {
			fs := newFlagSet("init", usage, env.Stderr)
			if done, err := parseFlags(fs, args); done || err != nil {
				return err
			}
			if fs.NArg() > 1 {
				return usagef("init takes at most one directory argument")
			}

			target := env.WorkDir
			if fs.NArg() == 1 {
				target = fs.Arg(0)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(env.WorkDir, target)
			}
			return initProject(target, env.Stdout)
		},
	}
}

// initProject creates the .apex directory tree and default configuration inside
// projectDir. An existing configuration is never overwritten.
func initProject(projectDir string, out io.Writer) error {
	root := filepath.Join(projectDir, config.DirName)

	if err := os.MkdirAll(root, 0o755); err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot create " + root, Err: err}
	}

	cfgPath := filepath.Join(root, config.FileName)
	if err := config.Default().WriteNew(cfgPath); err != nil {
		return err
	}

	for _, dir := range config.Layout {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0o755); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot create " + path, Err: err}
		}
	}

	_, err := fmt.Fprintf(out, "Initialized APEX-SkillBench project in %s\n", root)
	return err
}
