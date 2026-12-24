package strict

import (
	"errors"
	"fmt"
)

// State is a canonical strict-isolation lifecycle state.
type State string

const (
	StateAdmitted                     State = "ADMITTED"
	StateClaimed                      State = "CLAIMED"
	StateDispatchIntent               State = "DISPATCH_INTENT"
	StateStartRejectedNoCreate        State = "START_REJECTED_NO_CREATE"
	StateUnitCreated                  State = "UNIT_CREATED"
	StateWorkloadStarted              State = "WORKLOAD_STARTED"
	StateSupervising                  State = "SUPERVISING"
	StateStopIntent                   State = "STOP_INTENT"
	StateStopObserved                 State = "STOP_OBSERVED"
	StateQuiescenceVerified           State = "QUIESCENCE_VERIFIED"
	StateSnapshotCreated              State = "SNAPSHOT_CREATED"
	StateSnapshotVerified             State = "SNAPSHOT_VERIFIED"
	StateSnapshotPublished            State = "SNAPSHOT_PUBLISHED"
	StateEvaluationAdmitted           State = "EVALUATION_ADMITTED"
	StateEvaluating                   State = "EVALUATING"
	StateEvaluationQuiescenceVerified State = "EVALUATION_QUIESCENCE_VERIFIED"
	StateCompleted                    State = "COMPLETED"
	StateFailed                       State = "FAILED"
	StateTimedOut                     State = "TIMED_OUT"
	StateCancelled                    State = "CANCELLED"
	StateIndeterminate                State = "INDETERMINATE"
	StateHalted                       State = "HALTED"
	StateCleanupPending               State = "CLEANUP_PENDING"
	StateReleased                     State = "RELEASED"
	StateQuarantined                  State = "QUARANTINED"
)

// Authority is the single owner permitted to commit a lifecycle transition.
type Authority string

const (
	AuthorityOrchestrator   Authority = "apex-orchestrator"
	AuthoritySupervisor     Authority = "apex-supervisor"
	AuthorityUnitController Authority = "unit-controller"
	AuthorityCollector      Authority = "apex-collector"
	AuthorityEvidence       Authority = "apex-evidence"
)

// StopReason records why a stop was requested. Empty means no stop reason.
type StopReason string

const (
	StopReasonNone    StopReason = ""
	StopReasonTimeout StopReason = "timeout"
	StopReasonCancel  StopReason = "cancel"
	StopReasonManual  StopReason = "manual"
)

// EvaluationOutcome is the trusted, post-quiescence evaluation outcome.
type EvaluationOutcome string

const (
	EvaluationOutcomeNone      EvaluationOutcome = ""
	EvaluationOutcomePassed    EvaluationOutcome = "passed"
	EvaluationOutcomeFailed    EvaluationOutcome = "failed"
	EvaluationOutcomeTimeout   EvaluationOutcome = "timeout"
	EvaluationOutcomeCancelled EvaluationOutcome = "cancelled"
)

// TrustClass describes evaluation provenance. Submission-controlled artifacts
// are never trusted independent evaluation evidence.
type TrustClass string

const (
	TrustTrustedHarness       TrustClass = "trusted_harness"
	TrustSubmissionControlled TrustClass = "submission_controlled"
	TrustUnverified           TrustClass = "unverified"
	TrustUnavailable          TrustClass = "unavailable"
)

type Guard uint32

const (
	ReqStopReason Guard = 1 << iota
	ReqQuiescenceProof
	ReqSnapshotStaged
	ReqStagedVerified
	ReqSnapshotVerified
	ReqSnapshotPublished
	ReqTerminalEvidence
	ReqEvaluationNotRequired
	ReqEvaluationRequired
	ReqWorkloadFailed
	ReqStopTimeout
	ReqStopCancel
	ReqEvaluatorQuiescence
	ReqTrustedEvaluationPassed
	ReqTrustedEvaluationFailed
	ReqEvaluationTimedOut
	ReqEvaluationCancelled
	ReqCleanupPassed
	ReqCleanupFailed
	ReqNoCreateProof
)

// Transition is one row of the single canonical lifecycle table.
type Transition struct {
	From          State
	To            State
	Authority     Authority
	Guards        []Guard
	Intent        string
	Completion    string
	CrashRecovery string
	AllowsRetry   bool
}

var lifecycleStates = []State{
	StateAdmitted, StateClaimed, StateDispatchIntent, StateStartRejectedNoCreate,
	StateUnitCreated, StateWorkloadStarted, StateSupervising, StateStopIntent,
	StateStopObserved, StateQuiescenceVerified, StateSnapshotCreated,
	StateSnapshotVerified, StateSnapshotPublished, StateEvaluationAdmitted,
	StateEvaluating, StateEvaluationQuiescenceVerified, StateCompleted,
	StateFailed, StateTimedOut, StateCancelled, StateIndeterminate, StateHalted,
	StateCleanupPending, StateReleased, StateQuarantined,
}

var terminalResultStates = map[State]bool{
	StateCompleted: true,
	StateFailed:    true,
	StateTimedOut:  true,
	StateCancelled: true,
	StateHalted:    true,
}

var terminalCleanupStates = map[State]bool{
	StateReleased:    true,
	StateQuarantined: true,
}

// AllStates returns a copy of the closed lifecycle state set.
func AllStates() []State {
	out := make([]State, len(lifecycleStates))
	copy(out, lifecycleStates)
	return out
}

