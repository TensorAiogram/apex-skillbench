# Strict Isolation Lifecycle (Canonical Annex)

**Document version:** 1.0
**Status:** CANONICAL ANNEX / NORMATIVE ELABORATION / PURE VALIDATION ONLY
**Parent authority:** `docs/phase-5c.2b-linux-deployment-spec.md` v3.0. Parent wins on conflict.
**Machine-checked table:** `internal/strict/lifecycle.go`; tests in `internal/strict/lifecycle_test.go`.

## 1. State set

`ADMITTED`, `CLAIMED`, `DISPATCH_INTENT`, `START_REJECTED_NO_CREATE`, `UNIT_CREATED`, `WORKLOAD_STARTED`, `SUPERVISING`, `STOP_INTENT`, `STOP_OBSERVED`, `QUIESCENCE_VERIFIED`, `SNAPSHOT_CREATED`, `SNAPSHOT_VERIFIED`, `SNAPSHOT_PUBLISHED`, `EVALUATION_ADMITTED`, `EVALUATING`, `EVALUATION_QUIESCENCE_VERIFIED`, `COMPLETED`, `FAILED`, `TIMED_OUT`, `CANCELLED`, `INDETERMINATE`, `HALTED`, `CLEANUP_PENDING`, `RELEASED`, `QUARANTINED`.

Terminal result states are `COMPLETED`, `FAILED`, `TIMED_OUT`, `CANCELLED`, `HALTED`. `INDETERMINATE` is non-terminal and only proceeds to `HALTED`. Cleanup is separate: every terminal result state has exactly one outgoing transition, to `CLEANUP_PENDING`, then `RELEASED` or `QUARANTINED`. Cleanup terminal states have no outgoing transitions.

## 2. Contradictions removed from v2.2

1. Removed `TIMED_OUT -> STOP_INTENT` and `CANCELLED -> STOP_INTENT`. A timeout/cancel reason is recorded at `SUPERVISING -> STOP_INTENT`; outcome states commit only after snapshot publication and terminal evidence.
2. Added `EVALUATION_ADMITTED` and `EVALUATION_QUIESCENCE_VERIFIED`; an evaluation result cannot be committed directly from `EVALUATING`.
3. Snapshot publication is mandatory for every terminal outcome and evaluation admission.
4. Terminal result states never go directly to `[*]`; cleanup is mandatory.

## 3. Transition table

Every edge has one authority. `AllowsRetry` is false for every row.

