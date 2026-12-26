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
| `apex experiment init`, `apex experiment validate`, `apex experiment inspect` (Phase 5B) | Implemented as a planning-only subsystem. Strictly validates experiment manifests, fingerprints conditions, expands trial plans, applies deterministic block randomization, and persists manifests, planning artifacts, and lifecycle state. It does not execute Agents or providers.
| Agent Adapter contract and OpenCode CLI adapter (Phase 4C.1) | Implemented and tested in source with deterministic fake-executable tests. `apex benchmark agent-run` runs one explicitly authorized OpenCode CLI session against `submission/`, with per-run OpenCode V2 profile permissions, optional Skill mounting, structured `agent-result.json`, and interrupted-agent recovery. **Not an OS sandbox.** Only the OpenCode CLI adapter is implemented. |
| Scoring, JSON/Markdown evaluation reports, and Skill comparisons (Phase 4C.2) | Implemented for existing deterministic checks and run artifacts. A comparison is factual and rejects incompatible runs. It is not a statistical significance test. |
| Python evaluator protocol, other agent adapters | Not implemented |

No benchmark results are committed to this repository. Running `evaluate` creates
results locally under `.apex/runs/`.

## Architecture

- **Go core engine:** CLI, configuration, skill loading and validation, benchmark
  validation and inspection, the local execution foundation (workspace
  preparation, run storage, and deterministic checks), the provider-neutral Agent
  Adapter contract, and the OpenCode CLI adapter.
- **Python evaluation engine:** planned. Deterministic test results will always take
  precedence over any optional AI-assisted judgment.
- **Versioned JSON protocol:** planned, over stdin and stdout.

See [docs/architecture.md](docs/architecture.md) for the implemented component
overview, [docs/skill-format.md](docs/skill-format.md) for the Skill format,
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
`benchmarks/examples/python-maintenance/`. An example Agent suite with an
`agent.prompt` task and fixture is in `benchmarks/examples/agent-fix/`.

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
benchmark command or AI agent and never modifies the source fixture. Existing runs
are not overwritten.

For a task with an `agent` block, `prepare` also creates an independent editable
`submission/` copy of the same fixture, verifies its manifest matches the
immutable `workspace/` copy, and records its initial content hash. `workspace/`
stays immutable and is re-verified after agent execution and before evaluation;
`submission/` is where the agent and then the evaluator work. Command-only tasks
without an `agent` block still get only `workspace/` and behave exactly as before.

`run.json` path fields are restricted to their expected canonical names
(`workspace`, `submission`, `definition.json`, `manifest.json`, `results.json`,
`agent-result.json`, and `trace.jsonl`). Tampered or unexpected relative subpaths
are rejected.

### Run an AI agent

```sh
./bin/apex benchmark prepare benchmarks/examples/agent-fix --task fix-greeting
./bin/apex benchmark agent-run .apex/runs/<run-id> --adapter opencode --allow-agent-execution
./bin/apex benchmark agent-run .apex/runs/<run-id> --adapter opencode --allow-agent-execution \
  --model provider/model --agent apex-benchmark --skill ./skills/example-skill \
  --opencode-bin /path/to/opencode --json
```

`agent-run` is only for tasks that define `agent.prompt`. It requires
`--allow-agent-execution`; without the flag it refuses before acquiring the run
lock, invoking the adapter, or writing artifacts. It acquires the same exclusive
run lock used by `evaluate` and `recover`, refuses command-only tasks, already-run
or interrupted runs, modified workspaces/submissions, and invalid Skill mounts,
and never automatically reruns an agent. It runs the adapter once against
`submission/`, persists a versioned `agent-result.json`, and records an explicit
`AgentState` (`running`, `completed`, `failed`, `timed_out`, or `cancelled`)
separate from the existing run lifecycle states.

Optional Skills are first validated through the existing Skill system, then
copied into `submission/.opencode/skills/<skill-id>/` with references, scripts,
and assets preserved. Symlinks, special files, duplicate/conflicting IDs, unsafe
destinations, and Skills located inside the submission are rejected. Each
Skill hash is persisted after a complete copy and verification. The result
separates `supplied` and `available` (APEX mount facts), `discovered` (only when
a verified Skill tool event shows discovery), and `invocation` (only when a
verified completed Skill tool event shows actual invocation). Missing discovery
or invocation evidence remains unknown; mounting alone is not evidence that the
agent loaded a Skill.