// IsKnownState reports whether s is in the closed lifecycle state set.
func IsKnownState(s State) bool {
	for _, known := range lifecycleStates {
		if s == known {
			return true
		}
	}
	return false
}

// IsTerminalResultState reports whether s is a terminal result that still
// requires cleanup before a slot can be released.
func IsTerminalResultState(s State) bool { return terminalResultStates[s] }

// IsTerminalCleanupState reports whether s is a final cleanup state.
func IsTerminalCleanupState(s State) bool { return terminalCleanupStates[s] }

// IsTerminal reports whether no lifecycle transition leaves s.
func IsTerminal(s State) bool { return IsTerminalCleanupState(s) }

// IsKnownAuthority reports whether a is one of the fixed lifecycle authorities.
func IsKnownAuthority(a Authority) bool {
	switch a {
	case AuthorityOrchestrator, AuthoritySupervisor, AuthorityUnitController, AuthorityCollector, AuthorityEvidence:
		return true
	}
	return false
}

func tr(from, to State, authority Authority, guards []Guard, intent, completion, recovery string) Transition {
	return Transition{
		From: from, To: to, Authority: authority, Guards: guards,
		Intent: intent, Completion: completion, CrashRecovery: recovery,
		AllowsRetry: false,
	}
}

var lifecycleTable = []Transition{
	// Admission and dispatch.
	tr(StateAdmitted, StateClaimed, AuthorityOrchestrator, nil,
		"durable owner/fencing claim", "claimed state surviving restart",
		"roll forward the durable claim or hold INDETERMINATE; never launch a workload"),
	tr(StateAdmitted, StateFailed, AuthorityOrchestrator, []Guard{ReqNoCreateProof},
		"proven pre-dispatch failure", "terminal failure record",
		"reconcile no-create proof; do not create a unit"),
	tr(StateAdmitted, StateIndeterminate, AuthorityOrchestrator, nil,
		"ambiguous admission recovery", "indeterminate record",
		"halt and quarantine rather than guessing; never launch"),
	tr(StateClaimed, StateDispatchIntent, AuthorityOrchestrator, nil,
		"fenced dispatch intent with unit, slot, cgroup, boot and digest bindings", "fsynced dispatch intent",
		"query exact unit identity; never repeat a start blindly"),
	tr(StateClaimed, StateFailed, AuthorityOrchestrator, []Guard{ReqNoCreateProof},
		"proven pre-dispatch abort", "terminal failure record",
		"reconcile no-create proof; do not create a unit"),
	tr(StateClaimed, StateIndeterminate, AuthorityOrchestrator, nil,
		"ambiguous claim recovery", "indeterminate record",
		"halt and quarantine rather than guessing; never launch"),

	// Unit creation and start.
	tr(StateDispatchIntent, StateUnitCreated, AuthorityUnitController, nil,
		"exact fixed unit creation with consumed capability", "unit/invocation/cgroup identity record",
		"lost reply: reconcile exact unit name and identity; never repeat start"),
	tr(StateDispatchIntent, StateStartRejectedNoCreate, AuthorityUnitController, []Guard{ReqNoCreateProof},
		"durable controller rejection proving no unit was created", "no-unit proof record",
		"re-query exact unit identity; never retry the same attempt"),
	tr(StateDispatchIntent, StateIndeterminate, AuthorityOrchestrator, nil,
		"dispatch reply or identity ambiguity", "indeterminate record",
		"halt or quarantine unresolved unit state; never blind retry"),
	tr(StateUnitCreated, StateWorkloadStarted, AuthoritySupervisor, nil,
		"observed workload exec matching exact unit, UID, cgroup and mount identity", "start observation record",
		"reconcile exact unit/cgroup; never repeat start"),
	tr(StateUnitCreated, StateIndeterminate, AuthoritySupervisor, nil,
		"unit identity or observation contradiction", "contradiction record",
		"halt and quarantine; never adopt a guessed unit"),
	tr(StateStartRejectedNoCreate, StateFailed, AuthorityOrchestrator, []Guard{ReqNoCreateProof, ReqTerminalEvidence},
		"commit terminal failure from durable no-create proof", "terminal failure record",
		"roll forward the recorded terminal failure; no retry"),

	// Supervision and stop.
	tr(StateWorkloadStarted, StateSupervising, AuthoritySupervisor, nil,
		"begin supervision of the exact workload scope", "supervision record",
		"continue exact scope reconciliation after restart; no evaluation"),
	tr(StateWorkloadStarted, StateIndeterminate, AuthoritySupervisor, nil,
		"workload observation contradiction", "contradiction record",
		"halt and quarantine; never adopt or restart the scope"),
	tr(StateSupervising, StateStopIntent, AuthorityOrchestrator, []Guard{ReqStopReason},
		"authorized timeout, cancellation or explicit stop with bounded stop policy", "stop intent record",
		"reconcile exact stop request; never retry the workload"),
	tr(StateSupervising, StateQuiescenceVerified, AuthoritySupervisor, []Guard{ReqQuiescenceProof},
		"natural exit and complete scope drain proved", "quiescence evidence record",
		"re-query exact unit/cgroup/boot scope; never treat process-group exit as drain"),
	tr(StateSupervising, StateIndeterminate, AuthoritySupervisor, nil,
		"contradiction or inaccessible scope during supervision", "contradiction record",
		"halt and quarantine; never restart"),
	tr(StateStopIntent, StateStopObserved, AuthoritySupervisor, nil,
		"exact unit stop job observed", "stop observation record",
		"lost reply: re-query exact stop job/unit; no workload retry"),
	tr(StateStopIntent, StateIndeterminate, AuthoritySupervisor, nil,
		"stop request ambiguity", "indeterminate record",
		"halt and quarantine; bounded exact stop only if identity is proven"),
	tr(StateStopObserved, StateQuiescenceVerified, AuthoritySupervisor, []Guard{ReqQuiescenceProof},
		"exact unit and cgroup scope drained; workload write authority revoked", "quiescence evidence record",
		"re-query exact scope; stop observation alone is never quiescence"),
	tr(StateStopObserved, StateIndeterminate, AuthoritySupervisor, nil,
		"bounded stop/drain failed or scope contradicted", "indeterminate record",
		"halt and quarantine; no snapshot or evaluation"),

	// Snapshot staging, verification and publication.
	tr(StateQuiescenceVerified, StateSnapshotCreated, AuthorityCollector, []Guard{ReqQuiescenceProof, ReqSnapshotStaged},
		"approved collector stages a copy after quiescence", "staged manifest with per-file and root hashes",
		"resume only the exact staging identity or discard it; never expose partial output"),
	tr(StateQuiescenceVerified, StateIndeterminate, AuthorityOrchestrator, nil,
		"no safe collector/write-revocation owner or staging failure", "indeterminate record",
		"halt and quarantine; do not evaluate partial output"),
	tr(StateSnapshotCreated, StateSnapshotVerified, AuthorityCollector, []Guard{ReqSnapshotVerified},
		"staged copy fully verified against its manifest", "staged verification record",
		"resume exact verification or reject the staging; never evaluate before publication"),
	tr(StateSnapshotCreated, StateIndeterminate, AuthorityOrchestrator, nil,
		"staged snapshot verification failure", "indeterminate record",
		"halt and quarantine; discard unverified staging"),
	tr(StateSnapshotVerified, StateSnapshotPublished, AuthorityEvidence, []Guard{ReqSnapshotPublished},
		"evidence owner atomically publishes the exact verified snapshot", "published digest and fsynced rename record",
		"reconcile evidence path and digest; roll forward only when both are proven"),
	tr(StateSnapshotVerified, StateIndeterminate, AuthorityOrchestrator, nil,
		"snapshot publication failure", "indeterminate record",
		"halt and quarantine; never evaluate an unpublished snapshot"),

	// Outcomes after publication.
	tr(StateSnapshotPublished, StateEvaluationAdmitted, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqEvaluationRequired},
		"evaluation admitted against the exact published snapshot", "evaluation admission binding snapshot digest",
		"reconcile exact evaluator unit; never evaluate a different snapshot"),
	tr(StateSnapshotPublished, StateCompleted, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqEvaluationNotRequired, ReqTerminalEvidence},
		"commit success when no evaluation is required and terminal evidence exists", "terminal success record",
		"roll forward terminal record; no retry"),
	tr(StateSnapshotPublished, StateFailed, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqWorkloadFailed, ReqTerminalEvidence},
		"commit known workload failure with terminal evidence", "terminal failure record",
		"roll forward terminal record; no retry"),
	tr(StateSnapshotPublished, StateTimedOut, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqStopTimeout, ReqTerminalEvidence},
		"commit timeout outcome only after the required snapshot is published", "terminal timeout record",
		"roll forward terminal record; never restart the workload"),
	tr(StateSnapshotPublished, StateCancelled, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqStopCancel, ReqTerminalEvidence},
		"commit cancellation outcome only after the required snapshot is published", "terminal cancellation record",
		"roll forward terminal record; never restart the workload"),
	tr(StateSnapshotPublished, StateIndeterminate, AuthorityOrchestrator, nil,
		"contradictory terminal evidence after publication", "indeterminate record",
		"halt and quarantine; no second evaluation"),

	// Evaluation lifecycle. Evaluation always runs against a published snapshot
	// and reaches a result only through evaluator quiescence.
	tr(StateEvaluationAdmitted, StateEvaluating, AuthorityOrchestrator, []Guard{ReqSnapshotPublished},
		"start exact admitted evaluator scope", "evaluator unit identity record",
		"reconcile exact evaluator unit; never repeat evaluation blindly"),
	tr(StateEvaluationAdmitted, StateIndeterminate, AuthorityOrchestrator, nil,
		"evaluator start ambiguity", "indeterminate record",
		"halt and quarantine; no evaluator retry"),
	tr(StateEvaluating, StateEvaluationQuiescenceVerified, AuthoritySupervisor, []Guard{ReqSnapshotPublished, ReqEvaluatorQuiescence},
		"evaluator scope drained and result record captured", "phase-tagged evaluator quiescence evidence",
		"re-query exact evaluator scope; no final result before drain"),
	tr(StateEvaluating, StateIndeterminate, AuthorityOrchestrator, nil,
		"evaluator result or scope ambiguity", "indeterminate record",
		"halt and quarantine; no second evaluation"),
	tr(StateEvaluationQuiescenceVerified, StateCompleted, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqTrustedEvaluationPassed, ReqTerminalEvidence},
		"commit trusted passing evaluation result after evaluator quiescence", "terminal success record",
		"roll forward terminal record; no retry"),
	tr(StateEvaluationQuiescenceVerified, StateFailed, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqTrustedEvaluationFailed, ReqTerminalEvidence},
		"commit trusted failing evaluation result after evaluator quiescence", "terminal failure record",
		"roll forward terminal record; no retry"),
	tr(StateEvaluationQuiescenceVerified, StateTimedOut, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqEvaluationTimedOut, ReqTerminalEvidence},
		"commit evaluation timeout after evaluator quiescence and publication", "terminal timeout record",
		"roll forward terminal record; no retry"),
	tr(StateEvaluationQuiescenceVerified, StateCancelled, AuthorityOrchestrator, []Guard{ReqSnapshotPublished, ReqEvaluationCancelled, ReqTerminalEvidence},
		"commit evaluation cancellation after evaluator quiescence and publication", "terminal cancellation record",
		"roll forward terminal record; no retry"),
	tr(StateEvaluationQuiescenceVerified, StateIndeterminate, AuthorityOrchestrator, nil,
		"contradictory evaluator result or terminal evidence after quiescence", "indeterminate record",
		"halt and quarantine; no second evaluation"),

	// Halt and cleanup. Result states never release a slot directly.
	tr(StateIndeterminate, StateHalted, AuthorityOrchestrator, nil,
		"irreversible logical halt", "halt record with no clear path",
		"crash remains halted; quarantine, never retry"),

	// Cleanup transitions are explicit in the table (no init-time mutation).
	tr(StateCompleted, StateCleanupPending, AuthoritySupervisor, nil,
		"begin cleanup after terminal result", "cleanup intent record",
		"resume exact cleanup or quarantine; never release a slot without proof"),
	tr(StateFailed, StateCleanupPending, AuthoritySupervisor, nil,
		"begin cleanup after terminal result", "cleanup intent record",
		"resume exact cleanup or quarantine; never release a slot without proof"),
	tr(StateTimedOut, StateCleanupPending, AuthoritySupervisor, nil,
		"begin cleanup after terminal result", "cleanup intent record",
		"resume exact cleanup or quarantine; never release a slot without proof"),
	tr(StateCancelled, StateCleanupPending, AuthoritySupervisor, nil,
		"begin cleanup after terminal result", "cleanup intent record",
		"resume exact cleanup or quarantine; never release a slot without proof"),
	tr(StateHalted, StateCleanupPending, AuthoritySupervisor, nil,
		"begin cleanup after terminal result", "cleanup intent record",
		"resume exact cleanup or quarantine; never release a slot without proof"),
	tr(StateCleanupPending, StateReleased, AuthoritySupervisor, []Guard{ReqCleanupPassed},
		"fenced slot release after complete cleanup proof", "release record with empty verified scope",
		"revalidate no live unit or residue before slot reuse; crash remains pending"),
	tr(StateCleanupPending, StateQuarantined, AuthoritySupervisor, []Guard{ReqCleanupFailed},
		"permanent quarantine when cleanup cannot be proved", "quarantine record",
		"crash remains quarantined; never reuse the identity"),
}