| From | To | Sole authority | Durable intent | Completion record | Crash recovery | Retry |
|---|---|---|---|---|---|---|
| `ADMITTED` | `CLAIMED` | `apex-orchestrator` | durable owner/fencing claim | claimed state surviving restart | roll forward the durable claim or hold INDETERMINATE; never launch a workload | forbidden |
| `ADMITTED` | `FAILED` | `apex-orchestrator` | proven pre-dispatch failure | terminal failure record | reconcile no-create proof; do not create a unit | forbidden |
| `ADMITTED` | `INDETERMINATE` | `apex-orchestrator` | ambiguous admission recovery | indeterminate record | halt and quarantine rather than guessing; never launch | forbidden |
| `CLAIMED` | `DISPATCH_INTENT` | `apex-orchestrator` | fenced dispatch intent with unit, slot, cgroup, boot and digest bindings | fsynced dispatch intent | query exact unit identity; never repeat a start blindly | forbidden |
| `CLAIMED` | `FAILED` | `apex-orchestrator` | proven pre-dispatch abort | terminal failure record | reconcile no-create proof; do not create a unit | forbidden |
| `CLAIMED` | `INDETERMINATE` | `apex-orchestrator` | ambiguous claim recovery | indeterminate record | halt and quarantine rather than guessing; never launch | forbidden |
| `DISPATCH_INTENT` | `UNIT_CREATED` | `unit-controller` | exact fixed unit creation with consumed capability | unit/invocation/cgroup identity record | lost reply: reconcile exact unit name and identity; never repeat start | forbidden |
| `DISPATCH_INTENT` | `START_REJECTED_NO_CREATE` | `unit-controller` | durable controller rejection proving no unit was created | no-unit proof record | re-query exact unit identity; never retry the same attempt | forbidden |
| `DISPATCH_INTENT` | `INDETERMINATE` | `apex-orchestrator` | dispatch reply or identity ambiguity | indeterminate record | halt or quarantine unresolved unit state; never blind retry | forbidden |
| `UNIT_CREATED` | `WORKLOAD_STARTED` | `apex-supervisor` | observed workload exec matching exact unit, UID, cgroup and mount identity | start observation record | reconcile exact unit/cgroup; never repeat start | forbidden |
| `UNIT_CREATED` | `INDETERMINATE` | `apex-supervisor` | unit identity or observation contradiction | contradiction record | halt and quarantine; never adopt a guessed unit | forbidden |
| `START_REJECTED_NO_CREATE` | `FAILED` | `apex-orchestrator` | commit terminal failure from durable no-create proof | terminal failure record | roll forward the recorded terminal failure; no retry | forbidden |
| `WORKLOAD_STARTED` | `SUPERVISING` | `apex-supervisor` | begin supervision of the exact workload scope | supervision record | continue exact scope reconciliation after restart; no evaluation | forbidden |
| `WORKLOAD_STARTED` | `INDETERMINATE` | `apex-supervisor` | workload observation contradiction | contradiction record | halt and quarantine; never adopt or restart the scope | forbidden |
| `SUPERVISING` | `STOP_INTENT` | `apex-orchestrator` | authorized timeout, cancellation or explicit stop with bounded stop policy | stop intent record | reconcile exact stop request; never retry the workload | forbidden |
| `SUPERVISING` | `QUIESCENCE_VERIFIED` | `apex-supervisor` | natural exit and complete scope drain proved | quiescence evidence record | re-query exact unit/cgroup/boot scope; never treat process-group exit as drain | forbidden |
| `SUPERVISING` | `INDETERMINATE` | `apex-supervisor` | contradiction or inaccessible scope during supervision | contradiction record | halt and quarantine; never restart | forbidden |
| `STOP_INTENT` | `STOP_OBSERVED` | `apex-supervisor` | exact unit stop job observed | stop observation record | lost reply: re-query exact stop job/unit; no workload retry | forbidden |
| `STOP_INTENT` | `INDETERMINATE` | `apex-supervisor` | stop request ambiguity | indeterminate record | halt and quarantine; bounded exact stop only if identity is proven | forbidden |
| `STOP_OBSERVED` | `QUIESCENCE_VERIFIED` | `apex-supervisor` | exact unit and cgroup scope drained; workload write authority revoked | quiescence evidence record | re-query exact scope; stop observation alone is never quiescence | forbidden |
| `STOP_OBSERVED` | `INDETERMINATE` | `apex-supervisor` | bounded stop/drain failed or scope contradicted | indeterminate record | halt and quarantine; no snapshot or evaluation | forbidden |
| `QUIESCENCE_VERIFIED` | `SNAPSHOT_CREATED` | `apex-collector` | approved collector stages a copy after quiescence | staged manifest with per-file and root hashes | resume only the exact staging identity or discard it; never expose partial output | forbidden |
| `QUIESCENCE_VERIFIED` | `INDETERMINATE` | `apex-orchestrator` | no safe collector/write-revocation owner or staging failure | indeterminate record | halt and quarantine; do not evaluate partial output | forbidden |
| `SNAPSHOT_CREATED` | `SNAPSHOT_VERIFIED` | `apex-collector` | staged copy fully verified against its manifest | staged verification record | resume exact verification or reject the staging; never evaluate before publication | forbidden |
| `SNAPSHOT_CREATED` | `INDETERMINATE` | `apex-orchestrator` | staged snapshot verification failure | indeterminate record | halt and quarantine; discard unverified staging | forbidden |
| `SNAPSHOT_VERIFIED` | `SNAPSHOT_PUBLISHED` | `apex-evidence` | evidence owner atomically publishes the exact verified snapshot | published digest and fsynced rename record | reconcile evidence path and digest; roll forward only when both are proven | forbidden |
| `SNAPSHOT_VERIFIED` | `INDETERMINATE` | `apex-orchestrator` | snapshot publication failure | indeterminate record | halt and quarantine; never evaluate an unpublished snapshot | forbidden |
| `SNAPSHOT_PUBLISHED` | `EVALUATION_ADMITTED` | `apex-orchestrator` | evaluation admitted against the exact published snapshot | evaluation admission binding snapshot digest | reconcile exact evaluator unit; never evaluate a different snapshot | forbidden |
| `SNAPSHOT_PUBLISHED` | `COMPLETED` | `apex-orchestrator` | commit success when no evaluation is required and terminal evidence exists | terminal success record | roll forward terminal record; no retry | forbidden |
| `SNAPSHOT_PUBLISHED` | `FAILED` | `apex-orchestrator` | commit known workload failure with terminal evidence | terminal failure record | roll forward terminal record; no retry | forbidden |
| `SNAPSHOT_PUBLISHED` | `TIMED_OUT` | `apex-orchestrator` | commit timeout outcome only after the required snapshot is published | terminal timeout record | roll forward terminal record; never restart the workload | forbidden |
| `SNAPSHOT_PUBLISHED` | `CANCELLED` | `apex-orchestrator` | commit cancellation outcome only after the required snapshot is published | terminal cancellation record | roll forward terminal record; never restart the workload | forbidden |
| `SNAPSHOT_PUBLISHED` | `INDETERMINATE` | `apex-orchestrator` | contradictory terminal evidence after publication | indeterminate record | halt and quarantine; no second evaluation | forbidden |
| `EVALUATION_ADMITTED` | `EVALUATING` | `apex-orchestrator` | start exact admitted evaluator scope | evaluator unit identity record | reconcile exact evaluator unit; never repeat evaluation blindly | forbidden |
| `EVALUATION_ADMITTED` | `INDETERMINATE` | `apex-orchestrator` | evaluator start ambiguity | indeterminate record | halt and quarantine; no evaluator retry | forbidden |
| `EVALUATING` | `EVALUATION_QUIESCENCE_VERIFIED` | `apex-supervisor` | evaluator scope drained and result record captured | phase-tagged evaluator quiescence evidence | re-query exact evaluator scope; no final result before drain | forbidden |
| `EVALUATING` | `INDETERMINATE` | `apex-orchestrator` | evaluator result or scope ambiguity | indeterminate record | halt and quarantine; no second evaluation | forbidden |
| `EVALUATION_QUIESCENCE_VERIFIED` | `COMPLETED` | `apex-orchestrator` | commit trusted passing evaluation result after evaluator quiescence | terminal success record | roll forward terminal record; no retry | forbidden |
| `EVALUATION_QUIESCENCE_VERIFIED` | `FAILED` | `apex-orchestrator` | commit trusted failing evaluation result after evaluator quiescence | terminal failure record | roll forward terminal record; no retry | forbidden |
| `EVALUATION_QUIESCENCE_VERIFIED` | `TIMED_OUT` | `apex-orchestrator` | commit evaluation timeout after evaluator quiescence and publication | terminal timeout record | roll forward terminal record; no retry | forbidden |
| `EVALUATION_QUIESCENCE_VERIFIED` | `CANCELLED` | `apex-orchestrator` | commit evaluation cancellation after evaluator quiescence and publication | terminal cancellation record | roll forward terminal record; no retry | forbidden |
| `EVALUATION_QUIESCENCE_VERIFIED` | `INDETERMINATE` | `apex-orchestrator` | contradictory evaluator result or terminal evidence after quiescence | indeterminate record | halt and quarantine; no second evaluation | forbidden |
| `INDETERMINATE` | `HALTED` | `apex-orchestrator` | irreversible logical halt | halt record with no clear path | crash remains halted; quarantine, never retry | forbidden |
| `COMPLETED` | `CLEANUP_PENDING` | `apex-supervisor` | begin cleanup after terminal result | cleanup intent record | resume exact cleanup or quarantine; never release a slot without proof | forbidden |
| `FAILED` | `CLEANUP_PENDING` | `apex-supervisor` | begin cleanup after terminal result | cleanup intent record | resume exact cleanup or quarantine; never release a slot without proof | forbidden |
| `TIMED_OUT` | `CLEANUP_PENDING` | `apex-supervisor` | begin cleanup after terminal result | cleanup intent record | resume exact cleanup or quarantine; never release a slot without proof | forbidden |
| `CANCELLED` | `CLEANUP_PENDING` | `apex-supervisor` | begin cleanup after terminal result | cleanup intent record | resume exact cleanup or quarantine; never release a slot without proof | forbidden |
| `HALTED` | `CLEANUP_PENDING` | `apex-supervisor` | begin cleanup after terminal result | cleanup intent record | resume exact cleanup or quarantine; never release a slot without proof | forbidden |
| `CLEANUP_PENDING` | `RELEASED` | `apex-supervisor` | fenced slot release after complete cleanup proof | release record with empty verified scope | revalidate no live unit or residue before slot reuse; crash remains pending | forbidden |
| `CLEANUP_PENDING` | `QUARANTINED` | `apex-supervisor` | permanent quarantine when cleanup cannot be proved | quarantine record | crash remains quarantined; never reuse the identity | forbidden |

