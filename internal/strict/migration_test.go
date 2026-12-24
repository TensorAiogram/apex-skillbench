package strict

import (
	"strings"
	"testing"
)

func legacyRec(state LegacyAttemptState, h string) LegacyAttempt {
	return LegacyAttempt{
		AttemptID: "attempt-legacy-1", State: state, Integrity: LegacyIntegrityVerified,
		RecordHash: sumHex([]byte(h)),
	}
}

func legacyNoLaunchProof() *LegacyNoLaunchProof {
	return &LegacyNoLaunchProof{
		SchemaVersion: "1", Source: "legacy-store-audit", Digest: sumHex([]byte("no-launch")),
		ObservedAt: "2026-12-24T10:00:00Z",
	}
}

func legacyLaunchObservation() *LegacyLaunchObservation {
	return &LegacyLaunchObservation{
		SchemaVersion: "1", Source: "legacy-launch-audit", Digest: sumHex([]byte("launch")),
		ObservedAt: "2026-12-24T10:00:00Z",
	}
}

func legacyAmbiguity() *LegacyAmbiguityRecord {
	return &LegacyAmbiguityRecord{
		SchemaVersion: "1", Source: "legacy-store-audit", Reason: "conflicting journal entries",
		Digest: sumHex([]byte("ambiguous")), ObservedAt: "2026-12-24T10:00:00Z",
	}
}

func legacyPendingTransaction() *LegacyPendingTransaction {
	return &LegacyPendingTransaction{
		SchemaVersion: "1", TransactionType: "prepare", Digest: sumHex([]byte("pending")),
		ObservedAt: "2026-12-24T10:00:00Z",
	}
}

func TestLegacyStateMapping(t *testing.T) {
	rec := legacyRec(LegacyStateAdmitted, "admitted")
	m, err := MapLegacyAttempt(rec)
	if err != nil || m.CanonicalState != StateAdmitted || m.ProcessEvidence || m.RequiresCleanup {
		t.Fatalf("ADMITTED mapping = %+v, %v", m, err)
	}

	rec = legacyRec(LegacyStateClaimed, "claimed")
	m, err = MapLegacyAttempt(rec)
	if err != nil || m.CanonicalState != StateClaimed || !m.OwnershipOnly || m.ProcessEvidence {
		t.Fatalf("CLAIMED mapping = %+v, %v", m, err)
	}

	rec = legacyRec(LegacyStateAborted, "aborted-proven")
	rec.NoLaunchProof = legacyNoLaunchProof()
	m, err = MapLegacyAttempt(rec)
	if err != nil || m.CanonicalState != StateFailed || !m.RequiresCleanup || m.ProcessEvidence {
		t.Fatalf("proven ABORTED mapping = %+v, %v", m, err)
	}

	rec = legacyRec(LegacyStateAborted, "aborted-unproven")
	m, err = MapLegacyAttempt(rec)
	if err != nil || m.CanonicalState != StateIndeterminate || !m.RequiresHalt || !m.RequiresCleanup || m.ProcessEvidence {
		t.Fatalf("unproven ABORTED mapping = %+v, %v", m, err)
	}

	rec = legacyRec(LegacyStateAborted, "aborted-launched")
	rec.LaunchObservation = legacyLaunchObservation()
	m, err = MapLegacyAttempt(rec)
	if err != nil || m.CanonicalState != StateIndeterminate || !m.RequiresHalt || !m.RequiresCleanup {
		t.Fatalf("launched ABORTED mapping = %+v, %v", m, err)
	}

	rec = legacyRec(LegacyStateIndeterminate, "indeterminate")
	m, err = MapLegacyAttempt(rec)
	if err != nil || m.CanonicalState != StateHalted || !m.RequiresCleanup || !m.RequiresHalt {
		t.Fatalf("INDETERMINATE mapping = %+v, %v", m, err)
	}

	rec = legacyRec(LegacyStateAborted, "conflict")
	rec.NoLaunchProof = legacyNoLaunchProof()
	rec.LaunchObservation = legacyLaunchObservation()
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("contradictory no-launch and launch evidence accepted")
	}
	rec = legacyRec(LegacyStateAborted, "ambiguous")
	rec.Ambiguity = legacyAmbiguity()
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("ambiguous record accepted")
	}
	rec = legacyRec(LegacyStateAborted, "corrupt")
	rec.Integrity = LegacyIntegrityCorrupt
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("corrupt record accepted")
	}
	rec = legacyRec(LegacyStateAborted, "missing-integrity")
	rec.Integrity = ""
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("record without integrity status accepted")
	}
	rec = legacyRec("UNKNOWN", "bad")
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("unknown legacy state accepted")
	}
	rec = legacyRec(LegacyStateClaimed, "badhash")
	rec.RecordHash = "short"
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("invalid legacy record hash accepted")
	}
	rec = legacyRec(LegacyStateClaimed, "badid")
	rec.AttemptID = "x"
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("invalid legacy attempt id accepted")
	}

	// Malformed structured proofs are rejected, never treated as true flags.
	rec = legacyRec(LegacyStateAborted, "malformed-proof")
	rec.NoLaunchProof = &LegacyNoLaunchProof{
		SchemaVersion: "1", Source: "legacy-store-audit", Digest: "not-a-digest",
		ObservedAt: "2026-12-24T10:00:00Z",
	}
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("malformed no-launch proof accepted")
	}
	rec = legacyRec(LegacyStateAborted, "malformed-launch")
	rec.LaunchObservation = &LegacyLaunchObservation{
		SchemaVersion: "2", Source: "legacy-launch-audit",
		Digest: sumHex([]byte("launch")), ObservedAt: "2026-12-24T10:00:00Z",
	}
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("wrong-schema launch observation accepted")
	}
	rec = legacyRec(LegacyStateAborted, "malformed-ambiguity")
	rec.Ambiguity = &LegacyAmbiguityRecord{
		SchemaVersion: "1", Source: "legacy-store-audit", Reason: "",
		Digest: sumHex([]byte("ambiguous")), ObservedAt: "2026-12-24T10:00:00Z",
	}
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("malformed ambiguity record accepted")
	}
}

