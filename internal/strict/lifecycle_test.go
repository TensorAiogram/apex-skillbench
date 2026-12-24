package strict

import "testing"

func testNoCreateProof(u UnitIdentity) *NoCreateProof {
	return &NoCreateProof{
		SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u,
		Reason:         "controller rejected dispatch before unit creation",
		EvidenceSource: "fake-controller", ObservedAt: "2026-12-24T10:00:00Z",
	}
}

func testStopIntent(u UnitIdentity, reason StopReason) *StopIntentEvidence {
	return &StopIntentEvidence{
		SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u,
		Reason: reason, PolicyHash: sumHex([]byte("stop-policy")),
		DecisionSource: "orchestrator", ObservedAt: "2026-12-24T10:01:00Z",
	}
}

func testTerminalEvidence(u UnitIdentity, state State) *TerminalEvidence {
	return &TerminalEvidence{
		SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u,
		TerminalState: state, EvidenceSource: "orchestrator",
		EvidenceDigest: sumHex([]byte("terminal")), ObservedAt: "2026-12-24T10:06:00Z",
	}
}

func testWorkloadFailureEvidence(u UnitIdentity) *WorkloadFailureEvidence {
	return &WorkloadFailureEvidence{
		SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u,
		Reason: "workload exited with non-zero status", EvidenceSource: "supervisor",
		EvidenceDigest: sumHex([]byte("failure")), ObservedAt: "2026-12-24T10:06:00Z",
	}
}

func testEvaluationRequirement(u UnitIdentity, required bool) *EvaluationRequirementEvidence {
	return &EvaluationRequirementEvidence{
		SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u,
		PolicyHash: sumHex([]byte("eval-policy")), EvaluationRequired: required,
		DecisionSource: "orchestrator", ObservedAt: "2026-12-24T10:06:00Z",
	}
}

func testEvaluationEvidence(u UnitIdentity, snapshotRootHash, snapshotManifestDigest string, outcome EvaluationOutcome, trust TrustClass) *EvaluationEvidence {
	return &EvaluationEvidence{
		SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u,
		SnapshotRootHash: snapshotRootHash, SnapshotManifestDigest: snapshotManifestDigest,
		Outcome: outcome, TrustClass: trust, ResultDigest: sumHex([]byte("result")),
		EvidenceSource: "evaluator", ObservedAt: "2026-12-24T10:07:00Z",
	}
}

func testSnapshotBundles(t *testing.T, u UnitIdentity) (SnapshotManifest, SnapshotExpectation, IntegrityReport, *SnapshotPublication) {
	t.Helper()
	m, contents, sexp := testSnapshot(t, u)
	report := VerifySnapshotContents(&m, sexp, func(p string) ([]byte, error) {
		return contents[p], nil
	})
	if !report.ContentIntegrityValid {
		t.Fatalf("fixture snapshot report invalid: %+v", report)
	}
	pub := &SnapshotPublication{
		SchemaVersion: "1", AttemptID: sexp.Quiescence.AttemptID, SlotID: u.SlotID,
		UnitName: mustService(t, u), SliceName: m.SliceName, BootID: u.BootID,
		FencingGeneration: u.FencingGeneration, RootHash: m.RootHash,
		ManifestDigest: report.ManifestDigest, PublicationID: "publication-0001",
		ObservedAt: "2026-12-24T10:04:00Z",
	}
	return m, sexp, report, pub
}

func passingCleanupProof(t *testing.T, u UnitIdentity) *CleanupProof {
	t.Helper()
	return &CleanupProof{
		SchemaVersion: "1", AttemptID: "attempt-00000001", SlotID: u.SlotID,
		UnitName: mustService(t, u), BootID: u.BootID, FencingGeneration: u.FencingGeneration,
		Passed: true, ResidueRemoved: true, SlotReset: true,
		EvidenceSource: "cleanup-verifier", ObservedAt: "2026-12-24T10:05:00Z",
	}
}

func cleanupExpectation(u UnitIdentity) CleanupExpectation {
	return CleanupExpectation{AttemptID: "attempt-00000001", Unit: u}
}