## 4. Guard requirements

`ValidateTransition` consumes a `GuardContext` of structured proof records; no guard is supplied by a bare caller boolean. Every proof is validated against the exact workload/evaluator expectation and digest bindings.

| Transition group | Required guards |
|---|---|
| `ADMITTED/CLAIMED -> FAILED` | structured `NoCreateProof` bound to exact attempt/workload identity and expectation |
| `SUPERVISING -> STOP_INTENT` | structured `StopIntentEvidence` with authorized stop reason (`timeout`, `cancel`, `manual`), policy hash, decision source and RFC3339 time |
| `SUPERVISING/STOP_OBSERVED -> QUIESCENCE_VERIFIED` | exact identity quiescence proof: explicit `cgroup.events populated=0`, `scope_populated=false`, zero live processes, no pending start/stop, workspace write authority revoked by an explicitly approved owner, matching Attempt/slot/unit/slice/invocation/cgroup/boot/fencing, observation source and RFC3339 time |
| `QUIESCENCE_VERIFIED -> SNAPSHOT_CREATED` | quiescence proof + staged manifest |
| `SNAPSHOT_CREATED -> SNAPSHOT_VERIFIED` | staged manifest + content verification report (root hash, manifest digest, file counts, limitations) and valid root hash; report authenticity remains `not_established` |
| `SNAPSHOT_VERIFIED -> SNAPSHOT_PUBLISHED` | verified staged manifest + integrity report + structured `SnapshotPublication` binding exact root hash, manifest digest and identity |
| `SNAPSHOT_PUBLISHED -> *` | published snapshot proof + valid root hash; evaluation admission only through `EVALUATION_ADMITTED` with structured `EvaluationRequirementEvidence` and `evaluation_required=true`; terminal outcome also needs structured `TerminalEvidence`; `COMPLETED` (no-eval) needs `evaluation_required=false`; `FAILED` needs structured `WorkloadFailureEvidence`; `TIMED_OUT`/`CANCELLED` need matching structured stop intent |
| `EVALUATION_ADMITTED -> EVALUATING` | published snapshot proof + valid root hash |
| `EVALUATING -> EVALUATION_QUIESCENCE_VERIFIED` | published snapshot proof + phase-tagged `evaluator` quiescence proof sharing the workload attempt, nonce, slot, boot and fencing generation, with exact approved revocation owner |
| `EVALUATION_QUIESCENCE_VERIFIED -> COMPLETED/FAILED` | published snapshot proof, structured terminal evidence, structured `EvaluationEvidence` with `trusted_harness` trust class, matching passed/failed outcome, evaluator phase identity matching quiescence, and published snapshot root hash + manifest digest binding; submission-controlled/unverified/unavailable outcomes are rejected |
| `EVALUATION_QUIESCENCE_VERIFIED -> TIMED_OUT/CANCELLED` | published snapshot proof, structured terminal evidence, matching evaluation outcome bound to the published snapshot, evaluator quiescence and `trusted_harness` trust class |
| `CLEANUP_PENDING -> RELEASED` | structured passing `CleanupProof`: exact Attempt/unit/slot/boot/fencing identity matching both `CleanupExpectation` and the active workload `QuiescenceExpectation`, zero remaining processes, residue removed, slot reset |
| `CLEANUP_PENDING -> QUARANTINED` | printable structured quarantine reason and no passing cleanup proof; an optional failed cleanup proof is validated and must not pass; cleanup identity must still match the active workload `QuiescenceExpectation` |
| `INDETERMINATE -> HALTED` | no guard; irreversible, no clear path |

