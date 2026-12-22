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

## Implemented in Phase 4C.1 (Agent Adapter and OpenCode execution)

- **Explicit Agent authorization.** `apex benchmark agent-run` requires
  `--allow-agent-execution` and a supported adapter. Without the flag it refuses
  before acquiring the run lock, invoking an adapter, mounting Skills, or writing
  artifacts. The flag authorizes one local agent execution; it is not implied by
  preparation, validation, or `--allow-commands`.
- **Separate Agent state and no automatic rerun.** Agent execution state is
  persisted separately from the run lifecycle (`running`, `completed`, `failed`,
  `timed_out`, `cancelled`). A run with any existing Agent state or
  `agent-result.json` is refused, so an agent is never silently rerun. Evaluation
  of an Agent task requires a completed successful Agent state and a valid
  completed `agent-result.json`.
- **Immutable fixture and editable submission separation.** For an Agent task,
  preparation creates independent `workspace/` and `submission/` copies of the
  fixture, verifies both manifests agree, and records the submission's initial
  manifest hash. The agent runs only with `submission/` as its working directory.
  Before execution, `workspace/` must still match its manifest and `submission/`
  must still equal the initial prepared copy. After execution, `workspace/` is
  re-verified; any change fails the result with `fixture_integrity_error`.
  Evaluation always verifies `workspace/` and then evaluates `submission/`.
- **Validated Skill mounting with content hashes.** Skills supplied with
  `--skill` are validated by the existing Skill system before any run state
  change. Source paths are canonicalized with `filepath.EvalSymlinks` and
  containment is checked against the resolved submission path. The complete
  directory, including references, scripts, and assets, is copied without
  overwrite into `submission/.opencode/skills/<skill-id>/` using the safe
  workspace copier. Symlinks, special files, invalid Skills, duplicate IDs, a
  Skill source resolving inside `submission/`, unsafe destination components,
  and conflicting existing destination IDs are rejected. The copy is
  re-inspected and its content hash must match the source. Run metadata adds each
  Skill only after this verification; hashes are rechecked after mounting,
  immediately before and after the agent, and before evaluation. Mutation causes
  `skill_integrity_error`; APEX never silently replaces it. Skill scripts are
  not executed by APEX during mounting.
- **Availability is distinct from discovery and invocation.** Results record
  `supplied` and `available` from APEX mount facts. `discovered` is true only
  when a verified Skill tool event names the exact supplied ID. Invocation is
  `invoked` only when that event completes; a started/failed event can establish
  discovery without proving invocation. Without evidence, discovery is absent
  and invocation is `unknown`. The runner rejects unknown Skill IDs, hash
  mismatches, duplicate reports, and invalid invocation evidence as
  `invalid_adapter_result`.
- **Bounded provider-neutral result contract and integrity hash.**
  `agent-result.json` is versioned, strict-decoded, and bounded to 4 MiB. It
  records adapter identity/version, capabilities, status, requested model,
  resolved model only when known, session ID only when available, timestamps,
  exit code when reported, bounded final response and errors, Skill evidence, and
  optional measured usage/cost. Skill `supplied`/`available` are mount facts;
  `discovered` and `invoked` require verified adapter events. Missing
  measurements are omitted. `run.json` stores a SHA-256 hash of the exact result
  bytes and loads verify hash, adapter, version, status, and Skill identities.
  This detects accidental or straightforward edits, not an attacker who can
  rewrite both `run.json` and the result.
- **Verified OpenCode CLI compatibility.** The adapter accepts only OpenCode
  `v2.6.7`. It checks actual `run --help` for `--format json`, `--agent`,
  `--model` when requested, and `--standalone`; missing features fail closed as
  `unsupported_capability`. It uses argv, no shell/stdin, bounded capture,
  timeout/cancellation, and process-group termination where supported. The
  prompt is always after `--`; `--auto` is never passed.
- **Private execution environment and source preflight.** Every execution gets a
  private temporary HOME/USERPROFILE, XDG config/data/cache/state/runtime,
  Windows app-data, and temp directories. `OPENCODE_CONFIG` and
  `OPENCODE_CONFIG_DIR` point into this private root. The host HOME/XDG paths and
  auth databases are not copied/passed. Only explicitly allowlisted provider
  credential/endpoint variables are forwarded. Known system OpenCode config
  locations (including Linux `/etc/opencode`) cause `isolation_unenforceable`
  rather than being silently loaded. Ambient instruction or Skill roots above
  the submission, and unlisted project Skills, Claude/Agents Skill roots, the
  legacy `.opencode/skill` path, and plugin/instruction/agent/tool/command roots
  are also refused. Case-insensitive `AGENTS.md`/`CLAUDE.md` files are rejected
  anywhere in the submission; scans fail closed on symlinks, special files, and
  unreadable paths. Nothing is deleted or rewritten.
