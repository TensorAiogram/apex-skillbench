# Phase 5C.1 — Orchestration Transaction Foundation

Status: metadata-only orchestration foundation. It does not execute trials,
Agents, benchmarks, or providers, and it does not implement scheduling, leases,
claims, worker coordination, or statistical analysis.

## Scope

Phase 5C.1 persists strict orchestration metadata and provides a single
crash-recoverable transaction engine for every supported multi-artifact
mutation:

- initialization (`orchestration init`);
- cancellation intent (`orchestration cancel`).

Initialization and cancellation use the same journal, recovery, inventory, and
temporary-file protocol. There is no weaker second write path.

## Layout

```text
.apex/experiments/<experiment-id>/orchestration/
  manifest.json
  manifest.sha256
  inventory.json
  inventory.sha256
  execution.lock
  transaction.lock
  cancellation.json          (after cancellation)
  cancellation.sha256        (after cancellation)
  state/
    state.json
    events.jsonl
    transaction.json         (present only while a transaction is pending)
  policy/
    initial.json
    initial.sha256
```

Phase 5B experiment files remain under their existing paths and are read only
through their strict public APIs. Orchestration never redefines Phase 4 Run,
Evaluation, or Phase 5B planning/transition semantics.

## Platform support and durability

Only Linux amd64 has been exercised as a native runtime for this implementation.
The platform-specific files use Go build tags:

| Platform | Locking | Rename and directory durability | Verification performed |
| --- | --- | --- | --- |
| Linux amd64 (`unix`) | `flock` (`LOCK_EX|LOCK_NB`) | `os.Rename`, `fsync` on files and directories | Native runtime: full tests, race tests, repeated orchestrator tests, CLI integration tests |
| Other Unix (`unix`, e.g. macOS/BSD) | Same `flock`/`fsync` implementation | Same Unix implementation | Orchestrator package cross-build checked for macOS, FreeBSD, OpenBSD, NetBSD, illumos, DragonFly, and Android only; no native runtime testing was performed. Solaris cross-build fails because `syscall.Flock` is unavailable there. |
| Windows amd64 | `LockFileEx`/`UnlockFileEx` (non-blocking exclusive lock, retained `OVERLAPPED`) | `MoveFileExW(MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH)`, directory `FlushFileBuffers` | Cross-compilation of binaries and test binaries only; no native Windows runtime testing was performed |

On Unix, directory durability is performed by opening the directory with
`O_DIRECTORY|O_NOFOLLOW` and calling `fsync(2)`. Sync and close errors are
returned, never ignored.

On Windows, locking and durability are implemented with real Win32 calls
instead of a no-op placeholder: ordinary open paths request
`FILE_FLAG_OPEN_REPARSE_POINT`, lock acquisition uses
`LockFileEx(LOCKFILE_EXCLUSIVE_LOCK|LOCKFILE_FAIL_IMMEDIATELY)` and
`UnlockFileEx` with an `OVERLAPPED` retained for the handle lifetime, moves use
`MoveFileExW`, and directory sync calls `FlushFileBuffers` on a handle opened
with `FILE_FLAG_BACKUP_SEMANTICS|FILE_FLAG_OPEN_REPARSE_POINT`. Any Windows API
error is propagated. Windows directory flushing may fail depending on the
filesystem, handle permissions, or OS version; that fails the operation closed
rather than pretending durability succeeded. Because no native Windows runtime
is available in this environment, the Windows path is not claimed as verified
or supported at runtime until native Windows tests are run.

There is no silent fallback to unlocked metadata access or a no-op directory
sync on any platform.

## Locks and ordering

- `transaction.lock` is a short-lived exclusive lock. It serializes metadata
  mutations, journal recovery, and consistent read validation (`inspect`,
  `validate`, `status`). It is never held while waiting for Runner, Agent,
  Worker, or external process execution.
- `execution.lock` is reserved for future foreground execution ownership. It is
  independent of `transaction.lock` and is never acquired by metadata status or
  cancellation.
- The Phase 5B parent experiment lock is not an execution or orchestration lock
  and is not held by orchestration metadata operations.

The defined lock order is `execution.lock` (future foreground execution) before
`transaction.lock`. Metadata operations acquire only `transaction.lock`.

Only initialization may create `transaction.lock`. Read validation, recovery,
and cancellation acquire an existing lock with create disabled; if the lock is
missing they return `ErrIncomplete` without recreating it or mutating evidence.
Acquisition is non-blocking; contention returns `ErrLocked` without mutating
state. Lock files must be regular files and are rejected if symbolic links,
directories, or special files. Open handles are checked against the pre-open
`lstat` identity.

## Transaction journal

`state/transaction.json` is a strict, hash-verified intent record. It contains:

- transaction identity, type, experiment identity, orchestration identity, and
  sequence;
