# Execution engine (Phase 4B and Phase 4C.1 foundation)

Status: implemented for local workspace preparation and deterministic evaluation,
exclusive run locking, interrupted-run recovery, process-group timeout
termination, bounded trace storage, predictable executable resolution, the
provider-neutral Agent Adapter contract, and the OpenCode CLI adapter. It does not
include scoring, reports, scheduling, the Python evaluator protocol, OS
sandboxing, or adapters other than OpenCode.

**Local command checks and authorized Agent execution are not a security
sandbox.** They run with the full permissions of the current user and must be
explicitly authorized. See [Security limitations](#security-limitations).

## Overview

The execution foundation turns one validated benchmark task into a versioned run:

1. `apex benchmark prepare` validates the suite, copies the task fixture into a
   new workspace, records a deterministic manifest and task snapshot, and creates
   a `READY` run. For tasks with an `agent` block it also creates an independent
   editable `submission/` copy and verifies it matches the immutable fixture
   workspace. Preparation never executes a benchmark command or AI agent.
2. For an Agent task, `apex benchmark agent-run` is an explicit, separately
   authorized step. It acquires the same run lock, validates the run and mounted
   Skills, runs one provider-neutral Agent Adapter against `submission/`, writes
   `agent-result.json`, and records a terminal `AgentState`. It never runs an
   agent automatically and never reruns one.
3. `apex benchmark evaluate` verifies the stored run and immutable workspace,
   acquires the same exclusive OS lock, requires an Agent task to have completed
   successfully, then evaluates the task's checks in order against `submission/`
   for Agent tasks or `workspace/` for command-only tasks. Command checks require
   `--allow-commands`.
4. Results and an ordered trace are written to the run directory, and the run
   moves to a terminal lifecycle state.
5. If a process dies while the run is `EVALUATING`, or while an Agent execution
   is running, `apex benchmark recover` explicitly closes it out as `FAILED`
   without rerunning checks or the agent.

Runs are stored on the local filesystem under `.apex/runs/<run-id>/`. The schema
definition stays in [benchmark-format.md](benchmark-format.md); runs snapshot that
schema rather than defining a second benchmark format.

## CLI

```sh
apex benchmark prepare <suite-path> --task <task-id> [--json]
apex benchmark agent-run <run-path> --adapter opencode --allow-agent-execution [--model <model>] [--agent <profile>] [--skill <skill-dir>]... [--opencode-bin <path>] [--json]
apex benchmark evaluate <run-path> [--allow-commands] [--json]
apex benchmark recover <run-path> [--json]
```

`prepare` prints the run ID, status, suite and task identifiers, run path,
workspace path, submission path when the task defines an `agent` block, manifest
hash, and workspace file count and size. `--json` prints the `run.json` document.

`agent-run` accepts a run directory or the path to its `run.json`, requires the
`--adapter opencode` selection, and requires `--allow-agent-execution`. Without
that flag it refuses before acquiring the lock or invoking an adapter. Optional
`--model` is passed to OpenCode, optional `--agent` selects the OpenCode agent
profile name (default `apex-benchmark`), repeatable `--skill` mounts validated
Skill directories, and `--opencode-bin` overrides executable lookup. When
authorized, a warning is written to standard error explaining that local Agent
execution is not OS-sandboxed. Text output shows run and adapter identity, agent
status, requested/resolved model when known, session ID when available, exit
code, timestamps, Skills, usage when reliably measured, final response if any,
and error information. `--json` prints the `agent-result.json` document. A
non-completed agent result exits 1 after persisting the structured result.

`evaluate` accepts a run directory or the path to its `run.json`. It prints each
check's status, duration, exit code when present, and a summary. `--json` prints
the `results.json` document. When `--allow-commands` is passed, a warning is
written to standard error explaining that command execution is not sandboxed.

`recover` accepts a run directory or the path to its `run.json`. It requires the
run to be in `EVALUATING` state, or a `READY` run whose Agent execution state is
still `running`, and refuses while another evaluator or agent holds the run's
lock. It transitions the interrupted run to `FAILED`, records the stable error
code `evaluation_interrupted` or `agent_execution_interrupted`, and prints the
result. `--json` prints the updated `run.json` document. Recovery never runs
checks, never reruns an agent, never returns the run to `READY`, and never
deletes or overwrites existing `results.json`, `agent-result.json`, partial
`submission/` files, or `trace.jsonl` data.

Exit codes:

| Code | Meaning |
|------|---------|
| 0 | `prepare` created a `READY` run; `agent-run` completed an Agent execution; `recover` closed an interrupted run; or `evaluate` finished `COMPLETED` with every check `passed` |
| 1 | validation, task lookup, verification, authorization, lock conflict, interrupted run, Agent failure/timeout/cancellation, I/O, timeout, cancellation, or check failure/error |
| 2 | usage error, such as a missing path, missing `--task`, missing `--adapter`, missing `--allow-agent-execution`, or unknown flag |

`prepare` loads `.apex/config.yaml` from the working directory when present and
otherwise uses the default configuration. The saved run records the task timeout
(or the configured runner timeout) and the configured output limit.

## Run directory layout

Paths stored inside `run.json` are relative to the run directory. Run metadata
validates each path field against its expected canonical name:
`workspace` for the workspace directory, `submission` for an Agent submission
directory, `manifest.json` for manifests, `definition.json` for the task
snapshot, `results.json` for results, `agent-result.json` for Agent results, and
`trace.jsonl` for the trace. Syntactically safe but unexpected subpaths,
absolute paths, and traversal paths are rejected, so no path derived from
`run.json` can escape or redirect an operation outside the run directory.

```text
.apex/runs/<run-id>/
├── run.json          # versioned lifecycle, agent state, and run metadata
├── definition.json   # snapshot of the task, including checks and agent.prompt
├── manifest.json     # deterministic fixture/workspace manifest
├── trace.jsonl       # ordered append-only lifecycle, agent, and check events
├── workspace/        # immutable independent copy of the fixture, or empty
├── submission/       # Agent tasks only: editable fixture copy and mounted Skills
├── agent-result.json # Agent tasks only: versioned structured Agent result
├── results.json      # created only by evaluate
└── .evaluation.lock  # OS lock shared by agent-run, evaluate, and recover
```

JSON files include a `schema_version` field. Reads use strict decoding: unknown
fields, malformed JSON, and trailing data are rejected. `run.json`,
`definition.json`, `manifest.json`, `agent-result.json`, and `results.json` are
written through a temporary file in the same directory followed by an atomic
rename. `agent-result.json` reads are bounded to 4 MiB. For an Agent execution,
OpenCode also receives a temporary minimal `.git` directory marker inside
`submission/` so it resolves the project root to the submission; the marker is
removed after the run. It is not created while existing `.git`/`.hg` metadata is
present; that case fails closed as `isolation_unenforceable`.

`trace.jsonl` contains one JSON object per line with a contiguous `sequence`
starting at 1 and a timestamp. It records lifecycle transitions, workspace
preparation totals, per-check status/duration/exit code, and Agent start/finish
events with adapter ID, agent status, error code, duration, and exit code. It
deliberately does not record command arguments, environment variables, stdout,
stderr, agent prompts, final responses, or Skill content. Trace resources are
bounded: at most 16 MiB total, at most 10,000 events, and at most 1 MiB per line.
Oversized traces are rejected before unbounded memory allocation, while strict
JSON decoding and sequential sequence validation are preserved.

**Captured command stdout and stderr are persisted in `results.json`.** Because
they are part of the check outcome, they may contain secrets or sensitive data
that a command or its tools print. Output limits bound how much is stored; they
are **not** secret redaction, and APEX does not scan, redact, or automatically
detect secrets in output, arguments, environment, or created files. Do not
authorize commands whose output should not be persisted.

## Run lifecycle and exclusive evaluation

```text
PENDING ──▶ PREPARING ──▶ READY ──▶ EVALUATING ──▶ COMPLETED
   │             │           │            ├────────▶ FAILED
   │             ├──▶ FAILED ├──▶ FAILED  ├────────▶ TIMED_OUT
   └──▶ CANCELLED└──▶ CANCELLED└─▶ CANCELLED └──────▶ CANCELLED
```

| State | Meaning |
|-------|---------|
| `PENDING` | Run record created; no preparation work started. |
| `PREPARING` | Suite resolved and fixture copy in progress. |
| `READY` | Workspace, manifest, and task snapshot are complete and verified. |
| `EVALUATING` | An evaluator holds the run lock and checks are running. |
| `COMPLETED` | Evaluation finished; every check completed as `passed`, `failed`, or intentionally skipped. Assertion failures alone do not fail the run. |
| `FAILED` | Preparation or evaluation failed because of an execution error, invalid run data, storage failure, or explicit recovery of an interrupted evaluation. |
| `TIMED_OUT` | The task timeout expired or a command check timed out. |
| `CANCELLED` | The caller's context was cancelled before evaluation finished. |

`COMPLETED`, `FAILED`, `TIMED_OUT`, and `CANCELLED` are terminal and cannot
transition again. Only the transitions shown above are accepted.

Agent execution state is kept separately in `run.AgentState` so these existing
lifecycle states and transitions do not change. A prepared Agent task remains
`READY` in the lifecycle while its agent execution moves through `running`,
`completed`, `failed`, `timed_out`, or `cancelled`. A successful Agent execution
leaves lifecycle status `READY` and Agent state `completed`, ready for explicit
evaluation. An interrupted or aborted agent execution is closed with lifecycle
`READY -> FAILED` only by explicit recovery; failed adapter outcomes still persist
Agent state `failed` with lifecycle `READY`, and evaluation refuses them without
rerunning the agent. `Run.AgentState` records adapter ID and detected version,
start time, completion time, result file name, exact result-byte SHA-256
(`result_sha256`), successfully mounted Skill identities/hashes, and a structured
error when present; `Run.Skills` (and the legacy single `Run.Skill`) record the
same mounted set. On interrupted mounting, only Skills whose full copy and hash
verification completed are recorded.

During preparation, the run is held in memory and traced through `PENDING` and
`PREPARING`; a complete run is persisted as `READY`. If preparation fails, the
newly created run directory is removed. Existing run directories are never
overwritten. If explicit or generated run ID creation collides with an existing
directory, preparation fails or retries with a new ID and leaves the existing run
untouched.

`evaluate` requires a `READY` run with no existing `results.json`. A terminal or
already-evaluated run is never re-evaluated in place.

The exclusive, non-blocking OS lock on `.evaluation.lock` inside the run
directory is shared by `agent-run`, `evaluate`, and `recover`. `evaluate`
acquires it before transitioning `READY` to `EVALUATING` and holds it through
check execution, result persistence, trace persistence, and the final state
write. `agent-run` acquires the same lock before persisting Agent running state
and holds it through adapter execution, result persistence, and the final state
write. On Unix this uses `flock(LOCK_EX|LOCK_NB)`; on Windows it uses
`LockFileEx` with exclusive and fail-immediately flags. The lock is released when
the file descriptor is closed or the process exits, including a crash, so a stale
lock file does not keep the run locked. The lock file itself may remain on disk.
Other platforms have no supported exclusive lock implementation: `agent-run`,
`evaluate`, and `recover` fail closed with `ErrLockUnsupported` and never
proceed without a lock.

A second operation that cannot acquire the lock fails with a lock-conflict error
without changing `run.json`, `results.json`, `agent-result.json`, or
`trace.jsonl`. The lock is released on normal completion and on errors; no
partial evaluation or Agent execution is retried automatically.

### Interrupted evaluation and Agent recovery

If a process crashes after writing `EVALUATING`, the OS releases its lock. A
subsequent `evaluate` detects an `EVALUATING` run with no active lock holder,
refuses to rerun checks, and reports that the run was interrupted. It never
transitions the run back to `READY` or silently reruns command checks.

If a process crashes during Agent execution, the lifecycle remains `READY` while
`run.json` has `agent_state.status` `running`, and the OS releases the lock.
`agent-run` acquires the lock, sees the persisted running state, refuses with
`ErrAgentAlreadyRun` wrapping `ErrAgentInterrupted`, and directs the user to
`apex benchmark recover`; it never reruns the adapter. `evaluate` likewise
detects the interrupted state and refuses: if an active agent still holds the
lock it reports a lock conflict; once it acquires the lock and sees `running` it
returns `ErrAgentNotCompleted` wrapping `ErrAgentInterrupted`.

Recovery is explicit:

```sh
apex benchmark recover .apex/runs/<run-id>
```

`recover` takes the same exclusive lock and reloads the run. For an
`EVALUATING` run it transitions to `FAILED` with an `evaluation_interrupted` run
error. For a `READY` run whose Agent state is still `running`, it appends
`agent_finished` (status `failed`, error code `agent_execution_interrupted`) and
a `READY -> FAILED` lifecycle transition when the trace is valid, marks the
agent state `failed` with the same error code and a completion timestamp, moves
the run to `FAILED`, and records `agent_execution_interrupted` in run errors.
Partial `submission/` files, any partial `agent-result.json`, and existing trace
bytes are preserved; recovery never deletes or overwrites them and never relaunches
the agent. If the existing trace is corrupt or oversized, it is preserved
untouched and a `recovery_trace_error` is recorded in `run.json` instead.
Recovery refuses while another operation holds the lock and refuses runs in any
state other than an interrupted evaluation or interrupted agent execution.

## Agent execution (Phase 4C.1)

### Agent task workflow

An Agent task is a task with a non-empty `agent.prompt` in the suite (see
[benchmark-format.md](benchmark-format.md#agent-tasks)). `prepare` snapshots the
task, creates `workspace/` from the fixture, creates a separate `submission/`
copy from the same fixture, verifies both manifests agree, and records
`submission` metadata including the initial manifest hash. Command-only tasks
never get `submission/`, an `agent_result` file name, or Agent state, and their
prepare/evaluate behavior is unchanged.

`apex benchmark agent-run <run-path> --adapter opencode --allow-agent-execution`
is the only way to execute a task's Agent prompt. The sequence is:

1. Explicit authorization and a valid adapter identity are required. The CLI
   accepts only `--adapter opencode` and refuses unsupported adapters and missing
   `--allow-agent-execution` before touching the run.
2. Acquire the shared exclusive run lock. Refuse if the run is not `READY`; if
   `AgentState` already exists (including an interrupted `running` state); or if
   `agent-result.json` already exists. There is no automatic rerun or reset.
3. Load the task snapshot and require `agent.prompt` plus `submission/` metadata.
   Verify the immutable `workspace/` against the fixture manifest and verify the
   initial `submission/` still equals the prepared fixture copy; refuse modified
   workspaces or submissions before any agent runs.
4. Validate all supplied `--skill` directories and their destinations before
   changing run state. Refused mounts include fs errors, invalid Skills, symlinks
   anywhere in a Skill, special files, duplicate Skill IDs, a Skill source inside
   `submission/`, non-directory/ symlinked destination components, and an existing
   conflicting destination Skill directory.
5. Persist `AgentState` `running` (adapter ID, start time, result file name,
   Skill identities) and append `agent_started` to the trace.
6. Mount validated Skills into `submission/.opencode/skills/<id>/`, call the
   adapter with the saved prompt, `submission/` as working directory, optional
   model and agent profile name, bound Skill refs, and the run's output limit.
   The adapter is bounded by the run's task timeout (or configured runner timeout
   when the task omits one) and the caller's context cancellation.
7. Normalize and strictly validate the adapter result, re-verify the immutable
   `workspace/` fixture, write `agent-result.json`, record terminal `AgentState`,
   and append `agent_finished`. A failed adapter outcome is still persisted as a
   structured failure rather than discarded. A workspace fixture change records
   `fixture_integrity_error` and fails the result. An invalid adapter result
   records `invalid_adapter_result`; a returned adapter error records
   `adapter_error`; a Skill mount failure records `skill_mount_failed`; a trace
   append failure records `trace_error`. Terminal state is saved even when the
   trace append fails so the run cannot appear to be stuck running.

Evaluation of an Agent task is gated by this state. `evaluate` always verifies
the immutable `workspace/` first, then requires `AgentState` `completed` and a
valid `agent-result.json` whose status is `completed`. A missing,
`running`/interrupted, `failed`, `timed_out`, or `cancelled` Agent state is
refused with `ErrAgentNotCompleted` (running after lock acquisition also wraps
`ErrAgentInterrupted`) before the lifecycle changes or checks execute. `evaluate`
never reruns an agent automatically. Once admitted, checks execute with
`submission/` as the working directory (for file checks and command checks)
instead of `workspace/`. Existing command authorization still applies: any
`command` check in the task, including an Agent task, requires
`--allow-commands`.

### Provider-neutral Agent Adapter contract

The `internal/agent` package defines the typed contract; provider-specific code
lives outside it. An adapter implements `ID()`, `Capabilities()`, and
`Run(context.Context, Request) (Result, error)`.

- `Request` carries the prompt, absolute working directory, optional model and
  agent profile name, bound Skill references (ID and content hash), and maximum
  output bytes. The runner always passes the validated submission directory.
- `Result` is versioned (`schema_version: 1`) and bounded. It records adapter
  identity and detected version, capabilities, execution status (`completed`,
  `failed`, `timed_out`, or `cancelled`), requested model, resolved model when
  actually known, session ID when available, start/completion timestamps, exit
  code when a process reported one, final response (up to 64 KiB, with a
  truncation flag), Skills with separate supplied/available/discovered/invoked
  evidence, optional usage, and exactly one error for non-completed statuses.
  Discovery is absent when the adapter exposes no verified discovery event;
  invocation requires verified completed tool evidence.
- `Usage` contains input/output token counts and optional reasoning, cache
  read/write, and USD cost. Fields that were not reliably measured are omitted;
  APEX never estimates, backfills, or fabricates unavailable measurements.
- Adapter `Run` returns execution failures inside a structured `Result`; a
  non-nil Go error is treated by the runner as an adapter implementation failure
  (`adapter_error`) and persisted as such after sanitization.
- Result validation enforces identifiers, snake_case error codes, bounded
  messages (2 KiB) and final response (64 KiB), safe session/model/version text,
  non-negative finite usage/cost, no error on `completed`, and an error on every
  non-completed result. `agent-result.json` is strict-decoded and bounded to
  4 MiB. Its exact persisted bytes are SHA-256 hashed into
  `AgentState.result_sha256`; loads verify the hash and adapter ID/version,
  status, and mounted Skill identities against `run.json`. This detects
  accidental or straightforward edits, not a local actor who can rewrite both
  files and recompute the hash.

### OpenCode CLI adapter

The only implemented adapter (`adapter.id = "opencode"`) invokes an installed
OpenCode CLI with an argv array and no shell. It currently accepts **only
OpenCode `v2.6.7`**, the exact version whose CLI features and policy behavior were
probed; any other version returns `unsupported_version` until separately
verified. `--opencode-bin` or `Options.Binary` selects the executable; an
absolute or relative path, a bare name looked up via `exec.LookPath`, and a
regular executable at `~/.opencode/bin/<name>` (`.exe` on Windows) are
supported. A missing or non-executable binary fails with `adapter_unavailable`.
The adapter runs `opencode --version` and then inspects `opencode run --help`
(each bounded to 10 seconds). It fails with `unsupported_capability` unless the
help advertises `--format` with the `json` choice, `--agent`, `--model` when a
model was requested, and `--standalone`. Standalone is mandatory for isolated
execution; it is not silently omitted when unavailable. The adapter executes:

```text
opencode run --format json --agent <profile> [--standalone] [--model <model>] -- <prompt>
```

The prompt is always the final argument after `--`; each required feature is
checked before the model run. The child has no stdin attached (non-interactive),
runs in `submission/`, gets the private allowlisted environment described below,
and is placed in its own process group where supported. Timeout or caller
cancellation terminates the process group. Stdout is bounded by the run's `max_output_bytes`
(up to 64 MiB) and stderr to 64 KiB; excess stdout marks the result failed with
`output_limit_exceeded`. Nonzero exit, provider/auth/configuration errors from
stderr or JSONL `error` events, malformed JSONL, and empty output are classified
into stable structured errors (`provider_auth_error`, `provider_not_configured`,
`provider_error`, `opencode_failed`, `malformed_jsonl`, `empty_output`,
`agent_timeout`, `agent_cancelled`, and related codes). Error messages are
trimmed, pattern-sanitized, credential-value redacted on a best-effort basis,
and bounded to 2 KiB.

Only verified JSONL fields are consumed: top-level `type`, `sessionID`, `error`,
`message`, and `part` fields (`text`, `tool`, `state.status`, `state.input.id`,
`tokens`, `cost`). Text events are concatenated into the bounded final response;
`sessionID` is accepted only when safe (bounded, printable, no surrounding
whitespace); a `tool_use` event with `part.tool == "skill"` and an exact supplied
`part.state.input.id` is discovery evidence; invocation becomes `invoked` only
when that event's status is `completed`. A Skill with no such event remains
available (because APEX mounted it), but discovery is unknown and invocation is
`unknown`.

Usage is accepted only when at least one `step_start` exists, the total
`step_start` and `step_finish` counts match, every finish has all required
non-negative token/cache fields and a present, numeric, finite, non-negative
cost, and aggregation does not overflow. Any incomplete event set or parser
error omits the entire Usage object; no partial totals are persisted. JSON `cost:
0` is an observed zero, while missing or `null` cost is unavailable. The final
assistant response is retained even when usage is unavailable. The resolved model
is never inferred and stays absent when not reliably reported. A JSONL line over
1 MiB or malformed JSON fails parsing with `malformed_jsonl`; a final response
over 64 KiB is truncated and flagged.

### Per-run OpenCode permission profile and ambient Skill isolation

Before OpenCode starts, APEX creates a private temporary `HOME`, `USERPROFILE`,
XDG config/data/cache/state/runtime directories, Windows app-data directories,
and temporary directory. `OPENCODE_CONFIG` points to a mode-0600 generated
profile and `OPENCODE_CONFIG_DIR` points to an empty private config root. These
paths are deleted on normal exit, failure, timeout, and cancellation. The
original HOME/XDG directories, auth files, credential databases, and global
provider config are not copied or passed. The child receives only explicitly
allowlisted provider credential/endpoint variables plus isolated paths, a fixed
PATH, selected locale, and necessary Windows system variables. `--standalone` is
required so the run does not attach to an existing background server using a
different environment. APEX never modifies global OpenCode configuration and
never passes `--auto`.

OpenCode has system sources which are not disabled by these environment
redirects. APEX fails before the model run if `/etc/opencode` exists on Linux,
or if a known system OpenCode configuration location exists on macOS/Windows.
It also walks resolved ancestors above `submission/` and fails if it finds
`AGENTS.md`, `CLAUDE.md`, `.opencode`, `.agents`, or `.claude` discovery sources.
Inside the submission, case-insensitive `AGENTS.md` and `CLAUDE.md` files are
rejected anywhere, including fixture content and files created by the Agent. The
scan does not follow symlinks and fails closed on symlinks, special files, and
unreadable paths. It also rejects `.agents/skills`, `.claude/skills`, the legacy
`.opencode/skill` directory, plugin/instruction/agent/tool/command roots, and
any `.opencode/skills` entry other than the IDs explicitly mounted by APEX. No
fixture content is deleted. A temporary minimal `.git` marker is created
inside `submission/` so OpenCode resolves the benchmark submission as its project
root; existing `.git`/`.hg` causes refusal.

The generated profile selects a primary agent (default name `apex-benchmark`, or
the `--agent` value validated as a safe profile name) and attaches OpenCode V2
permission rules. Rules are last-match-wins:

1. Deny every action on every resource by default.
2. Allow only `read` and `edit` filesystem actions (`write` and `patch` map to
   OpenCode's `edit` action); `glob` and `grep` stay denied. V2 grep permissions
   are matched against the requested regex, not its path, and
   glob's resource does not establish containment of every returned path.
3. Deny absolute paths, traversal patterns, `.git`/`.hg` metadata, the legacy
   `.opencode/skill` tree, and the `.opencode/skills` root by default; re-allow
   reads under only explicitly supplied Skill IDs.
4. Deny `shell`, `bash`, `external_directory`, `subagent`, `task`, `webfetch`,
   `websearch`, `question`, `generate_image`, `execute`, and `skill` for all
   resources, then allow `skill` only for each supplied ID. The catch-all deny
   also covers unrelated MCP/plugin actions.

With no supplied Skills, the profile denies every Skill action. The rules are
OpenCode configuration, not kernel restrictions. The CLI's explicit
`external_directory: deny` and path rules are defenses within OpenCode; neither
they nor the profile create an OS sandbox. Automated tests verify profile
serialization, and the opt-in installed-CLI probe uses only `debug paths` and
`debug agents` to verify private path resolution and profile loading. It does not
exercise read/edit/deny tool operations and does not prove runtime enforcement.
A modified/malicious binary, permission bug, unexpected path canonicalization, or
local process side effect can defeat the policy. APEX supports only the exact
probed CLI version and fails closed on other versions or uncertain sources.

### Skill mounting and invocation evidence

Skill mounting uses the existing Skill validator before Agent state changes.
Source roots are canonicalized with `filepath.EvalSymlinks`; containment against
`submission/` is checked using resolved paths so a symlinked ancestor cannot
bypass the check. The source must be a real directory, outside `submission/`,
and contain no symlinks or special files. IDs must be unique, and the destination
must not exist or traverse a symlinked component. The complete Skill directory,
including references, scripts, and assets, is copied with `workspace.Prepare`
using bounded safe-copy rules into `submission/.opencode/skills/<id>/`. The copy
is re-inspected and its content hash must match the validated source hash.
APEX never executes Skill scripts during mounting.

Run-level mounted Skill lists start empty. A Skill is added to `Run.Skills`, the
legacy `Run.Skill` field (only for a single Skill), and `AgentState.Skills` only
after the complete copy and hash check succeed; the updated set is persisted after
each successful mount. A crash during a later copy therefore does not claim that
an incomplete Skill was available. Partial files are preserved for explicit
recovery and are not silently cleaned up. Hashes are re-verified after all
mounts, immediately before adapter invocation, immediately after the Agent
returns, and before evaluation. Any changed or unexpected mounted Skill is a
`skill_integrity_error`; evaluation refuses without running checks. Modified
Skills are never replaced automatically.

The result marks each Skill `supplied` and `available` from APEX mount facts.
`discovered` is true only after a verified Skill tool event names the exact
supplied ID; otherwise discovery is unknown. Invocation is `invoked` only when
that event is completed; a running/failed Skill tool event can prove discovery
without proving invocation. With no verified event, invocation stays `unknown`.
The runner rejects unknown IDs, hash mismatches, duplicate reports, or invalid
evidence states as `invalid_adapter_result`.

### Environment, credentials, and output policy

The child receives no original HOME or XDG path. It gets private temporary
`HOME`/`USERPROFILE`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`,
`XDG_STATE_HOME`, `XDG_RUNTIME_DIR`, `TMPDIR`/`TEMP`/`TMP`, `APPDATA`, and
`LOCALAPPDATA`; `OPENCODE_CONFIG` points to the generated profile and
`OPENCODE_CONFIG_DIR` points to private config storage. The temporary root is
removed after execution, including error and cancellation paths. OpenCode auth
files/databases and global provider config are not copied. The environment also
includes a fixed PATH (`/usr/local/bin:/usr/bin:/bin` on Unix), selected locale
and Windows system variables, and only explicitly allowlisted provider
credentials/endpoints (for example `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`,
`GEMINI_API_KEY`, `OPENROUTER_API_KEY`, and `OPENAI_BASE_URL`). Unrelated parent
variables and cloud credentials are omitted. System configuration sources that
remain outside XDG/HOME redirection cause a preflight `isolation_unenforceable`
error instead of continuing.

Provider credentials are forwarded only so OpenCode can authenticate; APEX does
not write them to `run.json`, `trace.jsonl`, or `agent-result.json`. Exact values
of allowlisted credentials and endpoint/URL variables, URL userinfo/query
secrets, and common credential-looking patterns (`Bearer ...`, `api_key=...`,
`sk-...`) are best-effort redacted from errors and final responses. Common
sanitization also applies to every adapter before persistence. **This is not a
secret scanner or guarantee.** Arbitrary sensitive content may remain, and the
OpenCode process may have other local side effects. Review tasks and fixtures
accordingly.

## Timeout policy

Two timeout ceilings are intentional and distinct:

- A benchmark task may declare `timeout_seconds` from 1 to 3600 seconds (one
  hour). This is a property of the untrusted suite format, so suite authors
  cannot impose arbitrarily long runs.
- The local runner configuration `runner.timeout_seconds` accepts 1 to 86400
  seconds (24 hours). It is an operator-controlled ceiling for tasks that omit
  `timeout_seconds`.

When a task declares `timeout_seconds`, that value is the task deadline and
otherwise the operator `runner.timeout_seconds` is used as the effective task
deadline. These remain distinct fields: `run_timeout_seconds` is the independent
complete-run maximum, while `task_timeout_seconds` is the per-task maximum.
The effective task deadline is the earlier of the task deadline and remaining
run deadline; no task or agent execution may extend the run maximum. Suite-authored
tasks remain capped at 3600 seconds, and the 86400-second operator ceiling only
applies to runs/tasks that omit a task timeout. Individual check timeouts are
subordinate to this task/run deadline model. The OpenCode adapter additionally
bounds `--version` and `run --help` detection to 10 seconds each.

## Workspace preparation and verification

Preparation copies the task fixture into `workspace/` using `Mkdir` for the
destination and `O_CREATE|O_EXCL` for files, so nothing existing is overwritten.
Tasks without `workspace.fixture` receive an empty workspace.

Safety rules:

- The source fixture is read only. Symlinks, devices, sockets, pipes, and other
  special files are rejected and never followed.
- Paths must be relative, slash-separated, normalized, free of `..`, backslashes,
  drive prefixes, and control characters.
- Limits: at most 200 files, 1 MiB per file, 16 MiB total, and path depth 8
  components. These are enforced while copying and reading.
- Directory and file permissions in the workspace are normalized to `0755` and
  `0644`.
- A failure removes only the workspace/run directory just created and preserves
  the source fixture.

The manifest contains one sorted entry per regular file with its relative path,
size, and SHA-256 hash. File count, total bytes, and a content hash are derived
from that sorted list. The content hash is SHA-256 over:

```text
apex-workspace v1
file "<path>" <size> <sha256>
...
```

Paths are Go-quoted, lines are in byte-sorted path order, and each line ends with
a newline. Timestamps, owners, permissions, absolute paths, and traversal order
do not participate, so identical contents produce an identical manifest.

Before evaluating, the engine verifies that the manifest matches the run metadata
and that the workspace contains exactly the listed regular files with the same
sizes and hashes. Missing, changed, or unexpected files, symlinks, special files,
and unsafe paths cause evaluation to be refused before the run changes state or
anything executes. `definition.json` is also checked against its SHA-256 stored in
`run.json`.

## Checks

Checks run in the order listed in the task snapshot. Each check produces one of
these statuses:

| Status | Meaning |
|--------|---------|
| `passed` | The assertion succeeded. |
| `failed` | The assertion did not hold (wrong exit code, missing path, wrong text/value, malformed JSON, or an absent JSON pointer). |
| `skipped` | The check did not run, for example because a stop-on-failure policy, timeout, or cancellation occurred first. |
| `timed_out` | The check's command exceeded the remaining task timeout. |
| `error` | The check could not be evaluated reliably (execution failure, unsafe path, symlink, special file, oversized file, invalid specification, or cancellation during a command). |

The default and persisted policy is continue-on-failure: a `failed`,
`timed_out`, or `error` result does not prevent later checks from running unless
the remaining task timeout or context cancellation stops evaluation. Checks that
do not run are still reported as `skipped`. The runner API also supports an
explicit stop-on-failure option.

### `command`

- `argv` is executed directly with `exec.CommandContext`; no shell is invoked
  implicitly. Arguments are passed as separate array entries.
- Working directory is the run's `workspace/`.
- **Executable resolution is predictable and independent of inherited `PATH`:**
  - An absolute `argv[0]` path is used directly.
  - A relative `argv[0]` containing a path separator is resolved inside
    `workspace/` and must not escape it.
  - A bare name is searched only in fixed trusted directories. On Unix/Linux
    these are `/usr/local/bin`, `/usr/bin`, and `/bin`. On Windows they are
    `%SystemRoot%\System32` and `%SystemRoot%`, trying the exact name and the
    extensions `.exe`, `.com`, `.bat`, and `.cmd`. The inherited parent `PATH` is
    never consulted.
  - Missing executables and unsafe relative paths produce an `error` check
    result. To use a tool installed elsewhere, put its explicit absolute path in
    `argv[0]`.
- The child environment is allowlisted. `PATH` is set to the fixed trusted search
  path above, not inherited. On Windows, `SystemRoot`, `SystemDrive`, `ComSpec`,
  and `PATHEXT` may also be passed. `HOME`, cloud credentials, API keys, and all
  other parent variables are omitted.
- Standard output and standard error are captured separately, each limited by
  the run's `max_output_bytes` (default 1 MiB, valid range 1 byte to 64 MiB).
  Excess bytes are drained and discarded; `stdout_truncated` or
  `stderr_truncated` marks truncation.
- The task timeout bounds the whole evaluation through a context. Cancelling the
  caller's context also stops the command. On Unix, the command is placed in its
  own process group and timeout or cancellation sends `SIGKILL` to the entire
  process group, terminating the direct child and descendants in that group.
  Descendants that create a new session or process group are outside this
  guarantee. On Windows the child starts in a new process group and termination
  uses `taskkill /T /F /PID` with a fallback to killing the direct child. A short
  wait delay prevents a stuck pipe from hanging the runner.
- Exit code must equal `expect_exit_code` (default `0`). If
  `expect_stdout_contains` is set, captured stdout must contain that text.
- An unexpected exit code or absent expected stdout is `failed`. A missing
  executable, signal termination, or malformed specification is `error`. Expiring
  the remaining task timeout is `timed_out`; caller cancellation records a
  cancelled check and propagates to the run state.

### `file_exists`

The relative path is resolved inside `workspace/` without following symlinks.
An existing regular file or directory is `passed`; a missing path is `failed`.
Unsafe paths, symlinks, and special files are `error`.

### `file_contains`

The file must be a regular, non-symlink file of at most 8 MiB. If the decoded text
contains `text`, the check is `passed`. A missing path, directory, or mismatched
text is `failed`. Unsafe paths, symlinks, special files, oversized files, and
read errors are `error`.

### `json_equals`

The file is read under the same rules as `file_contains` and parsed as exactly one
JSON value. `pointer` is an RFC 6901 JSON Pointer (`~1` for `/`, `~0` for `~`).
Escapes are decoded in a single left-to-right pass so `~01` becomes `~1`, not `/`.
Unsupported escapes such as `~2` and a trailing `~` are rejected. The value at the
pointer must be a JSON string equal to `value`. Malformed JSON, a missing pointer,
a non-string value, or a different string is `failed`; invalid check
specifications and file access problems are `error`. JSON numbers are not
converted to strings.

## Command authorization

Command checks never run during `validate`, `inspect`, or `prepare`. `evaluate`
checks the task snapshot before changing run state: if any check has type
`command` and `--allow-commands` was not passed, the command exits with status 1
and the message explains how to authorize it. No check runs, no trace entries or
results are written, and the run stays `READY`.

`--allow-commands` explicitly authorizes local code execution with the current
user's permissions for every command check in the run. It is not a permission
system and does not change filesystem, network, or process permissions.

Runs containing only `file_exists`, `file_contains`, and `json_equals` checks can
be evaluated without `--allow-commands`. The flag is still required for any run
that includes even one command check, and it authorizes all checks in that run.

Agent execution has a separate, mandatory authorization flag:
`--allow-agent-execution`. It authorizes one local Agent adapter execution for the
run and is not implied by `--allow-commands`, by `prepare`, or by the presence of
an `agent` block. It is not a permission system and does not create a sandbox.
Evaluation of an Agent task requires both a successful prior Agent execution and,
if the task has command checks, `--allow-commands` for the check phase.

## Security limitations

- **Not a sandbox.** An authorized command runs as the current user with that
  user's filesystem, network, and process permissions. It can read or modify
  files outside `workspace/`, including fixtures, other runs, and home
  directories, use the network, and consume CPU, memory, and disk.
- **Agent execution is not OS-sandboxed.** `agent-run` runs the OpenCode process
  with the current user's permissions. Its per-run profile is configured to
  deny glob/grep, shell, web tools, subagents, external directories, and unlisted
  Skills. Profile loading was inspected but runtime tool authorization was not
  exercised by the tests. The process can make provider
  network requests and may create side effects outside its private temporary
  config/home paths. A modified/malicious CLI, permission bug, or unsupported
  behavior can defeat the profile. The agent is intended to edit only
  `submission/`, but APEX cannot enforce that at the OS level.
- **Agent credentials and output.** Provider credential variables are passed to
  OpenCode only and are not written by APEX to run metadata, traces, or Agent
  results. Final responses and errors are bounded and redacted on a best-effort
  pattern/credential-value basis, not by a general secret scanner; persisted
  agent output may still contain sensitive data. OpenCode may independently log
  or cache data under the private temporary home/XDG directories, which are
  cleaned up on normal/error/cancel returns but may remain after abrupt APEX
  termination.
- **Skill mounting is not execution.** Mounted Skill files are validated and
  copied into `submission/.opencode/skills/<id>/`; APEX does not run Skill
  scripts. Skill invocation is recorded only from verified OpenCode JSONL events
  and is otherwise `unknown`, not inferred from prompt text or absence of events.
- **No privilege separation.** APEX never elevates privileges and drops no
  capabilities; it runs with whatever permissions launched it. Do not run
  untrusted suites as a privileged user.
- **Process-tree termination is best-effort, not isolation.** Unix timeout and
  cancellation kill the spawned process group, and Windows uses `taskkill /T` with
  a direct-process fallback. Descendants that create a new session/process group
  or otherwise escape can survive, and no container, cgroup, or namespace is
  created.
- **No filesystem sandbox for commands.** File checks enforce workspace path
  containment and reject symlinks, but a command itself is not confined.
- **Output is not redacted.** Captured stdout and stderr are persisted in
  `results.json` and may contain secrets or sensitive data. Output limits are not
  redaction, and there is no automatic secret detection or scanning.
- **No secret scanning generally.** The environment is minimized, but arguments,
  files created by a command, and persisted output are not scanned for secrets.
- **Best-effort snapshots.** Fixture and workspace verification detect changes
  made before evaluation begins, but a concurrently modified tree or a malicious
  local process during execution is outside the guarantee. Run metadata hashes are
  integrity checks, not signatures; the OS lock prevents concurrent APEX
  evaluators, not arbitrary local processes from editing run files.
- **Resource limits are bounded, not comprehensive.** File checks read at most
  8 MiB, captured output is bounded, fixtures and workspaces have file/size/depth
  limits, traces are bounded, and evaluation has a timeout. A command can still
  spawn processes or consume resources outside those limits.

## Out of scope for Phase 4C.1

Scoring and aggregate reports, the Python evaluator and its stdin/stdout protocol,
Agent adapters other than the OpenCode CLI, orchestration, scheduling, databases,
Docker or other isolation backends, remote execution, token or cost accounting
beyond measured adapter-reported usage, and dashboards are not implemented.
OpenCode execution is not an OS sandbox and no container, namespace, cgroup, or
other process isolation is created.