The OpenCode adapter currently accepts **only OpenCode v2.6.7**, the release
probed for this policy. It inspects `opencode run --help` and fails closed if
`--format json`, `--agent`, a requested `--model`, or `--standalone` is missing.
It invokes `opencode run --format json --agent <per-run-profile> --standalone
[--model <model>] -- <prompt>` with an argv array, no shell, bounded output,
timeout/cancellation, and process-group cleanup. Requested/resolved model,
session ID, exit status, timestamps, final response (bounded to 64 KiB and marked
truncated), errors, Skills, and optional usage/cost are persisted only when
measured or observed. Usage requires balanced `step_start`/`step_finish` events
and complete, overflow-safe metrics for every step. A cost of `0` is an observed
zero; missing, null, malformed, or incomplete cost is unavailable and omitted.

Each execution gets a private temporary `HOME`, `USERPROFILE`, XDG config/data/
cache/state/runtime directories, Windows app-data paths, and temp directory.
`OPENCODE_CONFIG` points to the generated profile and `OPENCODE_CONFIG_DIR`
points to a private config root. The host HOME/XDG directories and credential
stores are not copied or passed; only explicitly allowlisted provider credential
and endpoint variables are forwarded. APEX does not write these variables to
run metadata, traces, or `agent-result.json`. Temporary state is removed after
the subprocess exits, including failures and cancellation. The installed CLI's
`debug paths` output was checked with private HOME/XDG values. Since system-level
OpenCode sources cannot be disabled reliably, execution refuses if a known
system config location (including `/etc/opencode` on Linux) exists. It also fails
closed if ambient instruction or Skill roots are found above the submission.
Case-insensitive `AGENTS.md` and `CLAUDE.md` files anywhere in the submission,
unlisted `.agents/skills`/`.claude/skills`, legacy `.opencode/skill`, or other
plugin/instruction roots are refused. Scanning does not follow symlinks and
fails closed on symlinks, special files, and unreadable paths; nothing is
silently removed or rewritten.

The per-run profile is configured to deny all actions by default, allow only
`read` and `edit` for the project, deny `glob` and `grep` because their
permission resources do not reliably constrain returned file paths, and deny
shell, web, subagents, external directories, traversal/absolute paths, the
legacy `.opencode/skill` tree, and unlisted Skills. It allows only explicitly
supplied Skill IDs; OpenCode maps write/patch tools to its `edit` action. Profile
serialization and installed-CLI `debug paths`/`debug agents` checks confirm
profile loading only; they do not prove runtime tool-operation enforcement.
`--auto` is never passed.

**Agent execution is not an OS sandbox.** OpenCode interprets the profile; the
process still runs with the current user's filesystem, network, and process
permissions. APEX's environment isolation and source checks reduce ambient
configuration and
instruction exposure but do not prevent arbitrary process side effects or defeat
a malicious/modified CLI or permission bug. Review the
task, fixture, and Skills before authorization. Final responses and errors are
bounded and best-effort scrubbed, not guaranteed secret detection.

`agent-result.json` is SHA-256 hashed over its exact persisted bytes, and that
hash is stored in `run.json` with the adapter/status/Skill metadata. Loads verify
the hash and cross-check those fields. This detects accidental or straightforward
artifact edits; it is not cryptographic provenance against a local user able to
rewrite both the result and `run.json`.

### Evaluate and compare runs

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

After evaluation, derive or inspect a versioned evidence report:

```sh
./bin/apex benchmark evaluation inspect .apex/runs/<run-id> --json
./bin/apex benchmark report .apex/runs/<run-id> --markdown
./bin/apex benchmark report .apex/runs/<run-id> --json
./bin/apex benchmark compare <baseline-run-id> <skill-enabled-run-id> --json
./bin/apex benchmark comparison inspect <comparison-id> --markdown
```

These commands are read-only: they do not rerun checks or invoke an Agent. Reports
record only available measurements. Missing token/cost/runtime data stays
unavailable; it is never converted to zero. A comparison rejects incompatible
benchmark hashes, fixture hashes, Agent/model identities, incomplete runs, missing
Skill evidence, and repeated use of the same run. One low-sample pair does not
establish statistical significance.

### Inspect persisted runs and analytics

```sh
./bin/apex benchmark runs --json --sort-by created_at --order desc --limit 20
./bin/apex benchmark run show <run-id> --json
./bin/apex benchmark comparisons --json --sort-by created_at --order desc
./bin/apex benchmark comparison show <comparison-id> --json
./bin/apex benchmark summary --json --since 2026-01-01T00:00:00Z
./bin/apex benchmark run diff <baseline-run-id> <candidate-run-id> --json
./bin/apex benchmark trends --json --since 2026-01-01T00:00:00Z --limit 100
```

These commands read existing `.apex/runs` and `.apex/comparisons` artifacts only.
They reject missing or corrupt artifacts, preserve unavailable metric values, and
do not execute benchmarks or Agents. Time windows use inclusive RFC3339 boundaries
and timezone-normalized comparisons. Run inventories support ID and timestamp
ordering; summaries and trends keep metric configurations separate and do not infer
statistical significance or improvement direction.