- exact prior and intended `OrchestrationState` values (prior is absent only for
  initialization);
- exact prior event prefix count, byte length, and SHA-256;
- exact intended event bytes, hash, and final event log count/length/hash;
- the complete prior and intended artifact inventories (entry paths, types,
  sizes, schemas, and SHA-256 hashes, plus inventory root hashes);
- exact artifact operations (`create_exact`, `replace_exact`) with canonical
  relative paths, prior hashes where applicable, intended hashes, and exact
  intended bytes bounded by per-artifact limits;
- the exact inventory manifest and inventory hash-sidecar bytes as operations.

The supported operation set is fixed by transaction type. Initialization creates
the manifest and its hash sidecar, the initial policy artifact and its hash
sidecar, state, inventory, and inventory hash sidecar. Cancellation creates the
cancellation intent and its hash sidecar and replaces state, inventory, and
inventory hash sidecar. Extra, missing, duplicate, or unsupported operations are
rejected. Artifact deletion operations are not implemented.

Journal validation independently verifies state identity, event sequencing and
byte lengths, hash sidecars, inventory structure/root hashes, and consistency
between operations, prior/intended inventories, embedded state, and event bytes.
The embedded manifest, policy artifact, sidecars, cancellation intent, state,
and event history are cross-checked: the policy copy must equal the manifest's
immutable initial policy, the policy ID must derive from that policy hash, and a
cancellation intent's request ID, sequence, and timestamp must match the
journaled state and cancellation event. A malformed, inconsistent, or
hash-mismatched journal is rejected without mutation.

## Initial policy immutability

The initial policy is immutable metadata. It is stored inside the immutable
manifest and separately in `policy/initial.json` with `policy/initial.sha256`.
The standalone policy must decode to the exact manifest initial policy. The
persisted `initial_policy_id` must equal `initial-` plus the first 16 hex
characters of the policy hash. Execution-permission flags are required to be
false both when requested at initialization and in the persisted policy;
initialization rejects a requested policy with execution permissions rather
than silently clearing them, and validates the policy before creating any
orchestration path. Strict JSON decoding rejects unknown fields, so no
policy-revision field or revision workflow is present in this phase.

There is no authorization path to replace the policy through a transaction;
cancellation has a fixed operation set that excludes manifest and policy files.
A policy file, sidecar, manifest, or inventory that diverges from the others is
rejected as incomplete or corrupt and preserved.

## Recovery protocol

Recovery is deterministic roll-forward and is idempotent:

1. Require an existing orchestration root and existing `transaction.lock`.
2. Read and validate the journal strictly.
3. Inspect the complete artifact tree without mutating anything. Every artifact
   must be byte-identical to its journaled prior or intended hash, or absent
   where the journal proves a create is pending. The existing event log must
   contain the exact journaled prior prefix and only a prefix of the exact
   intended event line (recognizing an interrupted append), and the prior event
   history must be semantically consistent with the prior state and manifest.
   Only temporary files whose paths are derived from the journal transaction ID
   and operation index are recognized. Any other temporary file, unexpected
   artifact, symlink, special file, missing replaced artifact, or hash mismatch
   fails closed with `ErrCorrupt` before any write.
4. If the recognized state is ambiguous or inconsistent, stop. Nothing is
   changed and evidence is preserved.
5. Apply only the journaled event bytes and artifact operations not already in
   their intended state. Temporary files have transaction-owned deterministic
   names and are created exclusively, fsynced, renamed, and directory-synced.
6. Remove only temporary files owned by this transaction.
7. Verify final state bytes, event bytes/count/hash, every operation, the
   complete on-disk inventory, the persisted inventory/sidecar, manifest,
   policy, cancellation consistency, and semantic validity of the full artifact
   set.
8. Remove the journal last and sync the directory.
9. After the journal is removed, the normal no-journal validator must pass.

Repeated recovery is a no-op when the journal is gone and the state is valid.
`orchestration recover` never requires a prior successful `inspect`.

## No-journal validation and inventory

`inspect`, `validate`, `status`, and no-journal recovery do not mutate state and
never create a missing lock. They validate the complete expected artifact set:

- canonical slash-relative paths, stable sorted order, no duplicates;
- allowed artifact paths and exact types/schemas;
- per-artifact byte limits (manifest, state, event log, policy, cancellation,
  hash sidecars);
- regular files only, no symbolic links anywhere in the component path, and no
  special files or unexpected directories;
- required manifest/hash, state, event log, policy/hash, and inventory files;
  missing required metadata is classified as `ErrIncomplete`;
- cancellation intent and hash sidecar as an all-or-none pair consistent with
  cancellation state and event history;
- exact event history semantics: initialization is the sole first event with
  empty source/transaction ID, cancellation is the sole second event from
  `initialized` to `cancelling` with request ID matching the cancellation intent,
  and state status/sequence/timestamps/intent flags agree with event history;
