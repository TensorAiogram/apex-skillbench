# APEX-SkillBench

> Test your AI Agent Skills. Measure what actually works.

APEX-SkillBench is an open-source developer tool for measuring whether AI Agent
Skills improve the performance of AI coding agents. It aims to replace anecdotal
claims with reproducible, objective, test-based measurements.

## Status

| Area | State |
|------|-------|
| `apex version`, `apex init` (Phase 2) | Verified by the maintainer on Debian 13: `go test`, `go vet`, `gofmt`, build |
| `apex skill validate`, `apex skill inspect` (Phase 3) | Implemented and tested in source. |
| `apex benchmark validate`, `apex benchmark inspect` (Phase 4A) | Implemented and tested in source. Validation only: nothing in a suite is executed. |
| `apex benchmark prepare`, `apex benchmark evaluate`, `apex benchmark recover` (Phase 4B) | Implemented and tested in source. Local workspace preparation, deterministic evaluation with explicit command authorization, exclusive run locking, and interrupted-run recovery. **Not a security sandbox.** |
| Scoring, reports, Python evaluator protocol, AI agent adapters | Not implemented |

No benchmark results are committed to this repository. Running `evaluate` creates
results locally under `.apex/runs/`.

## Architecture

- **Go core engine:** CLI, configuration, skill loading and validation, benchmark
  validation and inspection, and the local execution foundation (workspace
  preparation, run storage, and deterministic checks).
- **Python evaluation engine:** planned. Deterministic test results will always take
  precedence over any optional AI-assisted judgment.
- **Versioned JSON protocol:** planned, over stdin and stdout.

See [docs/skill-format.md](docs/skill-format.md) for the Skill format,
[docs/benchmark-format.md](docs/benchmark-format.md) for the benchmark schema, and
[docs/execution-engine.md](docs/execution-engine.md) for run preparation,
evaluation, storage, and command execution rules.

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

### Prepare a run

```sh
./bin/apex benchmark prepare benchmarks/examples/python-maintenance --task clean-report
./bin/apex benchmark prepare benchmarks/examples/python-maintenance --task clean-report --json
```

`prepare` validates the suite, copies the task's fixture into a new environment
under `.apex/runs/<run-id>/workspace/`, records a deterministic SHA-256 manifest and
a snapshot of the task, and leaves the run in `READY` state. It never executes any
benchmark command and never modifies the source fixture. Existing runs are not
overwritten.

`run.json` path fields are restricted to their expected canonical names
(`workspace`, `definition.json`, `manifest.json`, `results.json`, and
`trace.jsonl`). Tampered or unexpected relative subpaths are rejected.

### Evaluate a run

```sh
./bin/apex benchmark evaluate .apex/runs/<run-id>
./bin/apex benchmark evaluate .apex/runs/<run-id> --allow-commands
./bin/apex benchmark evaluate .apex/runs/<run-id> --allow-commands --json
```

`evaluate` verifies the run metadata, task snapshot, manifest, and workspace, then
runs the task's checks in order. If the task contains any `command` check, you
must pass `--allow-commands` explicitly; without it, evaluation is refused before
anything executes and the run stays `READY`. File-only tasks can be evaluated
without the flag.

`evaluate` acquires an exclusive OS lock on the run before moving it to
`EVALUATING` and holds it through execution and result persistence. A second
evaluator fails cleanly without modifying the run. The lock is released by the OS
on normal return, error, or process termination.

Command checks run directly with your user permissions, a minimal environment, and
a deterministic executable-resolution policy: bare program names come only from
fixed trusted directories (`/usr/local/bin`, `/usr/bin`, `/bin` on Unix;
`%SystemRoot%` system directories on Windows), not the inherited `PATH`. Use an
explicit absolute path for tools elsewhere. Commands have a timeout, bounded output
capture, and process-group termination on Unix on timeout or cancellation. **They
are not a security sandbox.** Review a suite before authorizing its commands.

**Command stdout and stderr are persisted in `results.json` and may contain secrets
or sensitive data.** Output limits are not secret redaction, and APEX does not
detect or redact secrets automatically.

`evaluate` exits 0 only when the evaluation is `COMPLETED` and every check passed.
It exits 1 for failed, skipped, timed-out, or errored checks, refused authorization,
lock conflicts, tampered runs, timeouts, cancellation, or I/O errors. Usage errors
exit 2.

### Recover an interrupted run

```sh
./bin/apex benchmark recover .apex/runs/<run-id>
./bin/apex benchmark recover .apex/runs/<run-id> --json
```

If a process dies while a run is `EVALUATING`, the OS lock is released but the run
remains `EVALUATING`. `evaluate` refuses to rerun it automatically. `recover`
acquires the same lock, records `evaluation_interrupted`, and moves the run to
`FAILED` without rerunning checks or deleting partial results or trace data. It
never returns a run to `READY`. See
[docs/execution-engine.md](docs/execution-engine.md) for check semantics, statuses,
the run lifecycle, storage layout, locking, recovery, executable resolution, and
limitations.

Two timeout ceilings are intentional: a benchmark task may declare
`timeout_seconds` from 1 to 3600 seconds, while `runner.timeout_seconds` in
`.apex/config.yaml` accepts 1 to 86400 seconds for tasks that omit their own
timeout. A task timeout overrides the configured runner timeout.

### What validation does and does not do

- It reads `suite.yaml` and checks the fixture directories, without following symlinks.
- It rejects unknown fields, so a misspelled key cannot silently change what is measured.
- It never runs the commands that a suite lists in its checks.
- A valid suite is well formed. It is not shown to be correct, fair, or safe to run.

### Not yet available

Scoring, aggregate reports, the Python evaluator protocol, AI agent adapters,
orchestration, scheduling, remote execution, and process isolation/sandboxing are
planned for later phases or explicitly out of scope for the current foundation.

## Security limitations

- APEX does not run Skill code during loading or validation, or during benchmark
  `validate`, `inspect`, and `prepare`.
- Symlinks are not followed for Skill loading, suite validation, fixture copying,
  or file-based checks.
- Benchmark `evaluate` runs `command` checks locally only when `--allow-commands`
  is passed explicitly. Execution is **not** a secure sandbox: commands have your
  user's filesystem, network, and process permissions. Review untrusted Skills and
  benchmarks before running them.
- Command stdout/stderr is stored in `results.json` and may contain secrets.
  Output limits are not redaction, and no automatic secret detection is provided.
- Unix timeout/cancellation kills the spawned process group; Windows uses
  `taskkill /T` with a direct-child fallback. Descendants that escape the process
  group/tree can survive; this is not process isolation.

Full details: [docs/security-model.md](docs/security-model.md), [docs/execution-engine.md](docs/execution-engine.md), and [SECURITY.md](SECURITY.md).

## Roadmap

1. CLI foundation and configuration (done)
2. Skill parsing and validation (done)
3. Benchmark format and validation (Phase 4A, done)
4. Deterministic local execution foundation with workspace preparation, run
   storage, timeouts, and explicit command authorization (Phase 4B, done)
5. Python evaluator and versioned protocol
6. Scoring, JSON and Markdown reports
7. Security foundation and documentation completion

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
The contributing guide is planned and not yet written.

## License

Apache License 2.0. See [LICENSE](LICENSE).