func TestLifecycleTableInvariants(t *testing.T) {
	if err := ValidateLifecycleTable(); err != nil {
		t.Fatalf("canonical lifecycle table invariant failed: %v", err)
	}
	transitions := Transitions()
	seen := map[[2]State]bool{}
	for _, tr := range transitions {
		key := [2]State{tr.From, tr.To}
		if seen[key] {
			t.Fatalf("duplicate transition %s -> %s", tr.From, tr.To)
		}
		seen[key] = true
		if !IsKnownState(tr.From) || !IsKnownState(tr.To) {
			t.Fatalf("unknown state in transition %s -> %s", tr.From, tr.To)
		}
		if !IsKnownAuthority(tr.Authority) {
			t.Fatalf("transition %s -> %s has unknown authority %q", tr.From, tr.To, tr.Authority)
		}
		if tr.AllowsRetry {
			t.Fatalf("transition %s -> %s permits retry", tr.From, tr.To)
		}
		if tr.Intent == "" || tr.Completion == "" || tr.CrashRecovery == "" {
			t.Fatalf("transition %s -> %s missing intent/completion/recovery", tr.From, tr.To)
		}
	}

	// Terminal result states only transition to cleanup; cleanup terminal states
	// have no outgoing transitions.
	for _, s := range AllStates() {
		if IsTerminalResultState(s) {
			out := 0
			for _, tr := range transitions {
				if tr.From == s {
					out++
					if tr.To != StateCleanupPending {
						t.Fatalf("terminal result %s transitions to %s, want CLEANUP_PENDING only", s, tr.To)
					}
				}
			}
			if out != 1 {
				t.Fatalf("terminal result %s has %d outgoing transitions, want 1", s, out)
			}
		}
		if IsTerminalCleanupState(s) {
			for _, tr := range transitions {
				if tr.From == s {
					t.Fatalf("cleanup terminal state %s has outgoing transition to %s", s, tr.To)
				}
			}
		}
	}
	if _, ok := LookupTransition(StateTimedOut, StateStopIntent); ok {
		t.Fatal("TIMED_OUT must not transition to STOP_INTENT")
	}
	if _, ok := LookupTransition(StateCancelled, StateStopIntent); ok {
		t.Fatal("CANCELLED must not transition to STOP_INTENT")
	}
	if _, ok := LookupTransition(StateCompleted, StateReleased); ok {
		t.Fatal("result state must not release a slot directly")
	}
	if _, ok := LookupTransition(StateSnapshotPublished, StateEvaluationQuiescenceVerified); ok {
		t.Fatal("evaluation cannot skip EVALUATION_ADMITTED/EVALUATING")
	}
	if _, ok := LookupTransition(StateEvaluationQuiescenceVerified, StateCleanupPending); ok {
		t.Fatal("evaluation quiescence must still reach a terminal result before cleanup")
	}
	if _, ok := LookupTransition(StateStopObserved, StateSnapshotCreated); ok {
		t.Fatal("snapshot cannot bypass quiescence")
	}
	if _, ok := LookupTransition(StateIndeterminate, StateCleanupPending); ok {
		t.Fatal("INDETERMINATE must pass through HALTED")
	}
}

func TestLifecycleReturnedTableIsImmutable(t *testing.T) {
	all := Transitions()
	found := false
	for i := range all {
		if len(all[i].Guards) > 0 {
			all[i].Guards[0] = Guard(0)
			all[i].Authority = Authority("mutated")
			found = true
		}
	}
	if !found {
		t.Fatal("expected at least one guarded transition")
	}
	if err := ValidateLifecycleTable(); err != nil {
		t.Fatalf("mutating returned table corrupted canonical table: %v", err)
	}
	tr, ok := LookupTransition(StateStopObserved, StateQuiescenceVerified)
	if !ok || len(tr.Guards) == 0 {
		t.Fatal("expected guarded transition")
	}
	tr.Guards[0] = Guard(0)
	again, _ := LookupTransition(StateStopObserved, StateQuiescenceVerified)
	if again.Guards[0] == Guard(0) {
		t.Fatal("mutating LookupTransition result corrupted canonical table")
	}
}

