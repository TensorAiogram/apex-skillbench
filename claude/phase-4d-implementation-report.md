# APEX-SkillBench — Phase 4D Implementation Report

## 1. Finding status

| Finding | Status | Summary |
|---|---|---|
| 4D.1 Evaluation build/persistence failures | Resolved | Build, snapshot, and persistence failures now return errors, append clear run errors, and transition to FAILED while preserving results and trace evidence. |
| 4D.2 Score/report units | Resolved | Markdown and human CLI output show percentage plus earned and maximum weight separately. |
| 4D.3 Signed comparison deltas | Resolved | Absolute baseline/Skill values remain non-negative; difference and relative fields allow finite signed values. |
| 4D.4 Experiment model/schema v2 | Implemented | New evaluation/comparison artifacts use v2; TaskID, DefinitionHash, fixture/agent/model compatibility, and exact target-Skill policy are represented. |
| 4D.5 Comparison ID traversal | Resolved | Strict comparison-ID validation occurs before filesystem path construction for read/write. |
| 4D.6 Recovery consistency | Improved | Recovery validates or classifies results artifacts and preserves complete/corrupt evidence with explicit interruption detail. |
| 4D.7 Submission snapshot failure | Resolved | Snapshot failure is fail-closed and transitions the evaluation to FAILED with `submission_snapshot_failed`. |
| 4D.8 Executable symlink escape | Resolved | Relative executable paths reject symlink components and non-executable final targets. |
| 4D.9 OpenCode runtime permissions | Explicitly unverified | Profile loading/serialization is tested, but runtime allow/deny precedence with real tool operations was not verified without model/provider requests. `ProfilePermissions` is therefore false. |
| 4D.10 Persistence integrity | Resolved | Hash is verified before decode; mismatched/partial artifacts are rejected; atomic writes sync files and Unix directories. Multi-file atomicity is not claimed. |
| 4D.11 Aggregate completion | Resolved | CompletedTasks is derived from the run lifecycle; failed/timed-out/cancelled tasks remain incomplete. |
| 4D.12 Token overflow | Resolved | Negative token inputs and input+output overflow are rejected. |
| 4D.13 Structural/evidence hashes | Implemented | Structural and evidence hashes are separate and documented. Structural excludes runtime durations/IDs/timestamps/measurements; evidence includes runtime evidence. |
| 4D.14 Definition/result alignment | Resolved | Stable check IDs are used; missing, duplicate, and unexpected check IDs are rejected. |
| 4D.15 OpenCode help detection | Resolved | Literal `\\n` joining is removed and feature layouts are tested. |
| P3 text safety/output cleanup | Resolved | UTF-8-safe truncation was added to process, contract, OpenCode, JSONL, and CLI excerpts. Positional inspect parsing is stricter and hard-coded recovery fallback was removed. |

## 2. Inspection reconciliation

The audit report named in the handoff was absent from the worktree, so final reconciliation used the detailed handoff plus current source. All 15 findings were confirmed or modified as implementation details required.

Key source findings were confirmed:
- Evaluation build/persistence failure propagation was incomplete.
- The old schema was v1 and needed v2 with explicit legacy handling.
- Baseline/no-Skill and exact treatment-Skill policies were absent.
- Recovery and executable resolution had consistency/security gaps.
- Timeout JSON stored only the effective task timeout and conflated it with run semantics.
- UTF-8 truncation existed in process, JSONL, adapter, and CLI output paths.

## 3. Files changed for Phase 4D

Primary implementation files:
- `internal/evaluation/model.go`, `build.go`, `report.go`, `comparison.go`, `persistence.go`
- `internal/evaluation/fsync_unix.go`, `internal/evaluation/fsync_windows.go`
- `internal/runner/evaluate.go`, `recover.go`, `executable.go`, `model.go`, `prepare.go`, `agent_run.go`
- `internal/agent/contract.go`, `process.go`
- `internal/agent/opencode/opencode.go`, `jsonl.go`
- `internal/cli/benchmark_evaluation.go`, `benchmark_exec.go`
- `docs/evaluation-scoring.md`, `docs/execution-engine.md`

Regression coverage was added or updated in evaluation, runner, agent, OpenCode, and CLI test packages. Existing pre-Phase-4D uncommitted work was preserved.

## 4. Schema v1/v2 behavior

- New evaluations and comparisons use schema v2.
- v1 is recognized as legacy and rejected for strict v1/v2 validation and new writes.
- Strict readers verify hash before decoding and return explicit legacy/unsupported schema errors rather than silently rewriting or reinterpreting v1 artifacts.
- v2 evaluation identity includes TaskID and DefinitionHash.
- v2 comparison identity includes TaskID and DefinitionHash.
- Legacy `deterministic_hash` remains as a compatibility field; v2 adds `structural_hash` and `evidence_hash`.