func TestLegacyMigrationPlanFailClosed(t *testing.T) {
	recs := []LegacyAttempt{
		legacyRec(LegacyStateAdmitted, "a"),
		func() LegacyAttempt {
			r := legacyRec(LegacyStateClaimed, "c")
			r.AttemptID = "attempt-legacy-2"
			return r
		}(),
	}
	store := LegacyStore{
		SourceSchemaVersion: "1", Integrity: LegacyIntegrityVerified, Records: recs,
	}
	plan, err := PlanLegacyMigration(store, StrictExecutionSchemaVersion)
	if err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
	if !plan.Atomic || !plan.PreserveLegacy || len(plan.Mappings) != 2 {
		t.Fatalf("unexpected plan %+v", plan)
	}
	if plan.Mappings[1].ProcessEvidence || !plan.Mappings[1].OwnershipOnly {
		t.Fatalf("claimed mapping lost ownership-only semantics: %+v", plan.Mappings[1])
	}
	if err := plan.Validate(); err != nil {
		t.Fatalf("produced plan failed validation: %v", err)
	}
	digest, err := plan.Digest()
	if err != nil || !isSHA256Hex(digest) {
		t.Fatalf("plan digest = %q, %v", digest, err)
	}

	// Any ambiguous record rejects the whole plan, preserving all records.
	bad := store
	bad.Records = append([]LegacyAttempt(nil), recs...)
	bad.Records[1].Ambiguity = legacyAmbiguity()
	if p, err := PlanLegacyMigration(bad, StrictExecutionSchemaVersion); err == nil || len(p.Mappings) != 0 {
		t.Fatalf("ambiguous store produced partial plan: %+v %v", p, err)
	}
	bad = store
	bad.PendingTransaction = legacyPendingTransaction()
	if _, err := PlanLegacyMigration(bad, StrictExecutionSchemaVersion); err == nil {
		t.Fatal("pending transaction store accepted")
	}
	bad = store
	bad.PendingTransaction = &LegacyPendingTransaction{SchemaVersion: "1", TransactionType: "prepare"}
	if _, err := PlanLegacyMigration(bad, StrictExecutionSchemaVersion); err == nil {
		t.Fatal("malformed pending transaction store accepted")
	}
	bad = store
	bad.Integrity = LegacyIntegrityCorrupt
	if _, err := PlanLegacyMigration(bad, StrictExecutionSchemaVersion); err == nil {
		t.Fatal("corrupt store accepted")
	}
	bad = store
	bad.Integrity = ""
	if _, err := PlanLegacyMigration(bad, StrictExecutionSchemaVersion); err == nil {
		t.Fatal("store without integrity status accepted")
	}
	if _, err := PlanLegacyMigration(store, "1"); err == nil {
		t.Fatal("same-version migration accepted")
	}
	if _, err := PlanLegacyMigration(store, "3"); err == nil {
		t.Fatal("unknown target schema accepted")
	}
	if _, err := PlanLegacyMigration(LegacyStore{SourceSchemaVersion: "2", Integrity: LegacyIntegrityVerified}, "2"); err == nil {
		t.Fatal("rollback/downgrade target accepted")
	}
	if _, err := PlanLegacyMigration(LegacyStore{SourceSchemaVersion: "", Integrity: LegacyIntegrityVerified}, "2"); err == nil {
		t.Fatal("unversioned store accepted")
	}
	dup := store
	dup.Records = []LegacyAttempt{recs[0], recs[0]}
	if _, err := PlanLegacyMigration(dup, StrictExecutionSchemaVersion); err == nil {
		t.Fatal("duplicate attempt ids accepted")
	}
}

