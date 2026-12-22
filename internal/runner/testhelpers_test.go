package runner

import "github.com/apex-skillbench/apex-skillbench/internal/benchmark"

func benchmarkCheckCommand(argv ...string) benchmark.Check {
	return benchmark.Check{Type: benchmark.CheckCommand, Argv: argv}
}