## 5. Timeout semantics

The compatibility `Execution.TimeoutSeconds` remains the effective task timeout for existing JSON consumers.

New fields distinguish:
- `task_timeout_seconds`: benchmark task deadline or 0 when absent.
- `run_timeout_seconds`: independent complete-run maximum, when configured.
- `run_started_at`: run start reference used for remaining run deadline calculation.

Effective task deadline is the earlier of task deadline and remaining run deadline. Evaluation and agent contexts enforce the earlier deadline. Individual check timeouts remain subordinate to the task/run context. Prepare no longer silently makes an operator default look like a run maximum.

## 6. Security fixes and limitations

- Comparison IDs are strict `comparison-` plus 16 lowercase hex characters; traversal, absolute paths, separators, and malformed values are rejected before path construction.
- Relative executable paths reject any symlink component and require an executable regular file.
- Submission snapshot failure is fail-closed.
- Evaluation and hash persistence are best-effort coordinated but not claimed to be truly multi-file atomic. Hash/JSON writes are individually atomic, and Unix directory fsync is used.
- OpenCode permission rules remain unchanged and are not described as an OS sandbox.
- Command and agent execution run with current-user permissions; no container or OS sandbox was added.
- Windows symlink runtime behavior is not runtime-verified; only cross-build verification was performed.

## 7. OpenCode permission probe status

Installed CLI: `/home/sina/.opencode/bin/opencode`, detected version `2.6.7`.

The repository contains an opt-in no-model probe (`APEX_OPENCODE_PROBE`) that calls `debug paths` and `debug agents`, verifies private path resolution and profile loading, and checks serialized rule effects. It does not exercise real tool authorization and is not a runtime enforcement proof.

No external model/provider request was made. No safe non-model probe was found that proves deny/allow precedence and file-path restrictions through real tool operations. Therefore:
- `ProfilePermissions` remains false/unverified.
- The profile-loading tests only verify profile loading/serialization.
- Runtime permissions are not claimed as verified.

## 8. Regression tests added

Added or updated regressions cover:
- v2 required DefinitionHash and legacy rejection.
- Structural/evidence hashes and duration/evidence differences.
- Signed token-delta persistence and strict validation.
- Baseline target-Skill and exact treatment-Skill policy.
- Comparison ID traversal.
- UTF-8-safe bounded text/process/JSONL behavior.
- Relative executable symlink escape.
- Timeout field separation.
- Complete/corrupt/interrupted recovery evidence preservation.
- Mismatched hash and partial evaluation artifact rejection.
- OpenCode help-layout feature detection.

## 9. Exact verification commands and results

Executed successfully:
- `gofmt -l .` — no output.
- `go vet ./...` — passed.
- `go test -count=1 ./...` — passed.
- `go test -race ./...` — passed.
- `go build ./...` — passed.
- `GOOS=windows GOARCH=amd64 go build -o /tmp/apex-windows.exe ./cmd/apex` — passed cross-build only; Windows binary not runtime-tested.
- `git diff --check` — passed.
- `go run ./cmd/apex benchmark validate benchmarks/examples/python-maintenance` — valid, 0 errors, 0 warnings.
- `go run ./cmd/apex benchmark validate benchmarks/examples/agent-fix` — valid, 0 errors, 0 warnings.

Race testing initially exposed timeout-sensitive runner failures. They were traced to accidental conflation of operator/task timeout with a run maximum; the model was corrected and `go test -race ./...` passed after rerun.

Tests not executed:
- OpenCode runtime permission tool-operation probe was not executed without the opt-in environment and was not safe to execute without model/provider independence being established.
- Windows runtime tests were not run.

## 10. Remaining risks

- OpenCode runtime permission behavior remains unverified.
- Evaluation/comparison multi-file persistence is coordinated by hash checks but is not a true atomic transaction across JSON and hash files.
- Complete v1 migration is intentionally unsupported; legacy artifacts receive explicit rejection rather than silent reinterpretation.
- The run timeout model now has explicit fields, but independent run maximum configuration integration should be expanded through CLI/config if future operator configuration exposes it directly.
- Windows symlink and process behavior require native runtime tests; cross-build only provides compile coverage.
- `submission_snapshot_failed` is fail-closed for submission snapshots, but snapshot or filesystem changes outside the prepared workspace may still be constrained by platform races.

## 11. Git safety and completion status

No commit was created. No reset, clean, checkout-over, stash, rebase, history rewrite, or other destructive Git operation was performed. All Phase 4D source and test changes remain in the uncommitted worktree.

No P0 finding remains unresolved: build, snapshot, and persistence failures are fail-closed; scoring units, signed deltas, schema v2, and task identity policy are implemented. The remaining OpenCode runtime permission verification is recorded as an unavoidable exception, not as a passed security claim.