func cloneTransition(t Transition) Transition {
	out := t
	out.Guards = append([]Guard(nil), t.Guards...)
	return out
}

func isKnownGuard(g Guard) bool {
	switch g {
	case ReqStopReason, ReqQuiescenceProof, ReqSnapshotStaged, ReqStagedVerified,
		ReqSnapshotVerified, ReqSnapshotPublished, ReqTerminalEvidence,
		ReqEvaluationNotRequired, ReqEvaluationRequired, ReqWorkloadFailed,
		ReqStopTimeout, ReqStopCancel, ReqEvaluatorQuiescence,
		ReqTrustedEvaluationPassed, ReqTrustedEvaluationFailed,
		ReqEvaluationTimedOut, ReqEvaluationCancelled, ReqCleanupPassed,
		ReqCleanupFailed, ReqNoCreateProof:
		return true
	default:
		return false
	}
}

// Transitions returns a deep copy of the canonical lifecycle transition table.
func Transitions() []Transition {
	out := make([]Transition, len(lifecycleTable))
	for i, t := range lifecycleTable {
		out[i] = cloneTransition(t)
	}
	return out
}

// ValidateLifecycleTable checks the canonical table's structural invariants.
func ValidateLifecycleTable() error {
	seen := make(map[[2]State]bool, len(lifecycleTable))
	outgoing := make(map[State]int)
	for _, t := range lifecycleTable {
		key := [2]State{t.From, t.To}
		if seen[key] {
			return fmt.Errorf("strict: duplicate lifecycle transition %s -> %s", t.From, t.To)
		}
		seen[key] = true
		if !IsKnownState(t.From) || !IsKnownState(t.To) {
			return fmt.Errorf("strict: lifecycle transition references unknown state: %s -> %s", t.From, t.To)
		}
		if !IsKnownAuthority(t.Authority) {
			return fmt.Errorf("strict: lifecycle transition %s -> %s has unknown authority %q", t.From, t.To, t.Authority)
		}
		if t.AllowsRetry {
			return fmt.Errorf("strict: lifecycle transition %s -> %s permits retry", t.From, t.To)
		}
		if t.Intent == "" || t.Completion == "" || t.CrashRecovery == "" {
			return fmt.Errorf("strict: lifecycle transition %s -> %s missing intent/completion/recovery", t.From, t.To)
		}
		for _, g := range t.Guards {
			if !isKnownGuard(g) {
				return fmt.Errorf("strict: lifecycle transition %s -> %s has unknown guard %d", t.From, t.To, g)
			}
		}
		outgoing[t.From]++
	}
	for _, s := range lifecycleStates {
		if IsTerminalResultState(s) {
			if outgoing[s] != 1 {
				return fmt.Errorf("strict: terminal result state %s must have exactly one cleanup transition", s)
			}
			t, ok := LookupTransition(s, StateCleanupPending)
			if !ok || t.Authority != AuthoritySupervisor {
				return fmt.Errorf("strict: terminal result state %s must transition to CLEANUP_PENDING under apex-supervisor", s)
			}
		}
		if IsTerminalCleanupState(s) && outgoing[s] != 0 {
			return fmt.Errorf("strict: cleanup terminal state %s must have no outgoing transitions", s)
		}
		if !IsTerminalResultState(s) && !IsTerminalCleanupState(s) && s != StateIndeterminate && outgoing[s] == 0 {
			return fmt.Errorf("strict: non-terminal state %s has no outgoing transition", s)
		}
		if IsTerminalResultState(s) != (terminalResultStates[s]) || IsTerminalCleanupState(s) != (terminalCleanupStates[s]) {
			return fmt.Errorf("strict: terminal classification inconsistent for %s", s)
		}
	}
	return nil
}