func TestMigrationStatusesUseExactNames(t *testing.T) {
	plan, err := PlanLegacyMigration(LegacyStore{
		SourceSchemaVersion: "1", Integrity: LegacyIntegrityVerified,
		Records: []LegacyAttempt{legacyRec(LegacyStateIndeterminate, "i")},
	}, StrictExecutionSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mappings[0].CanonicalState != StateHalted {
		t.Fatalf("expected HALTED, got %q", plan.Mappings[0].CanonicalState)
	}
	if !strings.Contains(plan.Mappings[0].Reason, "HALTED") {
		t.Fatal("mapping reason missing terminal explanation")
	}
}

func TestMigrationPlanOrderingAndDigestStability(t *testing.T) {
	recA := legacyRec(LegacyStateAdmitted, "a")
	recA.AttemptID = "attempt-legacy-1"
	recB := legacyRec(LegacyStateClaimed, "b")
	recB.AttemptID = "attempt-legacy-2"
	store := LegacyStore{
		SourceSchemaVersion: "1", Integrity: LegacyIntegrityVerified,
		Records: []LegacyAttempt{recB, recA},
	}
	plan, err := PlanLegacyMigration(store, StrictExecutionSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mappings[0].AttemptID != "attempt-legacy-1" || plan.Mappings[1].AttemptID != "attempt-legacy-2" {
		t.Fatalf("mappings not sorted: %+v", plan.Mappings)
	}
	reordered := store
	reordered.Records = []LegacyAttempt{recA, recB}
	plan2, err := PlanLegacyMigration(reordered, StrictExecutionSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	d1, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	d2, err := plan2.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatalf("plan digest depends on input order: %s != %s", d1, d2)
	}
}

func TestMigrationRejectsMalformedVersionsAndProofPlacement(t *testing.T) {
	rec := legacyRec(LegacyStateAdmitted, "a")
	rec.NoLaunchProof = legacyNoLaunchProof()
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("ADMITTED record with no-launch proof accepted")
	}
	rec = legacyRec(LegacyStateClaimed, "b")
	rec.LaunchObservation = legacyLaunchObservation()
	if _, err := MapLegacyAttempt(rec); err == nil {
		t.Fatal("CLAIMED record with launch observation accepted")
	}

	valid := LegacyStore{
		SourceSchemaVersion: "1", Integrity: LegacyIntegrityVerified,
		Records: []LegacyAttempt{legacyRec(LegacyStateAdmitted, "a")},
	}
	for _, version := range []string{"01", "+1", " 1", "1 ", "0x1"} {
		bad := valid
		bad.SourceSchemaVersion = version
		if _, err := PlanLegacyMigration(bad, StrictExecutionSchemaVersion); err == nil {
			t.Fatalf("non-canonical source schema %q accepted", version)
		}
	}
	if _, err := PlanLegacyMigration(valid, "02"); err == nil {
		t.Fatal("non-canonical target schema accepted")
	}

	plan, err := PlanLegacyMigration(valid, StrictExecutionSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	badPlan := plan
	badPlan.SourceSchemaVersion = "01"
	if err := badPlan.Validate(); err == nil {
		t.Fatal("plan with non-canonical schema accepted")
	}
	badPlan = plan
	badPlan.Mappings = []MigrationMapping{plan.Mappings[0], plan.Mappings[0]}
	if err := badPlan.Validate(); err == nil {
		t.Fatal("plan with duplicate mappings accepted")
	}
	badPlan = plan
	badPlan.Mappings = append([]MigrationMapping(nil), plan.Mappings...)
	badPlan.Mappings[0].ProcessEvidence = true
	if err := badPlan.Validate(); err == nil {
		t.Fatal("plan claiming process evidence accepted")
	}
	badPlan = plan
	badPlan.Mappings = append([]MigrationMapping(nil), plan.Mappings...)
	badPlan.Mappings[0].CanonicalState = "UNKNOWN"
	if err := badPlan.Validate(); err == nil {
		t.Fatal("plan with unknown canonical state accepted")
	}
	badPlan = plan
	badPlan.Mappings = append([]MigrationMapping(nil), plan.Mappings...)
	badPlan.Mappings[0].SourceRecordHash = "short"
	if err := badPlan.Validate(); err == nil {
		t.Fatal("plan with malformed source hash accepted")
	}
	badPlan = plan
	badPlan.Atomic = false
	if err := badPlan.Validate(); err == nil {
		t.Fatal("non-atomic plan accepted")
	}
	badPlan = plan
	badPlan.Mappings = append([]MigrationMapping(nil), plan.Mappings...)
	badPlan.Mappings[0].Reason = "bad\nreason"
	if err := badPlan.Validate(); err == nil {
		t.Fatal("plan with control character in reason accepted")
	}
	// Semantically forged mappings must not validate even when structurally
	// populated with known states and hashes.
	claimedRec := legacyRec(LegacyStateClaimed, "claimed")
	claimedRec.AttemptID = "attempt-legacy-2"
	claimedPlan, err := PlanLegacyMigration(LegacyStore{
		SourceSchemaVersion: "1", Integrity: LegacyIntegrityVerified,
		Records: []LegacyAttempt{legacyRec(LegacyStateAdmitted, "a"), claimedRec},
	}, StrictExecutionSchemaVersion)
	if err != nil {
		t.Fatal(err)
	}
	forged := []struct {
		name  string
		index int
		base  MigrationPlan
		mut   func(*MigrationMapping)
	}{
		{"admitted to completed", 0, plan, func(m *MigrationMapping) { m.CanonicalState = StateCompleted }},
		{"claimed dropped ownership", 1, claimedPlan, func(m *MigrationMapping) { m.OwnershipOnly = false }},
		{"claimed requires cleanup", 1, claimedPlan, func(m *MigrationMapping) { m.RequiresCleanup = true }},
		{"admitted requires halt", 0, plan, func(m *MigrationMapping) { m.RequiresHalt = true }},
		{"unknown legacy state", 0, plan, func(m *MigrationMapping) { m.LegacyState = "OTHER" }},
	}
	for _, tc := range forged {
		t.Run(tc.name, func(t *testing.T) {
			bad := tc.base
			bad.Mappings = append([]MigrationMapping(nil), tc.base.Mappings...)
			tc.mut(&bad.Mappings[tc.index])
			if err := bad.Validate(); err == nil {
				t.Fatalf("forged mapping accepted: %s", tc.name)
			}
		})
	}
}