func TestLifecycleHappyPathWithStructuredProofs(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	q := completeQuiescence(testQuiescence(t, u))
	m, sexp, report, pub := testSnapshotBundles(t, u)
	if sexp.Quiescence != exp {
		t.Fatal("fixture snapshot expectation mismatch")
	}
	digest := report.ManifestDigest
	eu := u
	eu.Phase = PhaseEvaluator
	eexp := testExpectation(t, eu)
	eq := completeQuiescence(testQuiescence(t, eu))

	base := GuardContext{
		Quiescence: q, QuiescenceExpect: exp,
		StagedSnapshot: &m, SnapshotReport: &report, SnapshotPublication: pub,
	}
	steps := []struct {
		from, to State
		actor    Authority
		mut      func(*GuardContext)
	}{
		{StateAdmitted, StateClaimed, AuthorityOrchestrator, func(c *GuardContext) {}},
		{StateClaimed, StateDispatchIntent, AuthorityOrchestrator, func(c *GuardContext) {}},
		{StateDispatchIntent, StateUnitCreated, AuthorityUnitController, func(c *GuardContext) {}},
		{StateUnitCreated, StateWorkloadStarted, AuthoritySupervisor, func(c *GuardContext) {}},
		{StateWorkloadStarted, StateSupervising, AuthoritySupervisor, func(c *GuardContext) {}},
		{StateSupervising, StateStopIntent, AuthorityOrchestrator, func(c *GuardContext) {
			c.StopIntent = testStopIntent(u, StopReasonTimeout)
		}},
		{StateStopIntent, StateStopObserved, AuthoritySupervisor, func(c *GuardContext) {}},
		{StateStopObserved, StateQuiescenceVerified, AuthoritySupervisor, func(c *GuardContext) {}},
		{StateQuiescenceVerified, StateSnapshotCreated, AuthorityCollector, func(c *GuardContext) {}},
		{StateSnapshotCreated, StateSnapshotVerified, AuthorityCollector, func(c *GuardContext) {}},
		{StateSnapshotVerified, StateSnapshotPublished, AuthorityEvidence, func(c *GuardContext) {}},
		{StateSnapshotPublished, StateEvaluationAdmitted, AuthorityOrchestrator, func(c *GuardContext) {
			c.EvaluationRequirement = testEvaluationRequirement(u, true)
		}},
		{StateEvaluationAdmitted, StateEvaluating, AuthorityOrchestrator, func(c *GuardContext) {}},
		{StateEvaluating, StateEvaluationQuiescenceVerified, AuthoritySupervisor, func(c *GuardContext) {
			c.EvaluatorQuiescenceExpect = eexp
			c.EvaluatorQuiescence = eq
		}},
		{StateEvaluationQuiescenceVerified, StateCompleted, AuthorityOrchestrator, func(c *GuardContext) {
			c.Evaluation = testEvaluationEvidence(eu, m.RootHash, digest, EvaluationOutcomePassed, TrustTrustedHarness)
			c.Terminal = testTerminalEvidence(u, StateCompleted)
		}},
		{StateCompleted, StateCleanupPending, AuthoritySupervisor, func(c *GuardContext) {}},
		{StateCleanupPending, StateReleased, AuthoritySupervisor, func(c *GuardContext) {
			c.CleanupProof = passingCleanupProof(t, u)
			c.CleanupExpect = cleanupExpectation(u)
		}},
	}
	ctx := base
	for _, step := range steps {
		ctx.Actor = step.actor
		step.mut(&ctx)
		if err := ValidateTransition(step.from, step.to, ctx); err != nil {
			t.Fatalf("valid transition %s -> %s rejected: %v", step.from, step.to, err)
		}
		// Wrong authority must always be rejected.
		bad := ctx
		bad.Actor = AuthorityEvidence
		if step.actor == AuthorityEvidence {
			bad.Actor = AuthorityOrchestrator
		}
		if err := ValidateTransition(step.from, step.to, bad); err == nil {
			t.Fatalf("transition %s -> %s accepted wrong authority", step.from, step.to)
		}
	}
}