// LookupTransition returns a deep copy of the unique canonical transition
// from -> to. Mutating the returned guards cannot mutate the table.
func LookupTransition(from, to State) (Transition, bool) {
	for _, t := range lifecycleTable {
		if t.From == from && t.To == to {
			return cloneTransition(t), true
		}
	}
	return Transition{}, false
}

// GuardContext carries structured durable evidence needed to validate a
// transition. Bare caller booleans are deliberately not accepted as proof:
// every guard consumes a typed record validated against exact identity and
// digest expectations. Passing these checks proves local consistency only; it
// does not prove privileged origin or native enforcement.
type GuardContext struct {
	Actor                     Authority
	StopIntent                *StopIntentEvidence
	NoCreate                  *NoCreateProof
	Quiescence                *QuiescenceEvidence
	QuiescenceExpect          QuiescenceExpectation
	StagedSnapshot            *SnapshotManifest
	SnapshotReport            *IntegrityReport
	SnapshotPublication       *SnapshotPublication
	Terminal                  *TerminalEvidence
	EvaluationRequirement     *EvaluationRequirementEvidence
	WorkloadFailure           *WorkloadFailureEvidence
	EvaluatorQuiescence       *QuiescenceEvidence
	EvaluatorQuiescenceExpect QuiescenceExpectation
	Evaluation                *EvaluationEvidence
	CleanupProof              *CleanupProof
	CleanupExpect             CleanupExpectation
	QuarantineReason          string
}

