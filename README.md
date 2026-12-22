# APEX-SkillBench

> Test your AI Agent Skills. Measure what actually works.

APEX-SkillBench is an open-source developer tool for measuring whether AI Agent
Skills improve the performance of AI coding agents. It aims to replace anecdotal
claims with reproducible, objective, test-based measurements.

## Status

| Area | State |
|------|-------|
| `apex version`, `apex init` (Phase 2) | Verified by the maintainer on Debian 13: `go test`, `go vet`, `gofmt`, build |
| `apex skill validate`, `apex skill inspect` (Phase 3) | Implemented and tested in source. **Not yet compiled or run.** |
| `apex benchmark validate`, `apex benchmark inspect` (Phase 4A) | Implemented and tested in source. **Not yet compiled or run.** Validation only: nothing in a suite is executed. |
| Benchmark execution, runner, evaluators, scoring, reports, Python protocol | Not implemented |

Nothing in this README describes a benchmark result. No results exist yet.

## Architecture

- **Go core engine:** CLI, configuration, skill loading and validation, and (planned)
  benchmark orchestration and reporting.
- **Python evaluation engine:** planned. Deterministic test results will always take
  precedence over any optional AI-assisted judgment.
- **Versioned JSON protocol:** planned, over stdin and stdout.

See [docs/architecture.md](docs/architecture.md) when it exists, and
[docs/skill-format.md](docs/skill-format.md) for the Skill format.

## Build

Requires Go 1.22 or later (developed against Go 1.24.4 compatibility).

```sh
go mod tidy
go build -o bin/apex ./cmd/apex
```

## Quickstart

```sh
./bin/apex version
./bin/apex init
```

`apex init` creates `.apex/config.yaml` and the `skills`, `benchmarks`, `runs` and
`cache` directories. It refuses to overwrite an existing configuration.

## Skill usage

A Skill is a directory whose entry point is `SKILL.md`:

```text
pdf-summarizer/
├── SKILL.md
└── references/
    └── style-guide.md
```

`SKILL.md` starts with a YAML frontmatter block:

```markdown
---
name: pdf-summarizer
description: Summarizes PDF documents into short bullet points. Use when the user asks for a summary of a PDF.
---

Read the PDF, identify the main sections, then produce five bullet points.
```

### Validate

```sh
./bin/apex skill validate ./pdf-summarizer
./bin/apex skill validate --json ./pdf-summarizer
```

Validation prints a summary of errors and warnings. Exit codes:

| Code | Meaning |
|------|---------|
| 0 | valid, or valid with warnings |
| 1 | invalid, or the path cannot be read |
| 2 | usage error (for example, a missing path) |

A passing validation checks format and structure only. It does not show that a
Skill is safe to run. See [docs/security-model.md](docs/security-model.md).

### Inspect

```sh
./bin/apex skill inspect ./pdf-summarizer
```

Shows the name, description, optional metadata, content hash (SHA-256), the
files in the directory, and the validation summary. `--json` is available here
too. Inspection never executes any file in the Skill.

### Content hash

The content hash covers every file and symlink in the Skill directory. It does not
depend on the location of the directory or on timestamps, so the same content gives
the same hash on any machine. The exact algorithm is defined in
[docs/skill-format.md](docs/skill-format.md#content-hash).

## Benchmark suites

A benchmark suite is a directory with a `suite.yaml` file and optional fixture
directories. The format is documented in [docs/benchmark-format.md](docs/benchmark-format.md).

An example suite with three Python maintenance tasks is in
`benchmarks/examples/python-maintenance/`.

### Validate a suite

```sh
./bin/apex benchmark validate benchmarks/examples/python-maintenance
./bin/apex benchmark validate --json benchmarks/examples/python-maintenance
```

Exit codes are the same as for `apex skill validate`: 0 for valid or valid with
warnings, 1 for invalid, 2 for a usage error.

### Inspect a suite

```sh
./bin/apex benchmark inspect benchmarks/examples/python-maintenance
```

Shows the suite identifier, version, and tasks, followed by the validation summary.

### What validation does and does not do

- It reads `suite.yaml` and checks the fixture directories, without following symlinks.
- It rejects unknown fields, so a misspelled key cannot silently change what is measured.
- It never runs the commands that a suite lists in its checks.
- A valid suite is well formed. It is not shown to be correct, fair, or safe to run.

### Not yet available

Running benchmarks, scoring, reports, and any AI-assisted evaluation are planned for
later phases. No benchmark results exist yet.

## Security limitations

- APEX does not run Skill code during loading or validation.
- Symlinks are not followed, and symlinks that escape the Skill directory are rejected.
- Local command execution, planned for the benchmark runner, will **not** be a secure
  sandbox. Review untrusted Skills and benchmarks before running them.

Full details: [docs/security-model.md](docs/security-model.md) and [SECURITY.md](SECURITY.md).

## Roadmap

1. CLI foundation and configuration (done)
2. Skill parsing and validation (this phase, pending local verification)
3. Benchmark format and validation (Phase 4A, pending local verification)
4. Deterministic local runner with timeouts
5. Python evaluator and versioned protocol
6. JSON and Markdown reports
7. Security foundation and documentation completion

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
The contributing guide is planned and not yet written.

## License

Apache License 2.0. See [LICENSE](LICENSE).
