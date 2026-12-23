# APEX-SkillBench — Phase 5B Implementation Report

## 1. Implemented functionality

Phase 5B implemented a planning-only experiment subsystem:

- experiment schema v1 and strict YAML parsing;
- immutable experiment manifests separate from mutable state;
- separate experiment state and append-only event records;
- TrialPlan, PlannedPair, randomization, and planning persistence types;
- strict semantic validation and explicit paired/unpaired design;
- stable condition, experiment, TrialPlan, pair, and plan fingerprints;
- deterministic `block_shuffle_v1` randomization with explicit seed/block metadata;
- trial-plan expansion and paired/unpaired planning;
- hash-before-decode and bounded persisted JSON reads;
- symlink/traversal and ID/path safety checks;
- CLI commands `apex experiment init`, `validate`, and `inspect`;
- planning-only documentation and example;
- no Agent execution, provider request, run creation, statistics, retry execution, or scheduling.

## 2. Package structure

Added:

- `internal/experiment/model.go`
- `internal/experiment/schema.go`
- `internal/experiment/manifest.go` was not needed; manifest persistence is implemented in `persistence.go` and `model.go`.
- `internal/experiment/validate.go`
- `internal/experiment/fingerprint.go`
- `internal/experiment/pairing.go`
- `internal/experiment/persistence.go`
- `internal/experiment/lifecycle.go`
- `internal/experiment/trial.go`
- `internal/experiment/randomization.go`
- `internal/experiment/storage.go`
- `internal/experiment/strictjson.go`
- `internal/experiment/lock.go`
- `internal/experiment/lock_unix.go`
- `internal/experiment/lock_windows.go`
- `internal/experiment/open_unix.go`
- `internal/experiment/open_windows.go`
- `internal/experiment/fsync_unix.go`
- `internal/experiment/fsync_windows.go`
- `internal/experiment/experiment_test.go`

The package does not import OpenCode or provider-specific code.

## 3. Schema examples

The example is in:

- `benchmarks/examples/experiment-planning/experiment.yaml`
- `benchmarks/examples/experiment-planning/README.md`

The format is documented in:

- `docs/experiment-format.md`

Generated template hashes are illustrative. They must not be interpreted as actual benchmark or Skill evidence.

## 4. CLI examples

```sh
apex experiment init
apex experiment init experiments/example.yaml
apex experiment validate experiments/example.yaml
apex experiment validate experiments/example.yaml --json
apex experiment inspect <experiment-id>
apex experiment inspect <experiment-id> --json
apex experiment inspect experiment.json --json
```

The CLI never executes benchmark checks or Agents.

## 5. Test results

Executed successfully:

- `go test -count=1 ./...`
- `go test -race -count=1 ./...`
- `go vet ./...`
- `go build ./...`
- `GOOS=windows GOARCH=amd64 go build ./...` (cross-build only; no native Windows runtime verification)
- `git diff --check`
- `gofmt -l .`
- `go test -count=25 ./internal/experiment`
- `go run ./cmd/apex experiment init <temp-path>`
- overwrite refusal for a second `experiment init` to the same path
- `go run ./cmd/apex experiment validate benchmarks/examples/experiment-planning/experiment.yaml --json`

The example validation reported 8 trials and 4 pairs.

No external model/provider call was made.

## 6. Security findings

Implemented defenses include:

- strict experiment and CLI identifier validation;
- traversal and absolute-path rejection;
- symlink rejection for experiment roots and persisted files;
- bounded experiment YAML/JSON reads;
- strict YAML decoding and duplicate-key rejection;
- strict JSON decoding with unknown-field rejection;
- hash-before-decode manifest/plan/pair verification;
- immutable manifest and plan no-overwrite behavior;
- atomic individual file writes and Unix directory sync;
- append-only planning event writes;
- no shell execution or network/provider code in the planning package.

The implementation does not claim multi-file atomicity.

## 7. Determinism evidence

The `block_shuffle_v1` algorithm:

- uses a documented algorithm name and version;
- derives shuffle values with canonical JSON SHA-256 inputs;
- uses fixed Fisher-Yates order;
- processes block ranges in deterministic order;
- persists original and randomized trial order;
- persists seed availability and block size;
- does not use Go global random state or map iteration order.

Repeated package tests and repeated planning tests produced stable hashes/IDs in normal test runs.

Seed values are planning metadata only and do not establish provider/model seed enforcement.

## 8. Compatibility assessment

Preserved unchanged:

- benchmark schema v1;
- Run schema v1;
- Evaluation schema v2;
- Comparison schema v2;
- existing Skill validation;
- existing runner/evaluation semantics.

Experiment schema v1 is separate and does not reinterpret existing artifacts.

## 9. Remaining limitations