- inventory manifest SHA-256 sidecar and recomputed inventory root hash;
- exact equality between persisted inventory entries and a fresh scan of disk.

Hash mismatches, missing files, unexpected files, malformed entries, and
unattributed temporary files fail closed. No-journal validation never adopts,
overwrites, or deletes ambiguous files.

## Initialization

Initialization validates Phase 5B planning and the requested initial policy
before creating any orchestration path, creates the orchestration root if
needed, may create `transaction.lock`, and re-checks freshness under the lock. A
fresh or pre-journal initialization directory may contain only empty `state/`
and `policy/` directories and the control lock; anything else fails closed.
When an orchestration root already exists without `transaction.lock`,
initialization creates the lock only if the root is fresh; a non-fresh or
incomplete root fails closed without creating the lock or changing evidence.
After directory creation, the complete transaction is written to the journal
and applied through the shared engine. Newly created directories and the lock
file are followed by a directory sync whose error is propagated.

An interrupted pre-journal initialization that left only empty directories and
the lock may be retried. A pre-journal temporary journal file or any other
leftover is unattributed; it is preserved and fails closed on inspect, recover,
and re-initialization.

## Cancellation

Cancellation requires an existing completed initialized metadata set and an
existing lock. It records a durable intent, updates the state event
prefix/count/length/hash together with the event log, installs the cancellation
intent and hash sidecar, and updates the inventory atomically through the
shared transaction engine. A repeated cancellation returns `ErrImmutable` and
rewrites nothing. Cancellation does not claim that any process or Agent has
stopped.

## Temporary files

Transaction temporary files are named from the transaction identity and
operation index (`.apex-txn-<transaction-id>-<index>.tmp`, plus the journal
temporary file `.apex-txn-<transaction-id>-journal.tmp`). They are valid only
while the matching journal exists and proves ownership. Recovery ignores its
own temporary files during pre-validation and removes them before final
validation. Temporary files from completed transactions do not remain because
cleanup happens before journal removal. Orphan, foreign, symlinked, or malformed
temporary files are never silently deleted.

## CLI

```text
apex experiment orchestration init <experiment-id> [--json]
apex experiment orchestration validate <experiment-id> [--json]
apex experiment orchestration inspect <experiment-id> [--json]
apex experiment orchestration status <experiment-id> [--json]
apex experiment orchestration recover <experiment-id> [--json]
apex experiment orchestration cancel <experiment-id> [--json]
```

The commands do not execute trials, benchmarks, Agents, or providers.
Integration tests invoke the real CLI command wiring with a genuine pending
cancellation journal, verify partial-progress recovery without a prior
`inspect`, verify removal of journal/temporary files and final frame/event/
inventory validity, verify repeated recovery is idempotent, and verify that
corrupt or ambiguous pending journals fail without changing any file.

## Fault-injection and adversarial coverage

Test-only fault hooks interrupt initialization and cancellation before journal
persistence, during journal temporary writes (partial and complete temporary
files), after journal persistence, before and after every artifact operation,
during partial temporary writes, before/after event truncation and append
(including partial event lines and a fault immediately after truncation),
before and after cleanup, final verification, journal removal, and recovery
classification. After injected interruptions tests verify persistent files,
recovery result, final state/event/inventory validity, exact allowed final
layout, journal removal, absence of leftover temporary files, and repeated
recovery idempotence.

Additional adversarial tests cover corrupted and truncated journals,
structurally forged journals with bad final event hashes or unauthorized
policy-replacement operations, invalid prior event history, tampered/rehashed
policy artifacts and inventory divergence from the manifest, manifest policy-ID
mismatch, policy execution-permission and unknown revision-field rejection,
state/event and intent/event divergence, missing and unexpected artifacts,
truncated inventory, invalid event tails, pending artifact hash mismatch,
foreign/orphan temporary files, symlinks, missing lock non-creation with and
without a pending journal, lock-error propagation, non-fresh roots without lock
creation, missing required metadata including hash sidecars and inventory
classified as incomplete, pre-journal cancellation fault boundaries, concurrent
initialization, cancellation, and recovery, and lock contention.

## Deferred and limitations

- Real trial/Agent/benchmark execution, attempts, claims, leases, workers,
  scheduling, fencing, and process termination are not implemented.
- Policy revision tracking is deferred; only the immutable initial policy is
  supported.
- Windows native runtime behavior and durability have not been verified in this
  environment; only cross-compilation and cross-compiled test build are
  verified. Other Unix variants are not runtime-tested here.
- Integrity is hash-chain based with no external signature or trusted external
  anchor; a fully self-consistent rewrite of all files by an actor with write
  access to the entire tree is outside the threat model of these local checks.
- Statistical analysis, reporting, and Phase 5C.2+ orchestration features are
  out of scope.