func mustService(t *testing.T, u UnitIdentity) string {
	t.Helper()
	s, err := u.ServiceName()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLifecycleGuardsRejectMissingOrInconsistentProofs(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	q := completeQuiescence(testQuiescence(t, u))
	m, _, report, pub := testSnapshotBundles(t, u)
	eu := u
	eu.Phase = PhaseEvaluator
	eexp := testExpectation(t, eu)
	eq := completeQuiescence(testQuiescence(t, eu))

	snapshotCtx := func() GuardContext {
		return GuardContext{
			Actor:      AuthorityOrchestrator,
			Quiescence: q, QuiescenceExpect: exp,
			StagedSnapshot: &m, SnapshotReport: &report, SnapshotPublication: pub,
		}
	}
	withEval := func(trust TrustClass, outcome EvaluationOutcome, target State) GuardContext {
		c := snapshotCtx()
		c.EvaluationRequirement = testEvaluationRequirement(u, true)
		c.EvaluatorQuiescenceExpect = eexp
		c.EvaluatorQuiescence = eq
		c.Evaluation = testEvaluationEvidence(eu, m.RootHash, report.ManifestDigest, outcome, trust)
		c.Terminal = testTerminalEvidence(u, target)
		return c
	}
	withStop := func(reason StopReason, target State) GuardContext {
		c := snapshotCtx()
		c.StopIntent = testStopIntent(u, reason)
		c.Terminal = testTerminalEvidence(u, target)
		return c
	}
	ce := cleanupExpectation(u)

	cases := []struct {
		name     string
		from, to State
		ctx      GuardContext
	}{
		{"evaluation before snapshot", StateSnapshotPublished, StateEvaluationAdmitted,
			GuardContext{Actor: AuthorityOrchestrator, QuiescenceExpect: exp}},
		{"evaluation admission without requirement", StateSnapshotPublished, StateEvaluationAdmitted,
			snapshotCtx()},
		{"evaluation admission with false requirement", StateSnapshotPublished, StateEvaluationAdmitted,
			func() GuardContext {
				c := snapshotCtx()
				c.EvaluationRequirement = testEvaluationRequirement(u, false)
				return c
			}()},
		{"completed with evaluation required", StateSnapshotPublished, StateCompleted,
			func() GuardContext {
				c := snapshotCtx()
				c.EvaluationRequirement = testEvaluationRequirement(u, true)
				c.Terminal = testTerminalEvidence(u, StateCompleted)
				return c
			}()},
		{"timed out without timeout reason", StateSnapshotPublished, StateTimedOut,
			withStop(StopReasonCancel, StateTimedOut)},
		{"cancelled without cancel reason", StateSnapshotPublished, StateCancelled,
			withStop(StopReasonTimeout, StateCancelled)},
		{"quiescence with no proof", StateSupervising, StateQuiescenceVerified,
			GuardContext{Actor: AuthoritySupervisor, QuiescenceExpect: exp}},
		{"quiescence wrong expectation", StateStopObserved, StateQuiescenceVerified,
			GuardContext{Actor: AuthoritySupervisor, Quiescence: q, QuiescenceExpect: func() QuiescenceExpectation {
				e := exp
				e.ApprovedWriteRevocationOwner = "other-owner"
				return e
			}()}},
		{"quiescence missing expectation", StateStopObserved, StateQuiescenceVerified,
			GuardContext{Actor: AuthoritySupervisor, Quiescence: q}},
		{"snapshot without staged manifest", StateQuiescenceVerified, StateSnapshotCreated,
			GuardContext{Actor: AuthorityCollector, Quiescence: q, QuiescenceExpect: exp}},
		{"snapshot verified without report", StateSnapshotCreated, StateSnapshotVerified,
			GuardContext{Actor: AuthorityCollector, QuiescenceExpect: exp, StagedSnapshot: &m}},
		{"published without publication proof", StateSnapshotVerified, StateSnapshotPublished,
			GuardContext{Actor: AuthorityEvidence, QuiescenceExpect: exp, StagedSnapshot: &m, SnapshotReport: &report}},
		{"eval pass with submission trust", StateEvaluationQuiescenceVerified, StateCompleted,
			withEval(TrustSubmissionControlled, EvaluationOutcomePassed, StateCompleted)},
		{"eval failed without trust", StateEvaluationQuiescenceVerified, StateFailed,
			withEval(TrustUnverified, EvaluationOutcomeFailed, StateFailed)},
		{"eval timeout with submission trust", StateEvaluationQuiescenceVerified, StateTimedOut,
			withEval(TrustSubmissionControlled, EvaluationOutcomeTimeout, StateTimedOut)},
		{"eval cancel with unavailable trust", StateEvaluationQuiescenceVerified, StateCancelled,
			withEval(TrustUnavailable, EvaluationOutcomeCancelled, StateCancelled)},
		{"release with failing proof", StateCleanupPending, StateReleased,
			GuardContext{Actor: AuthoritySupervisor, CleanupExpect: ce, CleanupProof: func() *CleanupProof {
				p := passingCleanupProof(t, u)
				p.Passed = false
				p.ResidueRemoved = false
				p.SlotReset = false
				p.Reason = "residue"
				return p
			}()}},
		{"quarantine without reason", StateCleanupPending, StateQuarantined,
			GuardContext{Actor: AuthoritySupervisor, CleanupExpect: ce}},
		{"quarantine without cleanup expectation", StateCleanupPending, StateQuarantined,
			GuardContext{Actor: AuthoritySupervisor, QuarantineReason: "oops"}},
		{"quarantine with passing proof", StateCleanupPending, StateQuarantined,
			GuardContext{Actor: AuthoritySupervisor, CleanupExpect: ce, QuarantineReason: "oops",
				CleanupProof: passingCleanupProof(t, u)}},
		{"no-create proof missing", StateDispatchIntent, StateStartRejectedNoCreate,
			GuardContext{Actor: AuthorityUnitController, QuiescenceExpect: exp}},
		{"no-create proof without expectation", StateDispatchIntent, StateStartRejectedNoCreate,
			GuardContext{Actor: AuthorityUnitController, NoCreate: testNoCreateProof(u)}},
		{"no-create proof wrong identity", StateDispatchIntent, StateStartRejectedNoCreate,
			GuardContext{Actor: AuthorityUnitController, QuiescenceExpect: exp,
				NoCreate: func() *NoCreateProof {
					p := testNoCreateProof(u)
					p.AttemptID = "attempt-00000002"
					return p
				}()}},
		{"stop intent wrong unit", StateSupervising, StateStopIntent,
			GuardContext{Actor: AuthorityOrchestrator, QuiescenceExpect: exp,
				StopIntent: func() *StopIntentEvidence {
					p := testStopIntent(u, StopReasonManual)
					p.Unit.SlotID = "apex-wl-2"
					return p
				}()}},
		{"terminal evidence wrong target", StateSnapshotPublished, StateCompleted,
			func() GuardContext {
				c := snapshotCtx()
				c.EvaluationRequirement = testEvaluationRequirement(u, false)
				c.Terminal = testTerminalEvidence(u, StateFailed)
				return c
			}()},
		{"terminal evidence wrong attempt", StateSnapshotPublished, StateCompleted,
			func() GuardContext {
				c := snapshotCtx()
				c.EvaluationRequirement = testEvaluationRequirement(u, false)
				c.Terminal = testTerminalEvidence(u, StateCompleted)
				c.Terminal.AttemptID = "attempt-00000002"
				return c
			}()},
		{"evaluation outcome missing evaluator quiescence", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.EvaluatorQuiescence = nil
				return c
			}()},
		{"evaluation outcome missing evaluator expectation", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.EvaluatorQuiescenceExpect = QuiescenceExpectation{}
				return c
			}()},
		{"evaluation outcome incomplete evaluator quiescence", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				qcopy := *c.EvaluatorQuiescence
				qcopy.WriteAuthorityRevoked = false
				c.EvaluatorQuiescence = &qcopy
				return c
			}()},
		{"evaluation outcome without evaluation requirement", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.EvaluationRequirement = nil
				return c
			}()},
		{"evaluation outcome with false evaluation requirement", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.EvaluationRequirement = testEvaluationRequirement(u, false)
				return c
			}()},
		{"evaluation outcome snapshot root mismatch", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.Evaluation.SnapshotRootHash = sumHex([]byte("other-root"))
				return c
			}()},
		{"evaluation outcome snapshot manifest digest mismatch", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.Evaluation.SnapshotManifestDigest = sumHex([]byte("other-manifest"))
				return c
			}()},
		{"evaluation outcome evaluator phase mismatch", StateEvaluationQuiescenceVerified, StateCompleted,
			func() GuardContext {
				c := withEval(TrustTrustedHarness, EvaluationOutcomePassed, StateCompleted)
				c.Evaluation.Unit.Phase = PhaseWorkload
				return c
			}()},
		{"evaluator quiescence wrong nonce", StateEvaluating, StateEvaluationQuiescenceVerified,
			func() GuardContext {
				c := snapshotCtx()
				other := eu
				other.AttemptNonce = "ffffffffffffffffffffffffffffffff"
				otherExp := testExpectation(t, other)
				c.EvaluatorQuiescenceExpect = otherExp
				c.EvaluatorQuiescence = completeQuiescence(testQuiescence(t, other))
				return c
			}()},
		{"evaluator quiescence wrong slot", StateEvaluating, StateEvaluationQuiescenceVerified,
			func() GuardContext {
				c := snapshotCtx()
				other := eu
				other.SlotID = "apex-wl-2"
				otherExp := testExpectation(t, other)
				c.EvaluatorQuiescenceExpect = otherExp
				c.EvaluatorQuiescence = completeQuiescence(testQuiescence(t, other))
				return c
			}()},
		{"evaluator quiescence without snapshot publication", StateEvaluating, StateEvaluationQuiescenceVerified,
			func() GuardContext {
				c := GuardContext{Actor: AuthoritySupervisor, QuiescenceExpect: exp}
				c.EvaluatorQuiescenceExpect = eexp
				c.EvaluatorQuiescence = eq
				return c
			}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateTransition(tc.from, tc.to, tc.ctx); err == nil {
				t.Fatalf("expected rejection for %s -> %s", tc.from, tc.to)
			}
		})
	}

	// Positive quarantine path with reason and cleanup expectation.
	if err := ValidateTransition(StateCleanupPending, StateQuarantined, GuardContext{
		Actor: AuthoritySupervisor, QuiescenceExpect: exp,
		CleanupExpect: ce, QuarantineReason: "cleanup proof failed",
	}); err != nil {
		t.Fatalf("quarantine with reason should be accepted: %v", err)
	}
	// Positive no-create proof path bound to exact expectation.
	if err := ValidateTransition(StateDispatchIntent, StateStartRejectedNoCreate, GuardContext{
		Actor: AuthorityUnitController, QuiescenceExpect: exp, NoCreate: testNoCreateProof(u),
	}); err != nil {
		t.Fatalf("valid no-create proof rejected: %v", err)
	}
	// Positive trusted evaluation timeout/cancel paths.
	if err := ValidateTransition(StateEvaluationQuiescenceVerified, StateTimedOut,
		withEval(TrustTrustedHarness, EvaluationOutcomeTimeout, StateTimedOut)); err != nil {
		t.Fatalf("trusted evaluation timeout rejected: %v", err)
	}
	if err := ValidateTransition(StateEvaluationQuiescenceVerified, StateCancelled,
		withEval(TrustTrustedHarness, EvaluationOutcomeCancelled, StateCancelled)); err != nil {
		t.Fatalf("trusted evaluation cancellation rejected: %v", err)
	}
	if err := ValidateTransition(StateAdmitted, StateReleased, GuardContext{Actor: AuthorityOrchestrator}); err == nil {
		t.Fatal("disallowed transition accepted")
	}
}