// ValidateTransition checks that actor is the single authority for from -> to
// and that every required structured proof is present and consistent. It does
// not mutate state and does not establish privileged provenance.
func ValidateTransition(from, to State, ctx GuardContext) error {
	t, ok := LookupTransition(from, to)
	if !ok {
		return fmt.Errorf("strict: lifecycle transition %s -> %s is not allowed", from, to)
	}
	if !IsKnownAuthority(ctx.Actor) {
		return fmt.Errorf("strict: unknown lifecycle authority %q", ctx.Actor)
	}
	if ctx.Actor != t.Authority {
		return fmt.Errorf("strict: transition %s -> %s requires authority %s, got %s", from, to, t.Authority, ctx.Actor)
	}
	for _, g := range t.Guards {
		if err := validateGuard(g, to, ctx); err != nil {
			return fmt.Errorf("strict: transition %s -> %s rejected: %w", from, to, err)
		}
	}
	return nil
}

func validateGuard(g Guard, target State, ctx GuardContext) error {
	switch g {
	case ReqNoCreateProof:
		_, err := validateNoCreateProof(ctx)
		return err
	case ReqStopReason:
		_, err := validateStopIntentEvidence(ctx)
		return err
	case ReqQuiescenceProof:
		if err := configuredWorkloadExpectation(ctx.QuiescenceExpect); err != nil {
			return fmt.Errorf("workload quiescence expectation invalid: %w", err)
		}
		if err := ValidateQuiescenceEvidence(ctx.Quiescence, ctx.QuiescenceExpect); err != nil {
			return fmt.Errorf("workload quiescence proof invalid: %w", err)
		}
		return nil
	case ReqSnapshotStaged:
		if _, _, err := validateStagedSnapshot(ctx); err != nil {
			return err
		}
		return nil
	case ReqStagedVerified:
		if _, _, err := validateStagedAndReport(ctx); err != nil {
			return err
		}
		return nil
	case ReqSnapshotVerified:
		if _, _, err := validateStagedAndReport(ctx); err != nil {
			return err
		}
		return nil
	case ReqSnapshotPublished:
		if _, _, err := validatePublishedSnapshot(ctx); err != nil {
			return err
		}
		return nil
	case ReqTerminalEvidence:
		if err := validateTerminalEvidence(ctx, target); err != nil {
			return err
		}
		return nil
	case ReqEvaluationNotRequired:
		if err := validateEvaluationRequirement(ctx); err != nil {
			return err
		}
		if ctx.EvaluationRequirement.EvaluationRequired {
			return errors.New("evaluation is required and has not been admitted")
		}
		return nil
	case ReqEvaluationRequired:
		if err := validateEvaluationRequirement(ctx); err != nil {
			return err
		}
		if !ctx.EvaluationRequirement.EvaluationRequired {
			return errors.New("evaluation is not required by the recorded evaluation policy")
		}
		return nil
	case ReqWorkloadFailed:
		if err := validateWorkloadFailure(ctx); err != nil {
			return err
		}
		return nil
	case ReqStopTimeout:
		intent, err := validateStopIntentEvidence(ctx)
		if err != nil {
			return err
		}
		if intent.Reason != StopReasonTimeout {
			return errors.New("timeout outcome requires a timeout stop reason")
		}
		return nil
	case ReqStopCancel:
		intent, err := validateStopIntentEvidence(ctx)
		if err != nil {
			return err
		}
		if intent.Reason != StopReasonCancel {
			return errors.New("cancellation outcome requires a cancellation stop reason")
		}
		return nil
	case ReqEvaluatorQuiescence:
		return validateEvaluatorQuiescence(ctx)
	case ReqTrustedEvaluationPassed:
		return validateEvaluationOutcome(ctx, EvaluationOutcomePassed)
	case ReqTrustedEvaluationFailed:
		return validateEvaluationOutcome(ctx, EvaluationOutcomeFailed)
	case ReqEvaluationTimedOut:
		return validateEvaluationOutcome(ctx, EvaluationOutcomeTimeout)
	case ReqEvaluationCancelled:
		return validateEvaluationOutcome(ctx, EvaluationOutcomeCancelled)
	case ReqCleanupPassed:
		if err := checkCleanupWorkloadBinding(ctx); err != nil {
			return err
		}
		if err := ValidateCleanupProof(ctx.CleanupProof, ctx.CleanupExpect); err != nil {
			return fmt.Errorf("cleanup proof invalid: %w", err)
		}
		if !ctx.CleanupProof.Passed {
			return errors.New("passing cleanup proof is required for release")
		}
		return nil
	case ReqCleanupFailed:
		if err := checkCleanupWorkloadBinding(ctx); err != nil {
			return err
		}
		if err := validateEvidenceText("quarantine reason", ctx.QuarantineReason, 1, 1024); err != nil {
			return err
		}
		if ctx.CleanupProof != nil {
			if err := ValidateCleanupProof(ctx.CleanupProof, ctx.CleanupExpect); err != nil {
				return fmt.Errorf("failed cleanup proof invalid: %w", err)
			}
			if ctx.CleanupProof.Passed {
				return errors.New("cannot quarantine with a passing cleanup proof")
			}
		}
		return nil
	default:
		return fmt.Errorf("unknown transition guard %d", g)
	}
}