For an Agent task, `evaluate` always verifies the immutable `workspace/` fixture,
then requires a completed successful `AgentState` and a valid `agent-result.json`
with status `completed` before evaluating checks against `submission/`. Missing,
failed, timed-out, cancelled, interrupted, or tampered agent executions are
refused with no automatic rerun. Command checks in an Agent task still require
`--allow-commands`.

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
never returns a run to `READY`.

If a process dies during an Agent run, `run.json` remains in `READY` lifecycle
state with `AgentState` `running` and the OS lock released. `agent-run` and
`evaluate` detect the interrupted agent state and refuse automatically. `recover`
takes the same lock, records `agent_execution_interrupted` in the agent state and
run errors, moves the run to `FAILED`, and preserves partial `submission/` files,
any partial `agent-result.json`, and existing trace data. A corrupt trace is
preserved and a `recovery_trace_error` is recorded. See
[docs/execution-engine.md](docs/execution-engine.md) for check semantics, statuses,
the run lifecycle, storage layout, locking, recovery, executable resolution,
agent execution, and limitations.

Two timeout ceilings are intentional: a benchmark task may declare
`timeout_seconds` from 1 to 3600 seconds, while `runner.timeout_seconds` in
`.apex/config.yaml` accepts 1 to 86400 seconds for tasks that omit their own
timeout. A task timeout overrides the configured runner timeout.

### What validation does and does not do

- It reads `suite.yaml` and checks the fixture directories, without following symlinks.
- It rejects unknown fields, so a misspelled key cannot silently change what is measured.
- It never runs the commands that a suite lists in its checks.
- A valid suite is well formed. It is not shown to be correct, fair, or safe to run.

### Plan reproducible experiments

```sh
./bin/apex experiment init experiments/example.yaml
./bin/apex experiment validate experiments/example.yaml --json
./bin/apex experiment inspect <experiment-id> --json
```

Phase 5B is planning-only. It does not execute benchmarks or Agents, create runs,
contact providers, or perform statistical analysis. The persisted experiment store
is intended for trusted local users and filesystems; readers are unsynchronized and
verification is fail-closed rather than a hostile-local-process defense. The format
and persisted layout are documented in
[docs/experiment-format.md](docs/experiment-format.md).

### Not yet available

Only the OpenCode CLI agent adapter is implemented; other providers and adapters
are not. The Python evaluator protocol, remote execution, process isolation, and
native strict-isolation runtime enforcement are not implemented. Existing summary
and trend commands report persisted observations; they do not add statistical
significance or improvement/regression scoring. G0 approvals remain open, and G1,
T5a, T5b, and S4 remain unauthorized.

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
- Benchmark `agent-run` requires `--allow-agent-execution` and currently
  supports only the probed OpenCode v2.6.7 CLI. It runs with the current user's
  process permissions and is **not** an OS sandbox. Its profile is configured
  to deny glob/grep, shell, web, subagents, external directories, and unlisted
  Skills. The installed-CLI probe checks profile loading, not tool-operation
  enforcement. A private temporary HOME/XDG/app-data environment prevents
  ordinary global config/auth discovery;
  known system configs and ambient ancestor instruction/Skill sources cause
  refusal. Provider credentials pass only through an explicit allowlist. Agent
  output is bounded and best-effort redacted, not guaranteed secret detection.
  The result hash detects straightforward artifact edits but is not a signature
  against a local user who can rewrite run metadata too.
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
5. Provider-neutral Agent Adapter foundation and OpenCode CLI integration
   (Phase 4C.1, done; not OS-sandboxed)
6. Python evaluator and versioned protocol
7. Scoring, JSON and Markdown reports
8. Security foundation and documentation completion

## Tests

Run the Go test suite and static checks:

```sh
go test -count=1 ./...
go vet ./...
gofmt -l .
```

Race tests are supported for repository validation:

```sh
go test -race -count=1 ./...
```

## Source releases

Release artifacts are reproducible build outputs for review, not evidence of native
runtime support on every target. Linux amd64 has native runtime verification;
Windows amd64 and Darwin cross-build targets require native validation before they
should be described as runtime-supported.

For source-release binaries, download the matching artifact and `SHA256SUMS`, then
verify it locally:

```sh
sha256sum -c SHA256SUMS
```

Linux amd64 has native runtime verification. Windows amd64 and Darwin amd64/arm64
artifacts are cross-build verified only until native runtime tests are performed.
See [docs/releasing.md](docs/releasing.md) for build, checksum, download, and manual
GitHub release instructions. Maintainers may run `make release VERSION=0.1.0`; that
creates files under `dist/` but does not publish or tag anything.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development and test workflow.
This repository does not claim a security-sandbox or native strict-isolation
implementation until the corresponding evidence and approvals exist.

## License

Apache License 2.0. See [LICENSE](LICENSE).