No proof is optional and no guard can be supplied by an unauthorized actor. `ValidateTransition` rejects disallowed pairs, unknown authorities, wrong authority, missing/contradictory proof, and passing cleanup proof on quarantine. `ValidateLifecycleTable` rejects duplicate edges, unknown states/authorities/guards, retry permission, missing intent/completion/recovery, and malformed terminal/cleanup structure. `Transitions` and `LookupTransition` return deep copies so mutating returned guards cannot alter the canonical table. `ValidateStopReasonForAction` accepts only `timeout`, `cancel` or `manual`.

## 5. Crash-window recovery

| Window | Recovery rule |
|---|---|
| Before `UNIT_CREATED` reply | Query exact deterministic unit name/identity; never repeat start; ambiguous reply -> `INDETERMINATE` |
| `START_REJECTED_NO_CREATE` | Requires durable no-unit proof; otherwise `INDETERMINATE` |
| Lost start reply | Reconcile exact unit/invocation; no duplicate start; fake tests assert start effect count remains one |
| Supervisor crash during supervision | Reconcile exact unit/cgroup/boot; live proven scope may be stopped once; unresolved -> HALT/quarantine |
| Stop lost/ambiguous reply | Query exact stop/unit; no workload retry; drain must still be proven |
| Reboot before publication | In-flight output invalid; attempt HALTS unless immutable snapshot already published; no automatic restart |
| Snapshot staging interruption | Uncommitted staging; resume only exact staging identity or discard |
| Publication rename complete but state missing | Reconcile path and digest; roll forward only if both proven |
| Capability/replay uncertainty (Option B) | Refuse all privileged operations if ledger missing/corrupt/rolled back; halt/quarantine |
| Cleanup failure | Remain `CLEANUP_PENDING` -> `QUARANTINED`; never release slot |