func validateEvaluatorQuiescence(ctx GuardContext) error {
	evalExp := ctx.EvaluatorQuiescenceExpect
	if evalExp == (QuiescenceExpectation{}) {
		return errors.New("evaluator quiescence expectation is required")
	}
	if err := evalExp.Validate(); err != nil {
		return fmt.Errorf("evaluator quiescence expectation invalid: %w", err)
	}
	if evalExp.Unit.Phase != PhaseEvaluator {
		return errors.New("evaluator quiescence expectation must be phase-tagged evaluator")
	}
	if err := configuredWorkloadExpectation(ctx.QuiescenceExpect); err != nil {
		return fmt.Errorf("workload quiescence expectation required to bind evaluator quiescence: %w", err)
	}
	if ctx.QuiescenceExpect.AttemptID != evalExp.AttemptID {
		return errors.New("evaluator quiescence attempt does not match workload attempt")
	}
	if err := checkEvaluatorIdentity(ctx.QuiescenceExpect.Unit, evalExp.Unit); err != nil {
		return err
	}
	if err := ValidateQuiescenceEvidence(ctx.EvaluatorQuiescence, evalExp); err != nil {
		return fmt.Errorf("evaluator quiescence proof invalid: %w", err)
	}
	return nil
}

func validateNoCreateProof(ctx GuardContext) (*NoCreateProof, error) {
	if err := ValidateNoCreateProof(ctx.NoCreate); err != nil {
		return nil, err
	}
	if err := checkScopeForExpectations(ctx.NoCreate.AttemptID, ctx.NoCreate.Unit, ctx); err != nil {
		return nil, fmt.Errorf("no-create proof: %w", err)
	}
	return ctx.NoCreate, nil
}

func validateStopIntentEvidence(ctx GuardContext) (*StopIntentEvidence, error) {
	if err := ValidateStopIntentEvidence(ctx.StopIntent); err != nil {
		return nil, err
	}
	if err := checkScopeForExpectations(ctx.StopIntent.AttemptID, ctx.StopIntent.Unit, ctx); err != nil {
		return nil, fmt.Errorf("stop intent: %w", err)
	}
	return ctx.StopIntent, nil
}

func configuredWorkloadExpectation(expected QuiescenceExpectation) error {
	if err := expected.Validate(); err != nil {
		return err
	}
	if expected.Unit.Phase != PhaseWorkload {
		return errors.New("expectation must be phase-tagged workload")
	}
	return nil
}

