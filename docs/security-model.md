# Security model

This document states what APEX-SkillBench does and does not protect against. It
must be kept accurate as the project changes. Anything not listed under
"Implemented" is not a guarantee.

## Scope

APEX is designed to run AI agent skills against benchmark tasks. A skill is
untrusted input: it may come from anyone, and its instructions or scripts may be
hostile. The threat model is that a skill directory or its contents try to
exfiltrate data, damage the host, read files outside their directory, or make
misleading claims about themselves.

## Implemented in Phase 3 (skill loading and validation)

- **No execution.** Loading and validating a Skill never runs any file inside it.
  Scripts are read as data only. A test verifies that a script in `scripts/` is
  not executed.
- **No symlink following.** The directory walk uses the file system's link
  metadata. Symlink targets are never read.
- **Escape detection.** Symlinks with absolute targets, symlinks whose target
  lies outside the Skill directory (checked both lexically and after resolving
  the full chain), and broken symlinks are reported as errors.
- **Resource limits.** File sizes, file count, nesting depth and frontmatter
  lengths are bounded (see [skill-format.md](skill-format.md#limits)). Reads of
  `SKILL.md` never load more than the limit plus one byte.
- **Special files rejected.** Devices, sockets and named pipes are reported and
  never opened.
- **Unsafe names rejected.** File names and symlink targets containing control
  characters or backslashes are reported and excluded from hashing.
- **Integrity fingerprint.** The content hash changes when any hashed byte or
  name changes. It lets two parties confirm they hold the same content.

## Implemented in Phase 4A and 4B (benchmark validation and execution foundation)

- **Inert inspection and preparation.** `apex benchmark validate`, `inspect`, and
  `prepare` read suite and fixture files only. They never execute commands listed
  in a suite.
- **Fixture and workspace safety.** Fixture paths must be relative, normalized,
  and inside the suite. Fixtures containing symlinks, special files, oversized
  files, too many files, or unsafe names are rejected. Preparation copies into a
  new `Mkdir` destination using `O_EXCL` files, enforces 200 files / 1 MiB per file
  / 16 MiB total / depth 8 limits, normalizes permissions, never modifies source
  fixtures, and removes only the newly created directory on failure. Existing runs
  are never overwritten.
- **Integrity manifests.** Each prepared workspace has a deterministic sorted
  manifest recording relative paths, sizes, per-file SHA-256 hashes, and a content
  hash. Before evaluation, the manifest, task snapshot hash, and workspace tree
  are verified; changed, missing, or unexpected files and symlinks/special files
  cause refusal before anything executes.
- **Versioned local storage and canonical paths.** Runs are stored under
  `.apex/runs/<run-id>/` with versioned JSON and strict decoding. Run metadata
  stores relative paths, and each path field is restricted to its expected
  canonical filename or directory (`workspace`, `manifest.json`,
  `definition.json`, `results.json`, `trace.jsonl`). Unexpected subpaths and
  traversal paths are rejected so run metadata cannot redirect operations outside
  the run directory. JSON writes use a same-directory temporary file plus atomic
  rename.
- **Bounded trace storage.** The trace is ordered JSON Lines and records no command
  arguments, environment, or output. Reads and appends enforce at most 16 MiB
  total, 10,000 events, and 1 MiB per line, rejecting oversized traces before
  unbounded memory allocation while preserving strict JSON and sequence checks.
- **Exclusive evaluation lock.** `evaluate` acquires a non-blocking exclusive OS
  lock on `.evaluation.lock` before transitioning `READY` to `EVALUATING` and
  holds it through check execution and persistence. Unix uses
  `flock(LOCK_EX|LOCK_NB)`; Windows uses `LockFileEx`. The OS releases the lock on
  process exit, so stale lock files do not block recovery. A second evaluator
  fails cleanly without modifying `run.json`, `results.json`, or `trace.jsonl`.
  Unsupported platforms have no non-locking fallback: evaluation and recovery
  fail closed with `ErrLockUnsupported`.
- **Interrupted evaluation recovery.** An `EVALUATING` run with no active lock is
  detected as interrupted; `evaluate` refuses to rerun it. Explicit
  `apex benchmark recover` takes the same lock, records the stable
  `evaluation_interrupted` error, and transitions the run to `FAILED`. It never
  reruns checks, returns the run to `READY`, or deletes or overwrites existing
  partial `results.json` or trace data.
- **Explicit command authorization.** A run containing any `command` check is
  refused by `evaluate` unless the user passes `--allow-commands`. Refusal happens
  before the run changes state, writes results or trace entries, or executes any
  check. File-based checks can run without the flag. `--allow-commands`
  authorizes all command checks in that run to execute local code with the
  current user's permissions.
- **Predictable executable resolution.** Bare program names are searched only in
  fixed trusted directories (`/usr/local/bin`, `/usr/bin`, `/bin` on Unix;
  `%SystemRoot%\System32` and `%SystemRoot%` on Windows). Inherited `PATH` entries
  are not searched or passed to children. Explicit absolute program paths are
  allowed, and relative paths containing separators must stay inside the
  workspace. This reduces accidental reliance on untrusted `PATH` entries; it is
  not a sandbox or an allowlist of commands.
- **Bounded direct execution and process-group termination.** Authorized commands
  use an argument array with no implicit shell, run with `workspace/` as the
  working directory, inherit only an allowlisted environment (fixed `PATH`, not
  the parent `PATH`, plus a few Windows system variables), have bounded
  stdout/stderr capture, and are subject to task timeout and context cancellation.
  On Unix each command runs in its own process group and timeout/cancellation
  sends `SIGKILL` to the group. On Windows termination uses `taskkill /T /F` with a
  direct-process fallback. APEX does not elevate privileges.
- **Path containment for file checks.** `file_exists`, `file_contains`, and
  `json_equals` validate relative paths and reject symlinks in every path
  component. `file_contains` and `json_equals` read at most 8 MiB and reject
  special files. `json_equals` rejects invalid RFC 6901 tilde escapes and decodes
  `~1` and `~0` in a single pass.

## Not implemented

- **No sandbox.** APEX does not isolate command execution. Authorized benchmark
  commands run with the current user's full filesystem, network, and process
  permissions.
- **No output redaction or secret scanning.** Captured command stdout and stderr
  are persisted in `results.json` and may contain secrets or sensitive data.
  Output size limits are not redaction, and APEX does not detect, scan, or redact
  secrets in output, arguments, environment, or created files. Validation does not
  inspect the content of scripts or documents for malicious or sensitive material.
- **No prompt-injection detection.** Instructions in `SKILL.md` are not analysed
  for attempts to subvert an agent.
- **No signatures or provenance.** Content hashes identify bytes; they do not
  prove who wrote them.
- **No permission enforcement.** The `allowed-tools` field is recorded and shown.
  APEX does not enforce it.
- **No atomicity guarantee.** A directory changed while APEX reads it can produce
  a report that mixes old and new content. The result is a best-effort snapshot.
- **Windows symlink tests are limited.** Symlink behaviour on Windows is untested
  and some symlink tests are skipped there.

## Execution limitations (Phase 4B)

- **Not a sandbox.** A local command can read and write anything the current user
  can access, including fixtures, other runs, and files outside the workspace; it
  can use the network and spawn additional processes. A stronger isolation backend
  is not implemented.
- **No privilege separation.** APEX neither elevates nor drops privileges.
- **Timeout and cancellation scope.** Unix timeout/cancellation kills the spawned
  process group, and Windows uses `taskkill /T` with a direct-process fallback.
  Descendants that create a new session or process group, or otherwise escape the
  tree, can survive. There is no container, namespace, cgroup, or guaranteed
  process-tree cleanup.
- **Output persists and may contain secrets.** stdout/stderr are stored in
  `results.json` up to the configured limit (default 1 MiB per stream). Limiting
  size is not secret redaction; do not authorize commands whose output must not be
  persisted.
- **Resource limits are bounded, not comprehensive.** Captured output is limited,
  file checks read at most 8 MiB, fixtures and workspaces have file/size/depth
  limits, traces have size/count limits, and evaluation has a wall-clock timeout.
  These do not cap arbitrary process CPU, memory, disk, or network use.
- **Local metadata and locks are not a security boundary.** Hashes detect
  accidental or straightforward tampering before evaluation; they do not prove
  provenance against a local attacker who can rewrite all files. The OS lock
  prevents concurrent APEX evaluators; it does not prevent other local processes
  from modifying run files.

Detailed behavior is in [execution-engine.md](execution-engine.md).

## Reporting vulnerabilities

See [../SECURITY.md](../SECURITY.md).
