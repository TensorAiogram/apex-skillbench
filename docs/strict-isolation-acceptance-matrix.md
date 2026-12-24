# Strict Isolation Acceptance Matrix (Canonical Annex)

**Document version:** 1.0
**Status:** CANONICAL ANNEX / CURRENT ACCEPTANCE: NOT READY
**Parent authority:** `docs/phase-5c.2b-linux-deployment-spec.md` v3.0. Parent wins on conflict.

## 1. Current verdicts

| Gate / verdict | Verdict | Meaning |
|---|---|---|
| Gate 0 remediation | **COMPLETE FOR THIS CHANGE / PENDING INDEPENDENT REVIEW** | coherent docs/annexes and pure foundations; review not performed |
| Gate 1 authorization | **NOT AUTHORIZED** | no authority to implement/run passive probe |
| Gate 1 execution | **NOT PERFORMED / NO RESULT** | no probe, no host inventory |
| Runtime implementation | **BLOCKED / UNAUTHORIZED** | no privileged Supervisor/Broker/collector/store/broker code |
| Strict snapshot collection | **BLOCKED** | trusted-FD, write-revocation and race-resistant traversal owners unproven |
| Strict execution | **BLOCKED** | all privileged runtime prerequisites absent |
| Native tests | **NOT RUN / NOT AUTHORIZED** | no Debian 13 evidence |
| Production acceptance | **NOT READY / NOT CERTIFIED** | strict isolation not available |

## 2. Acceptance criteria

Status values: `MET (doc/pure only)`, `PARTIAL`, `NOT MET`, `BLOCKED`, `NOT AUTHORIZED`. "MET (doc/pure only)" never means runtime/security verification.

| ID | Criterion | Evidence | Status | Blocker / next action |
|---|---|---|---|---|
| AC-01 | Single canonical Linux architecture with no competing privilege/lifecycle/UID/Option/Gate definitions in supporting docs | canonical spec v3.0 + 7 canonical annexes; supporting docs superseded | MET (doc/pure only) | independent review pending |
| AC-02 | Complete threat model with trust boundaries | threat-model annex | MET (doc/pure only) | review pending |
| AC-03 | Every privileged/state-mutating operation has exactly one owner | authority-matrix annex; lifecycle.go table/tests | MET (doc/pure only) | runtime ownership unproven |
| AC-04 | Canonical lifecycle has no contradictory stop/outcome edges; evaluation and cleanup separated correctly | lifecycle.go; lifecycle_test.go | MET (doc/pure only) | not wired to runtime |
| AC-05 | Terminal result states require cleanup before release; cleanup proof required for release | lifecycle.go; lifecycle_test.go | MET (doc/pure only) | runtime cleanup absent |
| AC-06 | Snapshot publication mandatory before evaluation and every terminal result | lifecycle.go; lifecycle_test.go | MET (doc/pure only) | runtime not implemented |
| AC-07 | Evaluation reaches result only through phase-tagged evaluator quiescence | lifecycle.go; lifecycle_test.go | MET (doc/pure only) | evaluator isolation absent |
| AC-08 | Quiescence validation requires exact identity, cgroup empty, zero live processes, no pending jobs, approved write-revocation owner | evidence.go; evidence_test.go | MET (doc/pure only) | no owner/mechanism exists |
| AC-09 | Snapshot manifest binds identity/quiescence/sorted files/per-file and root hashes; rejects traversal/symlinks/special files | evidence.go; evidence_test.go | MET (doc/pure only) | collector/traversal blocked |
| AC-10 | Content integrity explicitly distinguished from authenticity; content hashes never authorize evaluation | evidence.go; evidence_test.go | MET (doc/pure only) | no attestation verifier exists |
| AC-11 | Capability binding canonical digest includes all fields; no keys/secrets; authenticity separate | capability.go; capability_test.go | MET (doc/pure only) | signer/custody absent |
| AC-12 | Option B requires separate signer and Broker-owned persistent atomic replay ledger; no hardcoded keys | spec §4.1; decision records | MET (doc/pure only) | signer/ledger/Broker absent |
| AC-13 | Option D unavailable without named/proven fixed-unit controller; no generic StartTransientUnit | spec §4.2; decision records | MET (doc/pure only) | no controller |
| AC-14 | Unit identity grammar deterministic, injection-resistant and exact cgroup bound | identity.go; identity_test.go | MET (doc/pure only) | no unit creation |
| AC-15 | Resource policy complete, versioned, explicit values, no defaults/approved numeric ceilings; unapproved refuses execution | resource.go; resource_test.go | MET (doc/pure only) | no approved ceilings/config/enforcement |
| AC-16 | Legacy 5C.2A migration mapping correct and fail-closed; ambiguous/corrupt/pending rejected; source preserved | migration.go; migration_test.go; store-migration annex | MET (doc/pure only) | filesystem migration/store absent |
| AC-17 | Strict mode controlled only by root-owned signed install policy; user `~/.apex` cannot disable; direct surfaces rejected | mode.go; mode_test.go; strict activation/surfaces fail closed until authenticity is verified | MET (doc/pure only) | CLI/runner not integrated; signed policy loader absent |
| AC-18 | Gate 1 contract deterministic, passive-only, exact mandatory IDs/sources/argv, runtime IDs always not_verified | probe contract v1.2 | MET (doc/pure only) | probe not implemented/authorized |
| AC-19 | Gate 1 never assigns runtime_verified/adversarially_verified and cannot prove isolation | probe contract v1.2 | MET (doc/pure only) | execution not authorized |
| AC-20 | Legacy V21-01–38 accounted for honestly without invented findings/quotations | canonical §20 matrix; repository grep evidence | PARTIAL | 25 IDs have no source text; remain UNRESOLVED |
| AC-21 | Newly discovered issues recorded with evidence/status | canonical §19 ND-01–ND-21 | MET (doc/pure only) | runtime gaps remain UNRESOLVED |
| AC-22 | Whole legacy and new Go test suite passes without changing existing behavior | final test run recorded in final report | MET (verification only) | none |
| AC-23 | Trusted-FD / write-revocation / race-resistant collector mechanism proven | none | BLOCKED | no owner/mechanism |
| AC-24 | Privileged strict Supervisor/Broker/Option D controller implemented and reviewed | none | BLOCKED | unauthorized; no implementation |
| AC-25 | Strict store, single gate lock, authenticated migration and evidence store implemented | none | BLOCKED | no implementation |
| AC-26 | Strict bypass intercepted in real CLI/runner/evaluator before process/adapter creation | none | BLOCKED | no integration/policy loader |
| AC-27 | Approved strict resource ceilings configured and enforced | none | NOT MET | no approved values/enforcement |
| AC-28 | Debian 13 native tests all pass with negative controls and independent review | none | NOT AUTHORIZED / NOT RUN | authorization, implementation, host |
| AC-29 | Production security certification | none | NOT READY / NOT CERTIFIED | criteria above unmet |