func TestCleanupWorkloadCrossBinding(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	proof := passingCleanupProof(t, u)
	cleanup := cleanupExpectation(u)

	validRelease := GuardContext{
		Actor: AuthoritySupervisor, QuiescenceExpect: exp,
		CleanupExpect: cleanup, CleanupProof: proof,
	}
	if err := ValidateTransition(StateCleanupPending, StateReleased, validRelease); err != nil {
		t.Fatalf("valid matching cleanup rejected: %v", err)
	}

	validQuarantine := GuardContext{
		Actor: AuthoritySupervisor, QuiescenceExpect: exp,
		CleanupExpect: cleanup, QuarantineReason: "cleanup failed",
	}
	if err := ValidateTransition(StateCleanupPending, StateQuarantined, validQuarantine); err != nil {
		t.Fatalf("valid matching quarantine rejected: %v", err)
	}

	mutations := []struct {
		name string
		ctx  GuardContext
	}{
		{"missing workload expectation", GuardContext{Actor: AuthoritySupervisor, CleanupExpect: cleanup, CleanupProof: proof}},
		{"missing cleanup expectation", GuardContext{Actor: AuthoritySupervisor, QuiescenceExpect: exp, CleanupProof: proof}},
		{"different attempt", func() GuardContext {
			c := validRelease
			c.CleanupExpect.AttemptID = "attempt-00000002"
			c.CleanupProof.AttemptID = "attempt-00000002"
			return c
		}()},
		{"different unit nonce", func() GuardContext {
			c := validRelease
			c.CleanupExpect.Unit.AttemptNonce = "ffffffffffffffffffffffffffffffff"
			c.CleanupProof.UnitName = "apex-agent-ffffffffffffffffffffffffffffffff-workload.service"
			return c
		}()},
		{"different slot", func() GuardContext {
			c := validRelease
			c.CleanupExpect.Unit.SlotID = "apex-wl-2"
			c.CleanupProof.SlotID = "apex-wl-2"
			return c
		}()},
		{"different boot", func() GuardContext {
			c := validRelease
			c.CleanupExpect.Unit.BootID = "12345678-1234-1234-1234-123456789abd"
			c.CleanupProof.BootID = "12345678-1234-1234-1234-123456789abd"
			return c
		}()},
		{"different fencing", func() GuardContext {
			c := validRelease
			c.CleanupExpect.Unit.FencingGeneration++
			c.CleanupProof.FencingGeneration++
			return c
		}()},
		{"unrelated workload scope", func() GuardContext {
			c := validRelease
			other := u
			other.SlotID = "apex-wl-9"
			other.BootID = "99999999-9999-4999-8999-999999999999"
			other.FencingGeneration = 99
			c.QuiescenceExpect = testExpectation(t, other)
			return c
		}()},
		{"quarantine mismatched attempt", func() GuardContext {
			c := validQuarantine
			c.CleanupExpect.AttemptID = "attempt-00000002"
			return c
		}()},
	}

	for _, tc := range mutations {
		t.Run(tc.name+" release", func(t *testing.T) {
			if err := ValidateTransition(StateCleanupPending, StateReleased, tc.ctx); err == nil {
				t.Fatalf("cleanup mismatch accepted for release: %+v", tc.ctx)
			}
		})
		if tc.name == "quarantine mismatched attempt" {
			continue
		}
		quarantineCtx := tc.ctx
		quarantineCtx.CleanupProof = nil
		quarantineCtx.QuarantineReason = "cleanup scope failed"
		t.Run(tc.name+" quarantine", func(t *testing.T) {
			if err := ValidateTransition(StateCleanupPending, StateQuarantined, quarantineCtx); err == nil {
				t.Fatalf("cleanup mismatch accepted for quarantine: %+v", quarantineCtx)
			}
		})
	}

	mismatchedQuarantineProof := validQuarantine
	mismatchedQuarantineProof.CleanupProof = proof
	mismatchedQuarantineProof.CleanupExpect.AttemptID = "attempt-00000002"
	mismatchedQuarantineProof.CleanupProof.AttemptID = "attempt-00000002"
	if err := ValidateTransition(StateCleanupPending, StateQuarantined, mismatchedQuarantineProof); err == nil {
		t.Fatal("quarantine with mismatched identity and proof accepted")
	}
}