- A real suite/task/fixture hash must replace example placeholders.
- Experiment activation API exists but is not exposed by the Phase 5B CLI.
- Trial and Attempt execution state types are not fully implemented; 5B plans only.
- Pair planning supports a control-to-treatment pairing model and should be generalized in a later phase for multiple treatment conditions if required.
- Provider-resolved models and sampling remain unknown unless explicitly supplied.
- No real provider seed guarantees are inferred.
- No statistical analysis or inferential conclusions are implemented.
- Windows AMD64 is cross-build verified only; native Windows runtime locking, symlink behavior, read behavior, and directory sync were not tested. Writes fail closed with `ErrLockUnsupported` on Windows; Unix `O_NOFOLLOW` and directory fsync behavior are not available there.
- Readers are intentionally unsynchronized and can observe in-progress multi-file writes; verification fails closed instead of providing snapshot isolation. The persisted store assumes a trusted local user and filesystem and does not claim protection against hostile local processes or eliminate residual check/use TOCTOU windows.
- There is no database or scheduling worker.

## 10. Changed and untracked files

Changed:

- `README.md`
- `internal/cli/root.go`

Added:

- `benchmarks/examples/experiment-planning/README.md`
- `benchmarks/examples/experiment-planning/experiment.yaml`
- `docs/experiment-format.md`
- `internal/cli/experiment.go`
- `internal/cli/experiment_test.go`
- `internal/experiment/experiment_test.go`
- `internal/experiment/fingerprint.go`
- `internal/experiment/fsync_unix.go`
- `internal/experiment/fsync_windows.go`
- `internal/experiment/lifecycle.go`
- `internal/experiment/lock.go`
- `internal/experiment/lock_unix.go`
- `internal/experiment/lock_windows.go`
- `internal/experiment/model.go`
- `internal/experiment/open_unix.go`
- `internal/experiment/open_windows.go`
- `internal/experiment/pairing.go`
- `internal/experiment/persistence.go`
- `internal/experiment/randomization.go`
- `internal/experiment/schema.go`
- `internal/experiment/storage.go`
- `internal/experiment/strictjson.go`
- `internal/experiment/trial.go`
- `internal/experiment/validate.go`
- `claude/phase-5b-implementation-report.md`

## 11. Agent/provider safety

No real Agent, model, or provider was executed.

No real benchmark Run was created.

No provider credential or model request was used.

## 12. Git safety

No files were staged or committed.

No reset, clean, checkout, stash, rebase, or history rewrite was performed.

All Phase 5B changes remain uncommitted.

## 13. Independent audit remediation

The independent audit's P0/P1/P2 findings were checked against the implementation.
Confirmed and remediated in source and tests:

- Paired designs now require exactly one control and one treatment.
- Paired randomization uses complete pair units; `block_size` counts consecutive units (pairs for paired designs), and complete pairs are never split across blocks.
- Trial plans use final planned order before individual plan fingerprint generation.
- Manifest, structural, condition, state, trial, pair, plan, and sidecar integrity checks were added.
- Planning has a completion marker and strict incomplete/corrupt distinction.
- State has a state hash and strict state/manifest/event consistency checks.
- Event sequences are contiguous and append sequence is derived from history.
- Parallel initialization uses a parent experiment lock; unsupported Windows locking fails closed.
- Destructive `RemoveAll(root)` failure cleanup was removed.
- Duplicate, missing, alias, multiple-document, sampling, prompt, and permission validations were strengthened.
- Strict trial/pair readers and aggregate PlanHash validation were added.
- `validated -> draft` is no longer allowed.
- CLI inspect enforces regular-file and size bounds for manifest paths.

Regression tests added for paired policy, block size, fixed-seed vectors, corruption,
state mismatch, event sequences, planning completeness, concurrent initialization,
and CLI strictness.

Remaining limitations:

- Native Windows runtime locking, symlink behavior, and read behavior require
  native verification; only the Windows AMD64 cross-build is verified.
- Parent locks use Unix flock and fail closed on Windows; readers are
  unsynchronized, and the store assumes trusted local users/filesystems with
  residual TOCTOU exposure (no hostile-local-process protection claim).
- Pair/Trial persistence uses individually atomic writes plus a completion marker,
  not a multi-file transaction.
- Native crash recovery is fault-injection-tested only where practical.

## 14. Post-remediation verification

- `go test -count=1 ./...` passed.
- `go test -race ./...` passed.
- `go vet ./...` passed.
- `go build ./...` passed.
- Windows AMD64 cross-build passed only as a cross-build; no Windows runtime behavior was verified.
- `git diff --check` passed.
- `gofmt -l .` produced no output.
- `go test -count=25 ./internal/experiment` passed.
- The planning example validated with 8 trials and 4 pairs.

## 15. Subsequent remediation pass

A later audit remediation pass tightened the implementation further:

