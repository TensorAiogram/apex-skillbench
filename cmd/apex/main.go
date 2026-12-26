// Command apex is the APEX-SkillBench command-line tool.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/apex-skillbench/apex-skillbench/internal/cli"
	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	workDir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "apex: cannot determine working directory:", err)
		return core.ExitFailure
	}

	return cli.Execute(ctx, os.Args[1:], cli.Env{
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		WorkDir: workDir,
	})
}
