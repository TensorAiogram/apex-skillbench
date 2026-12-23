# Experiment format (Phase 5B)

Status: schema v1 planning-only support. Phase 5B creates, validates, fingerprints,
expands, randomizes, persists, and inspects experiment manifests. It never executes
benchmarks, Agents, providers, or statistical analysis, and it does not use the
network, a database, or a web server.

## Files

Persisted experiment data is rooted at:

```text
.apex/experiments/<experiment-id>/
  experiment.json
  experiment.sha256
  state/
    experiment-state.json
    events.jsonl
  plans/
    trials.json
    trials.sha256
    planning-complete.json
    planning-complete.sha256
  trials/
    <trial-id>.json
    <trial-id>.sha256
  pairs/
    <pair-id>.json
    <pair-id>.sha256
  attempts/
  artifacts/
  reports/
```

The manifest and all planning artifacts are write-once and immutable. Planning is
not reported as complete until `plans/planning-complete.json` and its sidecar
exist and agree with the persisted trial plans, pairs, and manifest. Incomplete
planning (no completion marker) is reported separately from corruption (a marker
or state claiming completion with missing or mismatched artifacts). Execution
state is separate in `state/experiment-state.json`; planning events are append-only
in `state/events.jsonl`.

## CLI

```sh
apex experiment init
apex experiment init experiments/example.yaml
apex experiment validate experiments/example.yaml
apex experiment validate experiments/example.yaml --json
apex experiment inspect <experiment-id>
apex experiment inspect <experiment-id> --json
apex experiment inspect experiment.json --json
apex experiment inspect experiment.yaml --json
```

`init` creates a YAML template and refuses to overwrite an existing path. `validate`
never executes commands or sends provider requests. File inputs are bounded and must
be regular, non-symlink files.

YAML inputs are experiment definitions. `validate` and YAML `inspect` parse strict
YAML, validate the definition, derive condition/manifest/structural fingerprints,
and compute the canonical trial plan. JSON inputs to `inspect` are persisted
manifests: strict JSON decoding preserves the supplied `manifest_hash`,
`structural_hash`, and condition fingerprints, recomputes expected values
separately from the manifest content, and rejects missing, malformed, stale, or
tampered values. Inspection never calls `FillFingerprints` to overwrite persisted
evidence before that verification; expansion is recomputed only after the
persisted fingerprints verify. Inspecting a persisted experiment ID applies the
same verified-manifest path plus state, event, marker, and trial/pair checks.

## Top-level fields

- `schema_version`: currently `1`.
- `id`: lowercase stable identifier.
- `name`: bounded human-readable name.
- `description`: optional description.
- `benchmark`: suite/task/fixture identity and exact hashes.
- `design`: paired or unpaired, repetitions, and control condition.
- `pairing`: explicit matching factors, pair key, and allowed differences.
- `randomization`: versioned algorithm, required seed, and block size.
- `conditions`: control/treatment Agent, model, Skill, prompt, and environment configurations.
- `execution`: planning-only timeout/concurrency metadata.
- `analysis`: descriptive metadata only; no inference is performed in Phase 5B.

Validation requires exactly one control condition and at least one treatment
condition. Paired designs require exactly one treatment condition. Prompt identity
must be verifiable from `prompt.text` (SHA-256 of the exact UTF-8 text) or from
`prompt.source_path` plus `prompt.artifact_hash`. Safe relative paths are required
for prompt and Skill sources. Control conditions must use `skill.mode: disabled`;
treatment conditions must use `skill.mode: full` with source and artifact hashes.
Tool permission rules must use known actions/effects, have non-empty resources,
and be sorted by action then resource. When `sampling_available` is true, a
non-empty canonical sampling map is required; when false, sampling values are
rejected. Sampling values support strings, booleans, finite floats, integer types,
and strict JSON numbers; persisted JSON decoding uses `json.Number` so numeric
lexemes survive round-trip without float64 precision loss, and malformed JSON
numbers are rejected. Environment metadata keys and values are bounded and
control-free. All persisted user-controlled strings, including nested sampling
strings and raw JSON/YAML input bytes, must be valid UTF-8.

## Paired experiments

Paired designs require:

- exactly one control condition;
- exactly one treatment condition;
- an explicit pair key;
- explicit matched factors;
- explicit allowed differences;
- distinct condition IDs;
- one planned observation for each condition in a pair.