- **Configured profile scope and limits.** The generated profile denies every
  action by default, allows only `read` and `edit` (`write`/`patch` use
  OpenCode's `edit` action), and denies `glob` and `grep`: V2 grep permission
  resources are regex patterns rather than paths, and glob
  resources do not prove containment of all returned paths. It configures denies
  for shell/bash, external directories, subagents, web tools, unlisted Skills,
  traversal/absolute path patterns, the legacy `.opencode/skill` tree, and
  unrelated MCP/plugin actions; only
  explicitly supplied Skill IDs are allowed. The CLI must run standalone so it
  cannot attach to a server using another environment. Profile serialization
  tests and an installed-CLI `debug paths`/`debug agents` probe verify the config
  is loaded, but do not exercise runtime tool authorization. These are OpenCode
  rules, not OS permissions.
- **Agent credential and output handling.** Provider credentials are passed
  only through the explicit allowlist, and APEX does not write them to run
  metadata, traces, or Agent results. Common sanitization applies to every
  adapter; OpenCode additionally redacts exact allowed credential and endpoint
  values. URL userinfo/query credentials and common patterns receive best-effort
  scrubbing. This is not guaranteed secret detection or redaction.
- **Shared lock and interrupted-Agent recovery.** `agent-run`, `evaluate`, and
  `recover` share the exclusive OS run lock. A crash during agent execution
  leaves lifecycle `READY` with Agent state `running`; subsequent `agent-run` and
  `evaluate` detect it and refuse automatically. Explicit `recover` records
  `agent_execution_interrupted`, marks the agent failed, moves the run to
  `FAILED`, preserves partial submission/result/trace artifacts, and never
  relaunches the agent. A corrupt trace is preserved and a
  `recovery_trace_error` is recorded.

## Not implemented

- **No sandbox.** APEX does not isolate command or Agent execution. Authorized
  benchmark commands and the OpenCode process run with the current user's full
  filesystem, network, and process permissions.
- **No guaranteed output redaction or secret scanning.** Captured command stdout
  and stderr are persisted in `results.json` without redaction and may contain
  secrets or sensitive data. Agent final responses and error messages receive
  best-effort credential-value/pattern redaction before persistence, but this is
  not a secret scanner or a guarantee. APEX does not scan arguments, environment,
  files created by a command or agent, or OpenCode's own local state for secrets.
  Validation does not inspect script or document content for malicious or
  sensitive material.
- **No prompt-injection detection.** Instructions in `SKILL.md` are not analysed
  for attempts to subvert an agent.
- **No signatures or provenance.** Content hashes identify bytes; they do not
  prove who wrote them.
- **No Skill `allowed-tools` enforcement by APEX.** The `allowed-tools` field is
  recorded and shown. APEX does not enforce it. The per-run profile serializes
  OpenCode permission rules, but the no-model profile-loading probe does not
  exercise tool authorization; no runtime enforcement guarantee is claimed.
  OpenCode rules are not operating-system restrictions.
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

## Execution limitations (Phase 4C.1)

- **Not an OS sandbox.** OpenCode runs with the current user's process
  permissions. Its profile is configured to deny glob/grep, shell/bash, web
  tools, subagents, external-directory access, and unlisted Skills, and to allow
  read/edit with path denies. The profile-loading probe is not a runtime tool
  authorization test, and these rules are not kernel controls. A modified binary,
  permission bug, unexpected path canonicalization, or local
  process side effect can bypass them. Only exact OpenCode v2.6.7 is supported.
- **Environment isolation is scoped, not universal.** The child gets a temporary
  private HOME/USERPROFILE and XDG/app-data directories, and the host auth files
  are not copied. Known system configs and ambient ancestor sources cause refusal.
  OpenCode may still use OS services or create side effects not redirected by
  these variables. Temporary directories are removed on normal/error/cancel
  returns; abrupt APEX termination can leave them and the temporary submission
  `.git` marker behind. Existing `.git`/`.hg` causes fail-closed refusal.
- **Network and local side effects.** OpenCode can make provider network calls
  and incur cost after the user explicitly authorizes `agent-run`. It can edit
  `submission/`; immutable `workspace/` is verified before and after the run but
  is not protected by an OS write barrier. APEX cannot prevent a compromised
  process from touching other paths the user can access.
- **Best-effort credential/output protection only.** Explicitly allowlisted
  provider credentials/endpoints are passed to OpenCode and not written by APEX
  to metadata, traces, or Agent results. Final responses/errors are bounded and
  scrubbed using common patterns plus exact allowlisted value redaction; arbitrary
  sensitive text, encoded data, or OpenCode-generated files are not guaranteed
  to be cleaned. Do not authorize execution on data that must not be exposed to
  the configured provider or persisted output.
- **Ambient-source policy fails closed but is not a trusted provenance system.**
  Known system config paths and ancestor instruction/Skill roots are checked, and
  non-APEX project Skill discovery sources are refused. Fixture files inside
  `submission/` are intentional task inputs and are not deleted; a fixture may
  include instructions which affect the agent. APEX does not detect prompt
  injection in fixtures or supplied Skills.
- **Result hash limits.** `result_sha256` detects accidental or straightforward
  modification of `agent-result.json` and inconsistent result/run metadata. It
  is not a signature: a local actor able to edit `run.json` can recompute it.
- **Locking and recovery are best-effort.** The shared OS lock prevents
  concurrent APEX operations, not arbitrary local processes from editing run
  files. Recovery preserves partial artifacts but cannot reconstruct a complete
  Agent outcome or prove that an interrupted process left no side effects.

## Reporting vulnerabilities

See [../SECURITY.md](../SECURITY.md).