func TestSnapshotVerifiedCanonicalGuard(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	m, _, report, pub := testSnapshotBundles(t, u)

	tr, ok := LookupTransition(StateSnapshotCreated, StateSnapshotVerified)
	if !ok {
		t.Fatal("snapshot verification transition missing")
	}
	foundVerified := false
	foundStaged := false
	for _, guard := range tr.Guards {
		if guard == ReqSnapshotVerified {
			foundVerified = true
		}
		if guard == ReqStagedVerified {
			foundStaged = true
		}
	}
	if !foundVerified || foundStaged {
		t.Fatalf("canonical snapshot verification guards = %v", tr.Guards)
	}

	valid := GuardContext{
		Actor: AuthorityCollector, QuiescenceExpect: exp,
		StagedSnapshot: &m, SnapshotReport: &report,
	}
	if err := ValidateTransition(StateSnapshotCreated, StateSnapshotVerified, valid); err != nil {
		t.Fatalf("valid snapshot verification rejected: %v", err)
	}

	badReport := report
	badReport.ContentIntegrityValid = false
	if err := ValidateTransition(StateSnapshotCreated, StateSnapshotVerified, GuardContext{
		Actor: AuthorityCollector, QuiescenceExpect: exp,
		StagedSnapshot: &m, SnapshotReport: &badReport,
	}); err == nil {
		t.Fatal("invalid staged integrity report accepted")
	}

	badAttempt := m
	badAttempt.AttemptID = "attempt-00000002"
	if err := ValidateTransition(StateSnapshotCreated, StateSnapshotVerified, GuardContext{
		Actor: AuthorityCollector, QuiescenceExpect: exp,
		StagedSnapshot: &badAttempt, SnapshotReport: &report,
	}); err == nil {
		t.Fatal("snapshot with wrong attempt identity accepted")
	}

	publish, ok := LookupTransition(StateSnapshotVerified, StateSnapshotPublished)
	if !ok {
		t.Fatal("snapshot publication transition missing")
	}
	foundPublication := false
	for _, guard := range publish.Guards {
		if guard == ReqSnapshotPublished {
			foundPublication = true
		}
	}
	if !foundPublication {
		t.Fatalf("snapshot publication missing separate publication guard: %v", publish.Guards)
	}
	if err := ValidateTransition(StateSnapshotVerified, StateSnapshotPublished, GuardContext{
		Actor: AuthorityEvidence, QuiescenceExpect: exp,
		StagedSnapshot: &m, SnapshotReport: &report,
	}); err == nil {
		t.Fatal("snapshot publication bypassed with missing publication proof")
	}
	if err := ValidateTransition(StateSnapshotVerified, StateSnapshotPublished, GuardContext{
		Actor: AuthorityEvidence, QuiescenceExpect: exp,
		StagedSnapshot: &m, SnapshotReport: &report, SnapshotPublication: pub,
	}); err != nil {
		t.Fatalf("valid publication proof rejected: %v", err)
	}
}