## 6. Legacy state mapping

| Legacy (5C.2A schema 1) | Canonical | Condition / semantics |
|---|---|---|
| `ADMITTED` | `ADMITTED` | admission only; never process evidence |
| `CLAIMED` | `CLAIMED` | ownership/fencing only; never process/unit evidence |
| `ABORTED` | `FAILED` | only with durable proven-no-launch proof and no observed launch; requires cleanup |
| `ABORTED` | `INDETERMINATE` | no proof, observed launch or contradiction; then `HALTED` |
| `INDETERMINATE` | `HALTED` | terminal; cannot be cleared; requires cleanup |

Ambiguous/corrupt records and pending legacy transactions reject the whole migration and preserve source. See `docs/strict-isolation-store-migration.md`.

## 7. Current implementation boundary

`internal/strict/lifecycle.go` is pure validation; no existing CLI, runner, store or evaluator state machine is changed. `internal/strict/strictfake` simulates Broker/Supervisor/Collector/EvidenceStore faults and lost replies without OS side effects. Runtime lifecycle enforcement remains blocked and unauthorized.

## 8. Phase 5C.2C audit clarification

- Guard proof fields are typed records (`NoCreateProof`, `StopIntentEvidence`, `QuiescenceEvidence`, `SnapshotManifest`, `IntegrityReport`, `SnapshotPublication`, `TerminalEvidence`, `WorkloadFailureEvidence`, `EvaluationRequirementEvidence`, `EvaluationEvidence`, `CleanupProof`) with schema, identity, digest and timestamp validation; caller booleans are not accepted as transition proof.
- Release and quarantine cleanup guards require exact agreement between `CleanupExpectation`, `CleanupProof` and the active workload `QuiescenceExpectation`: Attempt ID, nonce, workload phase, slot, boot ID and fencing generation must agree.
- Passing structural validation establishes local data consistency only. It does not prove privileged origin, signature authenticity, trusted-FD ownership, write revocation, or runtime enforcement. `RequireAuthenticatedEvidence`, `RequireAuthenticatedCapability`, `RequireEnforceableApproval` and `RequireVerifiedInstallationPolicy` always refuse after structural validation until those external mechanisms exist.
- Evaluation evidence is bound to the published snapshot root hash and manifest digest, evaluator phase identity, evaluator quiescence, evaluation requirement and closed `trusted_harness` trust class.
- Deterministic bounded property tests and strict-JSON adversarial tests exercise the pure model; they are not native or runtime evidence. Gate 1 remains not authorized; native tests remain not run.
- **Phase 5C.2E remediation:** `SNAPSHOT_CREATED -> SNAPSHOT_VERIFIED` uses `ReqSnapshotVerified`; `SNAPSHOT_VERIFIED -> SNAPSHOT_PUBLISHED` uses the separate `ReqSnapshotPublished` guard. LF-01 cleanup release/quarantine cross-binding, LF-02 snapshot guard usage and M-01 override validation are covered by targeted regression tests. EV-01 remains an expected limitation: fake Collector success never establishes native collector provenance or authenticity.