func checkScopeForExpectations(attemptID string, unit UnitIdentity, ctx GuardContext) error {
	if err := configuredWorkloadExpectation(ctx.QuiescenceExpect); err != nil {
		return fmt.Errorf("workload quiescence expectation is required to bind evidence identity: %w", err)
	}
	if ctx.QuiescenceExpect.AttemptID != attemptID || !ctx.QuiescenceExpect.Unit.Equal(unit) {
		return errors.New("identity does not match workload quiescence expectation")
	}
	if ctx.CleanupExpect != (CleanupExpectation{}) {
		if err := ctx.CleanupExpect.Validate(); err != nil {
			return fmt.Errorf("cleanup expectation invalid: %w", err)
		}
		if ctx.CleanupExpect.AttemptID != attemptID || !ctx.CleanupExpect.Unit.Equal(unit) {
			return errors.New("identity does not match cleanup expectation")
		}
	}
	return nil
}

// checkCleanupWorkloadBinding enforces that cleanup belongs to the exact active
// workload execution scope. Cleanup is deliberately independent from snapshot
// publication, but it must bind the same Attempt ID, nonce, phase, slot, boot,
// fencing generation and quiescence-derived execution identity.
func checkCleanupWorkloadBinding(ctx GuardContext) error {
	if err := configuredWorkloadExpectation(ctx.QuiescenceExpect); err != nil {
		return fmt.Errorf("workload quiescence expectation is required for cleanup: %w", err)
	}
	if err := ctx.CleanupExpect.Validate(); err != nil {
		return fmt.Errorf("cleanup expectation invalid: %w", err)
	}
	if ctx.CleanupExpect.AttemptID != ctx.QuiescenceExpect.AttemptID {
		return errors.New("cleanup attempt does not match workload quiescence expectation")
	}
	if ctx.CleanupExpect.Unit.Phase != PhaseWorkload {
		return errors.New("cleanup unit must be phase-tagged workload")
	}
	if ctx.CleanupExpect.Unit.AttemptNonce != ctx.QuiescenceExpect.Unit.AttemptNonce {
		return errors.New("cleanup nonce does not match workload quiescence expectation")
	}
	if ctx.CleanupExpect.Unit.SlotID != ctx.QuiescenceExpect.Unit.SlotID {
		return errors.New("cleanup slot does not match workload quiescence expectation")
	}
	if ctx.CleanupExpect.Unit.BootID != ctx.QuiescenceExpect.Unit.BootID {
		return errors.New("cleanup boot id does not match workload quiescence expectation")
	}
	if ctx.CleanupExpect.Unit.FencingGeneration != ctx.QuiescenceExpect.Unit.FencingGeneration {
		return errors.New("cleanup fencing generation does not match workload quiescence expectation")
	}
	if !ctx.CleanupExpect.Unit.Equal(ctx.QuiescenceExpect.Unit) {
		return errors.New("cleanup unit identity does not match workload quiescence unit")
	}
	return nil
}

func snapshotExpectationFromContext(ctx GuardContext) (SnapshotExpectation, error) {
	if err := configuredWorkloadExpectation(ctx.QuiescenceExpect); err != nil {
		return SnapshotExpectation{}, fmt.Errorf("workload quiescence expectation invalid: %w", err)
	}
	return SnapshotExpectation{Quiescence: ctx.QuiescenceExpect}, nil
}

func validateStagedSnapshot(ctx GuardContext) (*SnapshotManifest, SnapshotExpectation, error) {
	if ctx.StagedSnapshot == nil {
		return nil, SnapshotExpectation{}, errors.New("staged snapshot manifest is required")
	}
	exp, err := snapshotExpectationFromContext(ctx)
	if err != nil {
		return nil, SnapshotExpectation{}, err
	}
	if err := ValidateSnapshotManifest(ctx.StagedSnapshot, exp); err != nil {
		return nil, SnapshotExpectation{}, fmt.Errorf("staged snapshot invalid: %w", err)
	}
	return ctx.StagedSnapshot, exp, nil
}

func validateStagedAndReport(ctx GuardContext) (*SnapshotManifest, SnapshotExpectation, error) {
	m, exp, err := validateStagedSnapshot(ctx)
	if err != nil {
		return nil, SnapshotExpectation{}, err
	}
	if ctx.SnapshotReport == nil {
		return nil, SnapshotExpectation{}, errors.New("staged snapshot integrity report is required")
	}
	if err := ValidateIntegrityReport(ctx.SnapshotReport, m, exp); err != nil {
		return nil, SnapshotExpectation{}, fmt.Errorf("snapshot verification invalid: %w", err)
	}
	return m, exp, nil
}

func validatePublishedSnapshot(ctx GuardContext) (*SnapshotManifest, SnapshotExpectation, error) {
	m, exp, err := validateStagedAndReport(ctx)
	if err != nil {
		return nil, SnapshotExpectation{}, err
	}
	if ctx.SnapshotPublication == nil {
		return nil, SnapshotExpectation{}, errors.New("snapshot publication proof is required")
	}
	if err := ValidateSnapshotPublication(ctx.SnapshotPublication, m, exp); err != nil {
		return nil, SnapshotExpectation{}, fmt.Errorf("snapshot publication invalid: %w", err)
	}
	return m, exp, nil
}