func TestLifecycleTableAllGuardedEdgesRejectEmptyProofsAndWrongAuthority(t *testing.T) {
	for _, tr := range Transitions() {
		t.Run(string(tr.From)+"->"+string(tr.To), func(t *testing.T) {
			ctx := GuardContext{Actor: tr.Authority}
			err := ValidateTransition(tr.From, tr.To, ctx)
			if len(tr.Guards) > 0 && err == nil {
				t.Fatal("guarded transition accepted empty proof context")
			}
			if len(tr.Guards) == 0 && err != nil {
				t.Fatalf("unguarded transition rejected empty context: %v", err)
			}
			wrong := tr.Authority
			for _, a := range []Authority{AuthorityOrchestrator, AuthoritySupervisor, AuthorityUnitController, AuthorityCollector, AuthorityEvidence} {
				if a != tr.Authority {
					wrong = a
					break
				}
			}
			ctx.Actor = wrong
			if err := ValidateTransition(tr.From, tr.To, ctx); err == nil {
				t.Fatalf("transition accepted wrong authority %s instead of %s", wrong, tr.Authority)
			}
			ctx.Actor = Authority("unknown")
			if err := ValidateTransition(tr.From, tr.To, ctx); err == nil {
				t.Fatal("transition accepted unknown authority")
			}
		})
	}
	// Every state pair not present in the canonical table is rejected.
	allowed := map[[2]State]bool{}
	for _, tr := range Transitions() {
		allowed[[2]State{tr.From, tr.To}] = true
	}
	for _, from := range AllStates() {
		for _, to := range AllStates() {
			if allowed[[2]State{from, to}] {
				continue
			}
			if err := ValidateTransition(from, to, GuardContext{Actor: AuthorityOrchestrator}); err == nil {
				t.Fatalf("non-canonical transition %s -> %s accepted", from, to)
			}
		}
	}
}

func TestLifecycleNoCreateBranchProofs(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	noCreate := testNoCreateProof(u)
	terminal := testTerminalEvidence(u, StateFailed)

	if err := ValidateTransition(StateDispatchIntent, StateStartRejectedNoCreate, GuardContext{
		Actor: AuthorityUnitController, QuiescenceExpect: exp, NoCreate: noCreate,
	}); err != nil {
		t.Fatalf("valid no-create rejection transition failed: %v", err)
	}
	if err := ValidateTransition(StateStartRejectedNoCreate, StateFailed, GuardContext{
		Actor: AuthorityOrchestrator, QuiescenceExpect: exp, NoCreate: noCreate, Terminal: terminal,
	}); err != nil {
		t.Fatalf("valid no-create terminal transition failed: %v", err)
	}
	if err := ValidateTransition(StateDispatchIntent, StateStartRejectedNoCreate, GuardContext{
		Actor: AuthorityUnitController, QuiescenceExpect: exp,
		NoCreate: &NoCreateProof{SchemaVersion: "1", AttemptID: "attempt-00000001", Unit: u, Reason: "x"},
	}); err == nil {
		t.Fatal("malformed no-create proof accepted")
	}
	if err := ValidateTransition(StateStartRejectedNoCreate, StateFailed, GuardContext{
		Actor: AuthorityOrchestrator, QuiescenceExpect: exp, NoCreate: noCreate,
	}); err == nil {
		t.Fatal("no-create terminal transition without terminal evidence accepted")
	}
	if err := ValidateTransition(StateAdmitted, StateFailed, GuardContext{
		Actor: AuthorityOrchestrator, QuiescenceExpect: exp, NoCreate: noCreate,
	}); err != nil {
		t.Fatalf("valid pre-dispatch failure rejected: %v", err)
	}
	if err := ValidateTransition(StateClaimed, StateFailed, GuardContext{
		Actor: AuthorityOrchestrator, QuiescenceExpect: exp, NoCreate: noCreate,
	}); err != nil {
		t.Fatalf("valid pre-dispatch abort rejected: %v", err)
	}
}