## 3. Production acceptance decision

**REJECTED / NOT READY.** Gate 0 documentation and pure validation foundations do not authorize or establish strict runtime isolation. Strict execution and snapshot collection remain blocked; production certification is not granted. Re-evaluate only after Gate 1 is explicitly authorized and completed as passive-only, privileged owners are established and implemented, native tests are authorized and pass, bypass/resource/evaluation integration is verified, and independent review accepts the evidence.

## 4. Phase 5C.2C independent audit addendum

Phase 5C.2C re-audited and hardened the pure foundations; it did not change any runtime verdict in §1 or grant acceptance. Historical criteria AC-01–AC-29 remain recorded above. Additive criteria:

| ID | Criterion | Evidence | Status | Blocker / next action |
|---|---|---|---|---|
| AC-30 | Lifecycle/migration guards use structured validated evidence, not bare caller booleans | `internal/strict/{lifecycle,evidence,migration}.go`; lifecycle/evidence/migration tests | MET (doc/pure only) | privileged origin/authenticity still not established |
| AC-31 | Strict JSON and manifest/path parsing reject ambiguous, malformed and control-character inputs | `internal/strict/{jsonutil,evidence}.go`; `json_test.go`; evidence adversarial cases; fuzz target | MET (doc/pure only) | no runtime config loader; collector blocked |
| AC-32 | Unavailable strict/authorization functionality fails closed with explicit errors and no success stubs | `mode.go`, `resource.go`, `capability.go`, `evidence.go`; mode/resource/capability/evidence tests | MET (doc/pure only) | signed policy/approval/trust-anchor/replay ledger/enforcement absent |
| AC-33 | Deterministic bounded property/adversarial tests exercise pure invariants | `property_test.go`; package adversarial tests; race/fuzz target execution in final report | MET (verification only) | pure offline tests; no native/runtime proof |
| AC-34 | Documentation reflects structured-proof semantics and Phase 5C.2C findings while preserving V21 IDs/statuses and blockers | canonical spec §19/§20/§23; annex addenda | MET (doc/pure only) | independent review and original V21 source still absent |
| AC-35 | Strict snapshot collection, privileged Supervisor/Broker, strict execution, Gate 1 and native tests | unchanged from AC-23–AC-29 | BLOCKED / NOT AUTHORIZED / NOT RUN | no privilege/native evidence; production remains NOT READY / NOT CERTIFIED |

Phase 5C.2C acceptance decision remains **REJECTED / NOT READY** for production and security certification; safe pure foundation work is complete for this change pending independent review.

## 5. Phase 5C.2E final strict-foundation remediation addendum

- **LF-01 — RESOLVED in the pure model:** cleanup release and quarantine guards now require exact cleanup identity agreement with the active workload `QuiescenceExpectation`, including Attempt ID, nonce, workload phase, slot, boot ID and fencing generation.
- **LF-02 — RESOLVED:** `ReqSnapshotVerified` is the canonical guard for `SNAPSHOT_CREATED -> SNAPSHOT_VERIFIED`; `ReqSnapshotPublished` remains a separate, distinct guard for `SNAPSHOT_VERIFIED -> SNAPSHOT_PUBLISHED`. No transition bypasses staged manifest verification or publication proof.
- **M-01 — RESOLVED in the pure model:** development-mode resolution accepts no override or an explicit `development`; explicit `strict` remains fail-closed; empty, unknown, malformed, wrong-case and whitespace variants are rejected.
- **EV-01 — EXPECTED LIMITATION:** fake Collector/EvidenceStore behavior demonstrates protocol and deep-copy semantics only. It does not establish native collection provenance, write revocation or authenticity.
- These remediations do not authorize Gate 1, establish native isolation, implement privileged runtime components or change the production/security certification verdict.