func validateTerminalEvidence(ctx GuardContext, target State) error {
	if err := ValidateTerminalEvidence(ctx.Terminal); err != nil {
		return err
	}
	if ctx.Terminal.TerminalState != target {
		return fmt.Errorf("terminal evidence state %q does not match transition target %q", ctx.Terminal.TerminalState, target)
	}
	if err := checkScopeForExpectations(ctx.Terminal.AttemptID, ctx.Terminal.Unit, ctx); err != nil {
		return fmt.Errorf("terminal evidence: %w", err)
	}
	if ctx.NoCreate != nil {
		proof, err := validateNoCreateProof(ctx)
		if err != nil {
			return err
		}
		if proof.AttemptID != ctx.Terminal.AttemptID || !proof.Unit.Equal(ctx.Terminal.Unit) {
			return errors.New("terminal evidence does not match no-create proof identity")
		}
	}
	return nil
}

func validateWorkloadFailure(ctx GuardContext) error {
	if err := ValidateWorkloadFailureEvidence(ctx.WorkloadFailure); err != nil {
		return err
	}
	if err := checkScopeForExpectations(ctx.WorkloadFailure.AttemptID, ctx.WorkloadFailure.Unit, ctx); err != nil {
		return fmt.Errorf("workload failure evidence: %w", err)
	}
	return nil
}

func validateEvaluationRequirement(ctx GuardContext) error {
	if err := ValidateEvaluationRequirementEvidence(ctx.EvaluationRequirement); err != nil {
		return err
	}
	if err := checkScopeForExpectations(ctx.EvaluationRequirement.AttemptID, ctx.EvaluationRequirement.Unit, ctx); err != nil {
		return fmt.Errorf("evaluation requirement: %w", err)
	}
	return nil
}

func validateEvaluationOutcome(ctx GuardContext, want EvaluationOutcome) error {
	if err := ValidateEvaluationEvidence(ctx.Evaluation); err != nil {
		return err
	}
	if err := validateEvaluationRequirement(ctx); err != nil {
		return fmt.Errorf("evaluation outcome requirement: %w", err)
	}
	if !ctx.EvaluationRequirement.EvaluationRequired {
		return errors.New("evaluation outcome is invalid when evaluation is not required")
	}
	if ctx.Evaluation.Outcome != want {
		return fmt.Errorf("evaluation outcome %q does not match required %q", ctx.Evaluation.Outcome, want)
	}
	if ctx.Evaluation.TrustClass != TrustTrustedHarness {
		return fmt.Errorf("trusted_harness evaluation is required, got %q", ctx.Evaluation.TrustClass)
	}
	if err := validateEvaluatorQuiescence(ctx); err != nil {
		return fmt.Errorf("evaluation outcome evaluator quiescence: %w", err)
	}
	if ctx.Evaluation.AttemptID != ctx.EvaluatorQuiescenceExpect.AttemptID ||
		!ctx.Evaluation.Unit.Equal(ctx.EvaluatorQuiescenceExpect.Unit) {
		return errors.New("evaluation evidence does not match exact evaluator identity")
	}
	m, _, err := validatePublishedSnapshot(ctx)
	if err != nil {
		return fmt.Errorf("evaluation outcome snapshot: %w", err)
	}
	digest, err := m.ManifestDigest(SnapshotExpectation{Quiescence: ctx.QuiescenceExpect})
	if err != nil {
		return err
	}
	if ctx.Evaluation.SnapshotRootHash != m.RootHash {
		return errors.New("evaluation evidence snapshot root hash does not match published snapshot")
	}
	if ctx.Evaluation.SnapshotManifestDigest != digest {
		return errors.New("evaluation evidence snapshot manifest digest does not match published snapshot")
	}
	return nil
}

// checkEvaluatorIdentity enforces that the evaluator unit is the same attempt,
// slot, boot and fencing epoch as the workload, differing only by phase. This
// prevents evaluating one attempt's scope with another attempt's evaluator.
func checkEvaluatorIdentity(workload, evaluator UnitIdentity) error {
	if evaluator.Phase != PhaseEvaluator {
		return errors.New("evaluator identity must be phase-tagged evaluator")
	}
	if workload.AttemptNonce != evaluator.AttemptNonce {
		return errors.New("evaluator nonce does not match workload attempt nonce")
	}
	if workload.SlotID != evaluator.SlotID {
		return errors.New("evaluator slot does not match workload slot")
	}
	if workload.BootID != evaluator.BootID {
		return errors.New("evaluator boot id does not match workload boot id")
	}
	if workload.FencingGeneration != evaluator.FencingGeneration {
		return errors.New("evaluator fencing generation does not match workload fencing generation")
	}
	return nil
}

// ValidateStopReasonForAction checks that r is an actionable stop reason
// (timeout, cancel or manual). StopReasonNone is not actionable.
func ValidateStopReasonForAction(r StopReason) error {
	if !isKnownStopReason(r) || r == StopReasonNone {
		return fmt.Errorf("strict: stop reason must be timeout, cancel or manual, got %q", r)
	}
	return nil
}

func isKnownStopReason(r StopReason) bool {
	switch r {
	case StopReasonNone, StopReasonTimeout, StopReasonCancel, StopReasonManual:
		return true
	}
	return false
}

// IsKnownTrustClass reports whether t is a closed evaluation trust class.
func IsKnownTrustClass(t TrustClass) bool {
	switch t {
	case TrustTrustedHarness, TrustSubmissionControlled, TrustUnverified, TrustUnavailable:
		return true
	}
	return false
}