func TestLifecycleEvaluationTrustAndIdentityMatrix(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	m, sexp, report, pub := testSnapshotBundles(t, u)
	eu := u
	eu.Phase = PhaseEvaluator
	eexp := testExpectation(t, eu)
	eq := completeQuiescence(testQuiescence(t, eu))

	base := GuardContext{
		Actor:      AuthorityOrchestrator,
		Quiescence: qFromManifest(m), QuiescenceExpect: exp,
		StagedSnapshot: &m, SnapshotReport: &report, SnapshotPublication: pub,
		EvaluationRequirement:     testEvaluationRequirement(u, true),
		EvaluatorQuiescenceExpect: eexp, EvaluatorQuiescence: eq,
	}
	targets := []struct {
		state   State
		outcome EvaluationOutcome
	}{
		{StateCompleted, EvaluationOutcomePassed},
		{StateFailed, EvaluationOutcomeFailed},
		{StateTimedOut, EvaluationOutcomeTimeout},
		{StateCancelled, EvaluationOutcomeCancelled},
	}
	for _, target := range targets {
		t.Run(string(target.state), func(t *testing.T) {
			for _, trust := range []TrustClass{TrustTrustedHarness, TrustSubmissionControlled, TrustUnverified, TrustUnavailable} {
				ctx := base
				ctx.Evaluation = testEvaluationEvidence(eu, m.RootHash, report.ManifestDigest, target.outcome, trust)
				ctx.Terminal = testTerminalEvidence(u, target.state)
				err := ValidateTransition(StateEvaluationQuiescenceVerified, target.state, ctx)
				if trust == TrustTrustedHarness && err != nil {
					t.Fatalf("trusted outcome %s rejected: %v", target.outcome, err)
				}
				if trust != TrustTrustedHarness && err == nil {
					t.Fatalf("%s outcome committed with trust class %q", target.outcome, trust)
				}
			}
			// Wrong outcome for transition target fails.
			ctx := base
			wrong := target.outcome
			if wrong == EvaluationOutcomePassed {
				wrong = EvaluationOutcomeFailed
			} else {
				wrong = EvaluationOutcomePassed
			}
			ctx.Evaluation = testEvaluationEvidence(eu, m.RootHash, report.ManifestDigest, wrong, TrustTrustedHarness)
			ctx.Terminal = testTerminalEvidence(u, target.state)
			if err := ValidateTransition(StateEvaluationQuiescenceVerified, target.state, ctx); err == nil {
				t.Fatal("evaluation outcome not matching transition target accepted")
			}
		})
	}

	// Evaluator identity must share nonce, slot, boot and fencing epoch.
	mutations := map[string]func(*UnitIdentity){
		"nonce":   func(x *UnitIdentity) { x.AttemptNonce = "ffffffffffffffffffffffffffffffff" },
		"slot":    func(x *UnitIdentity) { x.SlotID = "apex-wl-2" },
		"boot":    func(x *UnitIdentity) { x.BootID = "12345678-1234-1234-1234-123456789abd" },
		"fencing": func(x *UnitIdentity) { x.FencingGeneration++ },
		"phase":   func(x *UnitIdentity) { x.Phase = PhaseWorkload },
	}
	for name, mut := range mutations {
		t.Run("bad evaluator "+name, func(t *testing.T) {
			badUnit := eu
			mut(&badUnit)
			badExp := testExpectation(t, badUnit)
			badQ := completeQuiescence(testQuiescence(t, badUnit))
			ctx := base
			ctx.Evaluation = testEvaluationEvidence(badUnit, m.RootHash, report.ManifestDigest, EvaluationOutcomePassed, TrustTrustedHarness)
			ctx.Terminal = testTerminalEvidence(u, StateCompleted)
			ctx.EvaluatorQuiescenceExpect = badExp
			ctx.EvaluatorQuiescence = badQ
			if err := ValidateTransition(StateEvaluationQuiescenceVerified, StateCompleted, ctx); err == nil {
				t.Fatalf("evaluation with mismatched evaluator %s accepted", name)
			}
		})
	}
	// Sanity check fixture expectations agree.
	if sexp.Quiescence.Unit != u {
		t.Fatal("snapshot expectation unit mismatch")
	}
}

func qFromManifest(m SnapshotManifest) *QuiescenceEvidence {
	q := m.Quiescence.Clone()
	return &q
}

func TestStopReasonValidation(t *testing.T) {
	for _, r := range []StopReason{StopReasonTimeout, StopReasonCancel, StopReasonManual} {
		if err := ValidateStopReasonForAction(r); err != nil {
			t.Fatalf("valid stop reason %q rejected: %v", r, err)
		}
	}
	for _, r := range []StopReason{StopReasonNone, "other", "TIMEOUT"} {
		if err := ValidateStopReasonForAction(r); err == nil {
			t.Fatalf("invalid stop reason %q accepted", r)
		}
	}
}
