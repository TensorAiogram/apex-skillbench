# Execution engine (Phase 4B foundation)

Status: implemented for local workspace preparation and deterministic evaluation,
including exclusive evaluation locking, interrupted-run recovery, process-group
timeout termination, bounded trace storage, and predictable executable resolution.
It does not include an AI agent, an LLM adapter, scoring, reports, scheduling, or
the Python evaluator protocol.

**Local command checks are not a security sandbox.** They run with the full
permissions of the current user and must be explicitly authorized. See
[Security limitations](#security-limitations).

## Overview

The execution foundation turns one validated benchmark task into a versioned run:

1. `apex benchmark prepare` validates the suite, copies the task fixture into a
   new workspace, records a deterministic manifest and task snapshot, and creates
   a `READY` run. It never executes a benchmark command.
2. `apex benchmark evaluate` verifies the stored run and workspace, acquires an
   exclusive OS lock, then evaluates the task's checks in order. Command checks
   require `--allow-commands`.
3. Results and an ordered trace are written to the run directory, and the run
   moves to a terminal lifecycle state.
4. If a process dies while the run is `EVALUATING`, `apex benchmark recover`
   explicitly closes it out as `FAILED` without rerunning checks.

Runs are stored on the local filesystem under `.apex/runs/<run-id>/`. The schema
definition stays in [benchmark-format.md](benchmark-format.md); runs snapshot that
schema rather than defining a second benchmark format.

## CLI

```sh
apex benchmark prepare <suite-path> --task <task-id> [--json]
apex benchmark evaluate <run-path> [--allow-commands] [--json]
apex benchmark recover <run-path> [--json]
```

`prepare` prints the run ID, status, suite and task identifiers, run path,
workspace path, manifest hash, and workspace file count and size. `--json` prints
the `run.json` document.

`evaluate` accepts a run directory or the path to its `run.json`. It prints each
check's status, duration, exit code when present, and a summary. `--json` prints
the `results.json` document. When `--allow-commands` is passed, a warning is
written to standard error explaining that command execution is not sandboxed.

`recover` accepts a run directory or the path to its `run.json`. It requires the
run to be in `EVALUATING` state and refuses while another evaluator holds the
run's lock. It transitions the interrupted run to `FAILED`, records the stable
error code `evaluation_interrupted`, and prints the result. `--json` prints the
updated `run.json` document. Recovery never runs checks, never returns the run to
`READY`, and never deletes or overwrites existing `results.json` or
`trace.jsonl` data.

Exit codes:

| Code | Meaning |
|------|---------|
| 0 | `prepare` created a `READY` run; `recover` closed an interrupted run; or `evaluate` finished `COMPLETED` with every check `passed` |
| 1 | validation, task lookup, verification, authorization, lock conflict, interrupted run, I/O, timeout, cancellation, or check failure/error |
| 2 | usage error, such as a missing path, missing `--task`, or unknown flag |

`prepare` loads `.apex/config.yaml` from the working directory when present and
otherwise uses the default configuration. The saved run records the task timeout
(or the configured runner timeout) and the configured output limit.

## Run directory layout

Paths stored inside `run.json` are relative to the run directory. Run metadata
validates each path field against its expected canonical name:
`workspace` for the workspace directory, `manifest.json` for manifests,
`definition.json` for the task snapshot, `results.json` for results, and
`trace.jsonl` for the trace. Syntactically safe but unexpected subpaths,
absolute paths, and traversal paths are rejected, so no path derived from
`run.json` can escape or redirect an operation outside the run directory.

```text
.apex/runs/<run-id>/
├── run.json          # versioned lifecycle and run metadata
├── definition.json   # snapshot of the task, including checks
├── manifest.json     # deterministic fixture/workspace manifest
├── trace.jsonl       # ordered append-only lifecycle and check events
├── workspace/        # independent copy of the fixture, or empty
├── results.json      # created only by evaluate
└── .evaluation.lock  # OS lock file used during evaluate and recover
```

JSON files include a `schema_version` field. Reads use strict decoding: unknown
fields, malformed JSON, and trailing data are rejected. `run.json`,
`definition.json`, `manifest.json`, and `results.json` are written through a
temporary file in the same directory followed by an atomic rename.

`trace.jsonl` contains one JSON object per line with a contiguous `sequence`
starting at 1 and a timestamp. It records lifecycle transitions, workspace
preparation totals, and per-check status/duration/exit code. It deliberately does
not record command arguments, environment variables, stdout, or stderr. Trace
resources are bounded: at most 16 MiB total, at most 10,000 events, and at most
1 MiB per line. Oversized traces are rejected before unbounded memory allocation,
while strict JSON decoding and sequential sequence validation are preserved.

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

During preparation, the run is held in memory and traced through `PENDING` and
`PREPARING`; a complete run is persisted as `READY`. If preparation fails, the
newly created run directory is removed. Existing run directories are never
overwritten. If explicit or generated run ID creation collides with an existing
directory, preparation fails or retries with a new ID and leaves the existing run
untouched.

`evaluate` requires a `READY` run with no existing `results.json`. A terminal or
already-evaluated run is never re-evaluated in place.

Before transitioning `READY` to `EVALUATING`, `evaluate` acquires an exclusive,
non-blocking OS lock on `.evaluation.lock` inside the run directory and holds it
through check execution, result persistence, trace persistence, and the final
state write. On Unix this uses `flock(LOCK_EX|LOCK_NB)`; on Windows it uses
`LockFileEx` with exclusive and fail-immediately flags. The lock is released when
the file descriptor is closed or the process exits, including a crash, so a stale
lock file does not keep the run locked. The lock file itself may remain on disk.
Other platforms have no supported exclusive lock implementation: `evaluate` and
`recover` fail closed with `ErrLockUnsupported` and never proceed without a lock.

A second evaluator that cannot acquire the lock fails with a lock-conflict error
without changing `run.json`, `results.json`, or `trace.jsonl`. The lock is
released on normal completion and on errors; no partial evaluation is retried
automatically.

### Interrupted evaluation recovery

If a process crashes after writing `EVALUATING`, the OS releases its lock. A
subsequent `evaluate` detects an `EVALUATING` run with no active lock holder,
refuses to rerun checks, and reports that the run was interrupted. It never
transitions the run back to `READY` or silently reruns command checks.

Recovery is explicit:

```sh
apex benchmark recover .apex/runs/<run-id>
```

`recover` takes the same exclusive lock, reloads the run, requires status
`EVALUATING`, and transitions it to `FAILED` with an `evaluation_interrupted`
run error. If the existing trace is valid within its limits, a lifecycle
transition event is appended; a corrupt or oversized trace is preserved
untouched and a `recovery_trace_error` is recorded in `run.json` instead. Any
partial `results.json` and existing trace bytes are preserved; recovery never
deletes or overwrites them. Recovery refuses while an active evaluator holds the
lock and refuses runs in any state other than `EVALUATING`.

## Timeout policy

Two timeout ceilings are intentional and distinct:

- A benchmark task may declare `timeout_seconds` from 1 to 3600 seconds (one
  hour). This is a property of the untrusted suite format, so suite authors
  cannot impose arbitrarily long runs.
- The local runner configuration `runner.timeout_seconds` accepts 1 to 86400
  seconds (24 hours). It is an operator-controlled ceiling for tasks that omit
  `timeout_seconds`.

When a task declares `timeout_seconds`, that value overrides the configured
runner timeout for the prepared run. Consequently, effective timeouts for
suite-authored tasks are at most 3600 seconds; the 86400-second configuration
ceiling only applies to tasks that do not declare their own timeout.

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

## Security limitations

- **Not a sandbox.** An authorized command runs as the current user with that
  user's filesystem, network, and process permissions. It can read or modify
  files outside `workspace/`, including fixtures, other runs, and home
  directories, use the network, and consume CPU, memory, and disk.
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

## Out of scope for Phase 4B

Scoring and aggregate reports, the Python evaluator and its stdin/stdout protocol,
AI agent or LLM adapters, orchestration, scheduling, databases, Docker or other
isolation backends, remote execution, token or cost accounting, and dashboards
are not implemented.