Matching, key, and allowed-difference factors come from a fixed vocabulary.
Benchmark and randomization identity factors are available for keys; agent,
model, prompt, and environment dimensions are available as matched factors. Only
Skill-related factors (`condition.skill`, `skill.mode`, `skill.source_path`,
`skill.source_hash`, `skill.artifact_hash`) may be declared as allowed differences.
Matched factors must be disjoint from allowed differences.

Pair compatibility is checked in one authoritative path used by both validation
and pair construction. Control and treatment conditions must match on adapter
identity/profile, tool permissions and agent configuration fingerprint, provider,
requested and resolved model (including availability), both `sampling_available`
and `sampling_availability` metadata, sampling values/fingerprint, prompt
text/fingerprint/artifact/source identity, and environment fingerprint.
`model.sampling_availability` is also available as an explicit matched factor, and
condition fingerprints cover the full condition including that metadata. Public
`BuildPairs` and `PairCompatibility` verify that a supplied `TrialPlanSet` equals
the canonical expansion of the experiment before evaluating pairs, so fabricated
plan sets, trial IDs, fingerprints, seeds, orders, blocks, or randomization
records are rejected without recursive calls through pair construction.
Incompatible designs are rejected during validation and planning; persisted pairs
are validated control-to-treatment pairs whose schema, experiment identity,
matching metadata, state, and compatibility fingerprint match the recomputed
plan. Phase 5B does not persist invalid or incomplete pairs as complete planning,
and it never silently converts them to valid.

A pair is the indivisible two-trial unit for one repetition. It is separate from a
randomization block. Randomization shuffles complete pair units and never splits a
control/treatment pair. Multiple-treatment paired designs are intentionally rejected
in Phase 5B; future phases may add an explicit control/treatment-combination policy.

Equal repetition indices do not create a pair by themselves. Pair IDs and keys are
derived deterministically from different inputs:

- `pair_id` is computed with `StableID("pair", experiment_id, repetition,
  fixture_manifest_hash, randomization_seed)`, where `repetition` is zero-padded
  to four decimal digits. It does not include the declared pairing key or the
  manifest hash.
- `pair_key` is the declared pairing key factor values in declared order, each
  formatted as `<factor>=<value>`, followed by `repetition=<zero-padded
  repetition>`, joined with `|`.

## Seed and provider control

A non-empty randomization seed is always required and is bounded to 256 bytes with
no control characters. It is only a planning randomization seed and does not prove
model-output control or provider/model seed enforcement. `sampling_available` must
distinguish known sampling parameters from unavailable metadata; it is not a claim
that a provider will honor them.

## Randomization

The implemented algorithm is versioned as:

```text
algorithm: block_shuffle_v1
algorithm_version: 1
```

`block_size` is the number of consecutive randomization units per shuffle block.
Units are complete control/treatment pairs for paired designs and individual trials
for unpaired designs, so `block_size: 1` shuffles one-unit blocks (no effective
shuffle), `block_size: 2` shuffles two consecutive pairs/trials, and so on. A
short final block is shuffled as-is. Units never cross a block boundary.

For each block, the algorithm constructs a block input string
`seed=<seed>:block=<blockIndex>`, then performs a Fisher-Yates shuffle from the
last index down to 1. A single counter is initialized to `0` per block and is
shared by all selections in that block; it increments after every digest draw,
including rejected draws, and does not reset between selections in the same block.
Each draw computes SHA-256 over the newline-terminated canonical JSON object
(two-space indentation, field order below, HTML escaping disabled):

```json
{
  "algorithm": "block_shuffle_v1",
  "version": 1,
  "seed": "<block input string>",
  "counter": <non-negative integer>
}
```

It interprets the first 8 bytes of the raw digest as a big-endian unsigned 64-bit
integer `x`. Let `limit = floor((2^64 - 1) / n) * n`. Values with `x >= limit` are
rejected (the counter increments and another digest is drawn); otherwise the swap
index is `x % n`. Rejection sampling avoids modulo bias and uses raw digest bytes
rather than a seedable Go math/rand stream. The algorithm uses no Go global random
state and no unspecified map iteration order. SHA-256 provides deterministic
pseudo-random ordering for planning; it is not a cryptographic commitment to
future model behavior.

Persisted trial plans include:

- original trial order;
- randomized execution order;
- block assignments and per-block original/randomized unit orders;
- randomization unit type, original/randomized unit order, algorithm, version,
  seed availability, and block size;
- repetition and per-trial seed metadata;
- condition and plan fingerprints.

## Integrity and lifecycle

- Experiment IDs and artifact paths are restricted to lowercase identifiers and
  safe relative paths; traversal and absolute paths are rejected.
- YAML and JSON size limits are enforced. Raw YAML and JSON bytes must be valid
  UTF-8. YAML parsing accepts one mapping document only and rejects duplicate keys,
  anchors/aliases, merge keys, custom tags, and excessive nesting. Strict JSON
  parsing rejects duplicate keys, unknown fields, and trailing data. Event JSONL
  enables strict decoding per line and requires every persisted line, including
  the final line, to be newline-terminated; an unterminated final line,
  scanner/token-size, and malformed JSON errors are classified as `ErrCorrupt`
  before any state or event mutation.
- Every sidecar (`*.sha256`) contains the exact lowercase SHA-256 hex digest plus a
  newline for the corresponding file bytes and is verified before decoding.
- Semantic integrity is recomputed, not merely hash-checked: manifest hashes and
  condition/agent/sampling/environment fingerprints must match their persisted
  values; trial plan sets, individual trials, and pairs must equal the plan derived
  from the manifest; pair fingerprints and group metadata must match; the planning
  completion marker must match manifest/experiment/plan hashes and state
  `planning_complete`; state hashes, manifest hash, status, timestamp, and event
  history must agree. Missing state or manifest with any other experiment artifact
  present is `ErrCorrupt`; `ErrNotFound` is reserved for a genuinely absent
  experiment (or an individual artifact ID that is not part of an existing
  experiment's canonical plan). Missing required lifecycle or planning artifacts
  in an existing experiment are always `ErrCorrupt`.
- Incomplete planning is still validated, not unchecked: `plans/`, `trials/`, and
  `pairs/` must be real non-symlink directories containing only canonical expected
  artifact names for the experiment. Present partial artifacts and their sidecars
  must match canonical expansion; an artifact may exist before its sidecar while a
  writer is in progress, but an orphan sidecar without its JSON artifact, a
  `planning-complete.sha256` without `planning-complete.json`, or any unexpected
  entry or symlinked child directory is `ErrCorrupt`. `ReadStateStrict`,
  `ReadTrialPlansStrict`, `ReadManifestStrict`, `ReadTrialStrict`,
  `ReadPairStrict`, and `Inspect` apply the same lifecycle-aware validation; before
  planning completion, planning sets and individual trials/pairs return
  `ErrIncomplete` rather than appearing complete.
- Lifecycle transitions are limited to `draft -> validated -> activated`.
  Creation, validation, and activation events are contiguous and legal; repeating
  a transition is rejected. An `activated` state is accepted only when event
  history ends in `validated -> activated`, `planning_complete` is true, a valid
  planning completion marker exists, manifest/plan hashes agree, and all persisted
  trial and pair artifacts strictly match canonical recomputation. `AppendEvent`,
  `Activate`, and every public strict reader (`ReadManifestStrict`,
  `ReadStateStrict`, `ReadTrialPlansStrict`, `ReadTrialStrict`, `ReadPairStrict`,
  `Inspect`) enforce the same lifecycle/activation invariant through shared
  non-recursive validation, including direct API calls that bypass `Activate`.
  `ReadManifestStrict` validates the lifecycle tree before returning a manifest;
  raw manifest decoding is private.
- State/event timestamps are monotonic: `state.updated_at` must not be earlier than
  the final lifecycle event time, and may be later because planning completion
  advances state without creating a lifecycle event. `AppendEvent` rejects an
  event timestamp earlier than the current `state.updated_at` before writing
  state or event. `Activate` validates its timestamp against
  `state.updated_at` (and therefore the validated marker/event timeline) before
  writing any artifact; a backward timestamp fails without modifying files. The
  planning completion marker timestamp must not be newer than `state.updated_at`.
- Manifest creation performs deterministic validation, fingerprinting, manifest
  serialization, size checks, and root preflight before creating any layout
  directory. A failure before layout creation leaves no experiment tree behind,
  so the experiment ID is not wedged and retry behavior is consistent. Once
  durable artifact creation starts, creation writes `experiment.json`,
  `experiment.sha256`, `state/experiment-state.json`, then the creation event.
  Faults between those writes leave fail-closed corrupt artifacts that are
  reported and never erased or silently repaired.
- Symlinks in any existing path component and non-regular artifact files are
  rejected. Reads are bounded regular-file reads; on Unix the opened file is also
  checked against the inspected file. Writes use exclusive creation where required
  and atomic per-file temp-file replacement with fsync and directory sync on Unix;
  event appends fsync the file and directory. Persisted JSON files are created
  without execute bits.
- Mutating operations and event appends take an exclusive non-blocking parent lock
  (`.apex/experiments/.experiment.lock`) so concurrent writers fail rather than
  interleave. On Unix this uses `flock`. Readers do not take locks: they are
  unsynchronized, may observe an in-progress writer's intermediate files, and rely
  on fail-closed verification (`ErrCorrupt`/`ErrIncomplete`, never silent repair)
  rather than snapshot isolation. Callers needing stable multi-read snapshots must
  serialize their own writers. Native Windows exclusive locking is not implemented
  in this phase: writing operations fail closed with `ErrLockUnsupported` rather
  than writing without exclusion. Windows AMD64 builds are cross-built and
  cross-build verified only; native Windows runtime behavior (locking, symlink
  protections, directory sync, and read behavior) has not been verified. Windows
  lacks the Unix `O_NOFOLLOW` open flag and its directory sync is a no-op.
- Threat model: the experiment store is trusted-local-user and trusted-local-
  filesystem storage. These checks do not protect against a hostile local process
  racing path replacement, files, or locks, and they do not claim to. Residual
  time-of-check/time-of-use windows remain between path/symlink checks, preflight
  existence checks, file stat/open, sidecar verification, and later rename or
  write operations; Unix file-identity checks narrow but do not eliminate them.
- Lifecycle state/event transitions use a durable journal in
  `state/transition.json`. The journal contains the prior state and event-prefix
  hash/count/byte length, exact intended next state, exact event, sequence, and a
  journal hash. It is written atomically and fsyncs the state directory before
  event/state completion. Recovery is performed under the experiment parent lock,
  verifies the journal hash and exact prior event-prefix bytes, appends only a
  complete matching event, then writes the journaled state and removes the journal
  after both artifacts verify. Repeated recovery is idempotent and historical event
  bytes before the intended transition are never rewritten. A pending journal is
  not accepted as a completed transition; strict readers return `ErrCorrupt` until
  it is recovered or explicitly judged corrupt.
- Crash boundaries are not multi-file transactional. Before intent persistence,
  neither state nor event changes. After intent, recovery can prove the unique
  outcome from the journal and exact event-prefix hash. If the event is absent or
  only a prefix exists, recovery removes only an incomplete suffix and appends the
  journaled event exactly once. If the event is complete and the prior state still
  exists, recovery writes the journaled next state. If the event and next state
  are both complete, recovery only removes the intent journal. Partial or corrupt
  journals, mismatched prefixes, extra ambiguous suffix bytes, or state neither
  equal to the prior nor next state fail closed with `ErrCorrupt`; recovery never
  guesses or discards valid history. `AppendEvent`, `Activate`, and manifest
  creation use this protocol. Fault injection covers intent, event, state, and
  completion boundaries.
- Manifest validation, fingerprinting, JSON serialization, and size checks happen
  before parent-lock acquisition. Filesystem-dependent experiment-root preflight
  and overwrite/immutability checks happen again after the lock is acquired.
  Creating the parent lock directory and lock file is therefore not an experiment
  artifact; a preflight rejection cannot create or wedge an experiment ID.
- Phase 5B claims no multi-file transaction. A crash or fault between individual
  writes can leave an incomplete or fail-closed corrupt state; corrupt evidence is
  preserved and reported, never silently rewritten or masked. The lifecycle
  journal provides deterministic recovery for state/event transitions, while
  planning-marker/state and unrelated artifact creation remain fail-closed
  single-artifact fault boundaries.
- No Agent, provider, benchmark run, statistics, scheduling, network, database, or
  web server is used by this subsystem.

## Example

See `benchmarks/examples/experiment-planning/experiment.yaml` for a planning-only
template shape with `block_size: 2`. Its placeholder hashes are not a real
executable experiment.