- centralized pairing compatibility in `BuildPairs`/`PairCompatibility` across
  adapter, permissions, provider/model, sampling, prompt, and environment identity;
- made planning completion marker, plan hash, state, and artifact relationships
  strictly validated, with fail-closed incomplete/corrupt distinctions;
- replaced block randomization with versioned rejection-sampled SHA-256 raw digest
  bytes and documented `block_size` as consecutive unit count;
- added duplicate JSON-key rejection, bounded reads, symlink/child-directory checks,
  exclusive-safe template writes, lock coverage, and atomic preflights for
  immutable planning paths;
- added adversarial/fault/fuzz tests for semantic tampering with recomputed
  sidecars, pair fairness, marker/state/event disagreement, lock exclusion,
  interruption, symlinks, size bounds, and CLI strictness;
- updated the example to `block_size: 2` and refreshed the format documentation.

## 16. Round 2 audit remediation

Round 2 findings were remediated in the still-uncommitted Phase 5B work:

- **P1-1 activation invariant:** `ACTIVATED` now requires validated event
  history, `planning_complete`, a valid completion marker, matching
  manifest/plan hashes, and strictly valid trial/pair artifacts. Enforced in
  `ReadStateStrict`, `ReadTrialPlansStrict`, `AppendEvent`, `Activate`, and
  `Inspect` via `validateActivationPreconditions` and plan artifact validation.
  Direct API bypass tests are in `TestActivationRequiresCompletedPlanningInvariant`.
- **P1-2 JSON manifest inspection:** `ValidatePersistedManifest` /
  `validatePersistedFingerprints` preserve supplied `manifest_hash`,
  `structural_hash`, and condition fingerprints, recompute expected values on a
  clone, and reject missing/malformed/stale/tampered values without mutating
  evidence. CLI JSON inspect uses this path before expansion; YAML definitions
  continue to derive fingerprints. Tamper tests cover name, hashes, condition
  fingerprints, and nested condition data in `TestExperimentInspectJSONPersistedFingerprintTamper`.
- **P2-1 sampling availability pairing:** `SamplingAvailability` is compared by
  pair compatibility, included in `model.sampling_availability` match factors,
  and covered by condition fingerprints; adversarial coverage added.
- **P2-2 fabricated plan sets:** `BuildPairs` and `PairCompatibility` compare
  supplied sets against canonical `Expand` output via non-recursive
  `expandTrialPlans`/`buildPairsFromCanonicalSet`; adversarial tests cover
  fabricated IDs, fingerprints, seeds, orders, blocks, randomization metadata,
  and plan hashes.
- **P2-3 missing artifact classification:** missing state or manifest with other
  experiment artifacts (including stray root files and markers) is `ErrCorrupt`;
  `ErrNotFound` is limited to genuinely absent experiments. Tests cover state,
  manifest, marker, and stray-root cases.
- **P2-4/P2-5 lifecycle timestamps and fault behavior:** `AppendEvent` rejects
  timestamps predating `state.updated_at` before writes; `Activate` validates
  backward timestamps before any write; planning marker/state timestamps are
  coherent; `WriteManifest` orders manifest, sidecar, state, then event. Fault
  injection covers manifest creation, planning, both activation transitions, and
  event writes. No multi-file transactionality is claimed.
- **P2-6/P2-7 consistency and limitations:** writers use the exclusive parent
  lock; readers remain unsynchronized and are documented as fail-closed without
  snapshot isolation. Documentation now states trusted-local-user/filesystem
  assumptions, residual TOCTOU windows, and no hostile-local-process protection.
- **P2-8/P3 persistence edge cases:** raw invalid UTF-8 JSON/YAML and all
  persisted user-controlled strings are rejected; strict JSON decoding uses
  `json.Number` so supported sampling numbers round-trip without precision loss;
  scanner/token-size errors are `ErrCorrupt`; randomization invalid-unit fixtures
  reach duplicate-ID and mixed-unit-type branches; unexpected-artifact and
  nil/empty environment metadata tests were added.
- **Documentation corrections:** activation invariant, YAML/JSON inspection
  semantics, state/event timestamp rules, randomization counter behavior,
  concurrent-reader/TOCTOU limitations, Windows cross-build-only verification,
  and the added-files inventory were corrected in `docs/experiment-format.md`,
  `README.md`, and this report.
- **P2 persistence hardening:** lifecycle state/event transitions now use a
  durable, hash-bound `state/transition.json` journal shared by `AppendEvent`,
  `Activate`, and manifest creation. Recovery verifies the exact prior event prefix,
  completes or rolls back only an incomplete journaled event suffix, writes the
  journaled state, and removes the journal only after both artifacts agree.
  Strict readers reject pending journals. Deterministic manifest preflight now runs
  before parent-lock acquisition; filesystem-dependent overwrite checks remain
  locked and fail closed.
