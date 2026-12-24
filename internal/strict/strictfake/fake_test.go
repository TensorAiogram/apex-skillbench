package strictfake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/strict"
)

var (
	_ Broker            = (*FakeBroker)(nil)
	_ Supervisor        = (*FakeSupervisor)(nil)
	_ Collector         = (*FakeCollector)(nil)
	_ EvidencePublisher = (*FakeEvidenceStore)(nil)
)

func fixtureUnit() strict.UnitIdentity {
	return strict.UnitIdentity{
		AttemptNonce:      "fedcba9876543210fedcba9876543210",
		Phase:             strict.PhaseWorkload,
		SlotID:            "apex-wl-2",
		BootID:            "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
		FencingGeneration: 3,
	}
}

func fakeExpectation(t *testing.T, u strict.UnitIdentity) strict.QuiescenceExpectation {
	t.Helper()
	e, err := strict.NewQuiescenceExpectation("attempt-fake-0001", u, "00112233445566778899aabbccddeeff", "fake-approved-owner")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func fakeQuiescence(t *testing.T, u strict.UnitIdentity) strict.QuiescenceEvidence {
	t.Helper()
	exp := fakeExpectation(t, u)
	f := false
	service, _ := u.ServiceName()
	slice, _ := u.SliceName()
	return strict.QuiescenceEvidence{
		SchemaVersion: "1", Phase: exp.Phase, AttemptID: exp.AttemptID, SlotID: u.SlotID,
		UnitName: service, SliceName: slice, InvocationID: exp.InvocationID,
		ControlGroupPath: exp.ControlGroupPath, BootID: u.BootID,
		FencingGeneration: u.FencingGeneration, CgroupEventsPopulated: &f,
		WriteAuthorityRevoked: true, WriteRevocationOwner: "fake-approved-owner",
		ObservationSource: "fake-observation", ObservedAt: "2026-12-24T10:00:00Z",
	}
}

func TestFaultInjectorLimitsAndCalls(t *testing.T) {
	// A zero-value injector is usable rather than panicking on an uninitialized
	// call map.
	var zero FaultInjector
	if err := zero.Before(OpCreateUnit); err != nil {
		t.Fatalf("zero injector Before = %v", err)
	}
	if zero.Calls(OpCreateUnit) != 1 {
		t.Fatalf("zero injector calls = %d", zero.Calls(OpCreateUnit))
	}
	f := NewFaultInjector()
	boom := errors.New("boom")
	f.Add(FaultRule{Operation: OpStartUnit, Kind: FaultErrorBefore, Err: boom, Limit: 2})
	if err := f.Before(OpStartUnit); !errors.Is(err, boom) {
		t.Fatalf("first fault = %v", err)
	}
	if err := f.Before(OpStartUnit); !errors.Is(err, boom) {
		t.Fatalf("second fault = %v", err)
	}
	if err := f.Before(OpStartUnit); err != nil {
		t.Fatalf("third call should pass: %v", err)
	}
	if f.Calls(OpStartUnit) != 3 {
		t.Fatalf("calls = %d", f.Calls(OpStartUnit))
	}
	f.Add(FaultRule{Operation: OpStopUnit, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if err := f.AfterEffect(OpStopUnit); !errors.Is(err, ErrLostReply) {
		t.Fatalf("lost reply = %v", err)
	}
	if err := f.AfterEffect(OpStopUnit); err != nil {
		t.Fatalf("limited reasong should match once: %v", err)
	}
}

func TestFakeBrokerLostRepliesAndNoDuplicateEffects(t *testing.T) {
	ctx := context.Background()
	u := fixtureUnit()
	req := DispatchRequest{AttemptID: "attempt-fake-0001", Identity: u}

	faults := NewFaultInjector()
	b := NewFakeBroker(faults)
	faults.Add(FaultRule{Operation: OpCreateUnit, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if _, err := b.EnsureUnit(ctx, req); !errors.Is(err, ErrLostReply) {
		t.Fatalf("create lost reply = %v", err)
	}
	if b.CreateEffects() != 1 {
		t.Fatalf("create effects = %d", b.CreateEffects())
	}
	obs, err := b.EnsureUnit(ctx, req)
	if err != nil || !obs.Loaded || obs.UnitName == "" {
		t.Fatalf("reconcile ensure = %+v, %v", obs, err)
	}
	if b.CreateEffects() != 1 {
		t.Fatalf("ensure reconcile duplicated effect: %d", b.CreateEffects())
	}

	// Same deterministic name with a different slot is an identity collision.
	conflict := req
	conflict.Identity.SlotID = "apex-wl-3"
	if _, err := b.EnsureUnit(ctx, conflict); err == nil {
		t.Fatal("identity collision accepted")
	}

	faults.Add(FaultRule{Operation: OpStartUnit, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if _, err := b.StartUnit(ctx, req); !errors.Is(err, ErrLostReply) {
		t.Fatalf("start lost reply = %v", err)
	}
	if b.StartEffects() != 1 {
		t.Fatalf("start effects = %d", b.StartEffects())
	}
	obs, err = b.ObserveUnit(ctx, u)
	if err != nil || !obs.Active || obs.LiveProcessCount != 1 {
		t.Fatalf("observed active state = %+v, %v", obs, err)
	}
	// A blind retry of start is rejected and does not duplicate the effect.
	if _, err := b.StartUnit(ctx, req); err == nil {
		t.Fatal("duplicate start accepted")
	}
	if b.StartEffects() != 1 {
		t.Fatalf("duplicate start increased effects: %d", b.StartEffects())
	}

	stopReq := StopRequest{AttemptID: req.AttemptID, Identity: u, InvocationID: obs.InvocationID, Reason: strict.StopReasonTimeout}
	faults.Add(FaultRule{Operation: OpStopUnit, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if _, err := b.StopUnit(ctx, stopReq); !errors.Is(err, ErrLostReply) {
		t.Fatalf("stop lost reply = %v", err)
	}
	if b.StopEffects() != 1 {
		t.Fatalf("stop effects = %d", b.StopEffects())
	}
	obs, err = b.ObserveUnit(ctx, u)
	if err != nil || obs.Active || !obs.Stopped || obs.LiveProcessCount != 0 {
		t.Fatalf("observed stopped state = %+v, %v", obs, err)
	}
	// Repeating stop is idempotent and creates no second stop effect.
	if _, err := b.StopUnit(ctx, stopReq); err != nil {
		t.Fatalf("idempotent stop reconcile failed: %v", err)
	}
	if b.StopEffects() != 1 {
		t.Fatalf("stop reconcile duplicated effect: %d", b.StopEffects())
	}
	badStop := stopReq
	badStop.InvocationID = strings.Repeat("f", 32)
	if _, err := b.StopUnit(ctx, badStop); err == nil {
		t.Fatal("stop with wrong invocation accepted")
	}
}

func TestFakeBrokerErrorsAndContext(t *testing.T) {
	ctx := context.Background()
	u := fixtureUnit()
	req := DispatchRequest{AttemptID: "attempt-fake-0001", Identity: u}
	b := NewFakeBroker(nil)
	if _, err := b.StartUnit(ctx, req); err == nil {
		t.Fatal("start before create accepted")
	}
	if _, err := b.ObserveUnit(ctx, u); err == nil {
		t.Fatal("observe missing unit accepted")
	}
	bad := req
	bad.Identity.Phase = "bad"
	if _, err := b.EnsureUnit(ctx, bad); err == nil {
		t.Fatal("invalid identity accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := b.EnsureUnit(canceled, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context = %v", err)
	}
	if b.CreateEffects() != 0 {
		t.Fatal("failed calls caused side effect")
	}
}

func TestFakeSupervisorValidationAndFaults(t *testing.T) {
	ctx := context.Background()
	u := fixtureUnit()
	exp := fakeExpectation(t, u)
	q := fakeQuiescence(t, u)
	faults := NewFaultInjector()
	s := NewFakeSupervisor(faults)
	faults.Add(FaultRule{Operation: OpVerifyQuiescence, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if err := s.VerifyQuiescence(ctx, &q, exp); !errors.Is(err, ErrLostReply) {
		t.Fatalf("quiescence lost reply = %v", err)
	}
	if !s.QuiescenceRecorded(exp.AttemptID) {
		t.Fatal("quiescence not recorded after side effect")
	}
	if err := s.VerifyQuiescence(ctx, &q, exp); err != nil {
		t.Fatalf("quiescence retry rejected: %v", err)
	}
	bad := q
	tr := true
	bad.CgroupEventsPopulated = &tr
	if err := s.VerifyQuiescence(ctx, &bad, exp); err == nil {
		t.Fatal("populated cgroup quiescence accepted")
	}
	bad = q
	bad.WriteAuthorityRevoked = false
	if err := s.VerifyQuiescence(ctx, &bad, exp); err == nil {
		t.Fatal("unrevoked write authority accepted")
	}

	faults.Add(FaultRule{Operation: OpRecordCleanup, Kind: FaultLostReplyAfterEffect, Limit: 1})
	proof := strict.CleanupProof{
		SchemaVersion: "1", AttemptID: exp.AttemptID, SlotID: u.SlotID,
		UnitName: q.UnitName, BootID: u.BootID, FencingGeneration: u.FencingGeneration,
		Passed: true, ResidueRemoved: true, SlotReset: true,
		EvidenceSource: "fake-cleanup", ObservedAt: "2026-12-24T10:05:00Z",
	}
	cexp := strict.CleanupExpectation{AttemptID: exp.AttemptID, Unit: u}
	if err := s.RecordCleanup(ctx, &proof, cexp); !errors.Is(err, ErrLostReply) {
		t.Fatalf("cleanup lost reply = %v", err)
	}
	ok, passed := s.CleanupRecorded(exp.AttemptID)
	if !ok || !passed {
		t.Fatalf("cleanup record missing after side effect: %v %v", ok, passed)
	}
	if err := s.RecordCleanup(ctx, &proof, cexp); err != nil {
		t.Fatalf("cleanup retry rejected: %v", err)
	}
	badProof := proof
	badProof.ResidueRemoved = false
	if err := s.RecordCleanup(ctx, &badProof, cexp); err == nil {
		t.Fatal("invalid passing cleanup accepted")
	}
}

func collectFixture(t *testing.T) (CollectRequest, strict.SnapshotExpectation) {
	t.Helper()
	u := fixtureUnit()
	sexp, err := strict.NewSnapshotExpectation("attempt-fake-0001", u, "00112233445566778899aabbccddeeff", "fake-approved-owner")
	if err != nil {
		t.Fatal(err)
	}
	q := fakeQuiescence(t, u)
	return CollectRequest{
		Expected: sexp, Quiescence: q,
		Files: map[string][]byte{"out/a.txt": []byte("hello"), "b.bin": {0xff, 0x00}},
	}, sexp
}

func TestFakeCollectorVerifyAndFaults(t *testing.T) {
	ctx := context.Background()
	req, sexp := collectFixture(t)
	faults := NewFaultInjector()
	c := NewFakeCollector(faults)
	faults.Add(FaultRule{Operation: OpCollectSnapshot, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if _, err := c.Collect(ctx, req); !errors.Is(err, ErrLostReply) {
		t.Fatalf("collect lost reply = %v", err)
	}
	staged, ok := c.StagedSnapshot(sexp.Quiescence.AttemptID)
	if !ok {
		t.Fatal("staged snapshot missing after lost reply")
	}
	report, err := c.Verify(ctx, staged)
	if err != nil {
		t.Fatal(err)
	}
	if !report.ContentIntegrityValid || report.FilesVerified != 2 {
		t.Fatalf("verify report = %+v", report)
	}
	if report.Authenticity != strict.AuthenticityNotEstablished {
		t.Fatalf("authenticity = %q", report.Authenticity)
	}

	tampered := cloneStaged(staged)
	tampered.Contents["out/a.txt"] = []byte("tampered")
	report, err = c.Verify(ctx, tampered)
	if err != nil {
		t.Fatal(err)
	}
	if report.ContentIntegrityValid {
		t.Fatal("tampered staged content accepted")
	}

	badManifest := cloneStaged(staged)
	badManifest.Manifest.Files[0].SHA256 = strings.Repeat("0", 64)
	report, err = c.Verify(ctx, badManifest)
	if err != nil {
		t.Fatal(err)
	}
	if report.ContentIntegrityValid {
		t.Fatal("tampered manifest accepted")
	}

	badReq := req
	badReq.Quiescence.LiveProcessCount = 1
	if _, err := c.Collect(ctx, badReq); err == nil {
		t.Fatal("collection with live process accepted")
	}
	badReq = req
	badReq.Files["../escape"] = []byte("x")
	if _, err := c.Collect(ctx, badReq); err == nil {
		t.Fatal("collection with traversal path accepted")
	}

	faults.Add(FaultRule{Operation: OpVerifySnapshot, Kind: FaultErrorBefore, Err: errors.New("verify fault"), Limit: 1})
	if _, err := c.Verify(ctx, staged); err == nil {
		t.Fatal("verify fault not returned")
	}
	if _, err := c.Verify(ctx, cloneStaged(staged)); err != nil {
		t.Fatalf("verify after fault failed: %v", err)
	}
	if _, ok := c.StagedSnapshot("missing"); ok {
		t.Fatal("unexpected staged snapshot for missing attempt")
	}
}

func TestFakeEvidenceStorePublicationAndReconciliation(t *testing.T) {
	ctx := context.Background()
	req, sexp := collectFixture(t)
	collector := NewFakeCollector(nil)
	staged, err := collector.Collect(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	faults := NewFaultInjector()
	store := NewFakeEvidenceStore(faults)
	faults.Add(FaultRule{Operation: OpPublishSnapshot, Kind: FaultLostReplyAfterEffect, Limit: 1})
	if _, err := store.Publish(ctx, staged, sexp); !errors.Is(err, ErrLostReply) {
		t.Fatalf("publish lost reply = %v", err)
	}
	if store.PublishEffects() != 1 {
		t.Fatalf("publish effects = %d", store.PublishEffects())
	}
	pub, ok, err := store.Lookup(ctx, sexp.Quiescence.AttemptID)
	if err != nil || !ok || pub.RootHash != staged.Manifest.RootHash {
		t.Fatalf("lookup = %+v %v %v", pub, ok, err)
	}
	// Retrying the same publication reconciles to the existing record.
	again, err := store.Publish(ctx, staged, sexp)
	if err != nil || again.ManifestDigest != pub.ManifestDigest {
		t.Fatalf("publish reconcile = %+v %v", again, err)
	}
	if store.PublishEffects() != 1 {
		t.Fatalf("publish reconcile duplicated effect: %d", store.PublishEffects())
	}
	// Conflicting content for the same attempt is refused.
	conflict := collectStagedConflict(t, staged)
	if _, err := store.Publish(ctx, conflict, sexp); err == nil {
		t.Fatal("conflicting publication accepted")
	}
	// Invalid content is refused.
	bad := cloneStaged(staged)
	bad.Contents["out/a.txt"] = []byte("x")
	if _, err := store.Publish(ctx, bad, sexp); err == nil {
		t.Fatal("publication with invalid content accepted")
	}
	if _, ok, err := store.Lookup(ctx, "none"); err != nil || ok {
		t.Fatalf("missing lookup = %v %v", ok, err)
	}
}

func collectStagedConflict(t *testing.T, original StagedSnapshot) StagedSnapshot {
	t.Helper()
	c := cloneStaged(original)
	c.Contents["out/a.txt"] = []byte("different")
	// Recompute file hashes and root hash so only publication conflict remains.
	files := make([]strict.SnapshotFile, 0, len(c.Manifest.Files))
	for _, f := range c.Manifest.Files {
		data := c.Contents[f.Path]
		sum := sha256Hex(data)
		files = append(files, strict.SnapshotFile{Path: f.Path, SizeBytes: int64(len(data)), SHA256: sum})
	}
	root, err := strict.ComputeSnapshotRootHash(files)
	if err != nil {
		t.Fatal(err)
	}
	c.Manifest.Files = files
	c.Manifest.RootHash = root
	return c
}

func TestFakeBrokerStopConflictAndStatelessRestart(t *testing.T) {
	ctx := context.Background()
	u := fixtureUnit()
	req := DispatchRequest{AttemptID: "attempt-fake-0001", Identity: u}
	b := NewFakeBroker(nil)
	if _, err := b.EnsureUnit(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := b.StartUnit(ctx, req); err != nil {
		t.Fatal(err)
	}
	obs, err := b.ObserveUnit(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	stopReq := StopRequest{AttemptID: req.AttemptID, Identity: u, InvocationID: obs.InvocationID, Reason: strict.StopReasonManual}
	if _, err := b.StopUnit(ctx, stopReq); err != nil {
		t.Fatal(err)
	}
	otherReason := stopReq
	otherReason.Reason = strict.StopReasonTimeout
	if _, err := b.StopUnit(ctx, otherReason); err == nil {
		t.Fatal("conflicting stop reason on stopped unit accepted")
	}
	if b.StopEffects() != 1 {
		t.Fatalf("stop conflict changed effects: %d", b.StopEffects())
	}
	badReason := stopReq
	badReason.Reason = strict.StopReasonNone
	if _, err := b.StopUnit(ctx, badReason); err == nil {
		t.Fatal("stop without actionable reason accepted")
	}
	badInvocation := stopReq
	badInvocation.InvocationID = "short"
	if _, err := b.StopUnit(ctx, badInvocation); err == nil {
		t.Fatal("stop with invalid invocation accepted")
	}

	// The fake is explicitly in-memory only: a fresh instance has no durable
	// state and must not pretend a unit exists after a simulated restart.
	restarted := NewFakeBroker(nil)
	if _, err := restarted.ObserveUnit(ctx, u); err == nil {
		t.Fatal("fresh fake broker claimed unit observation after restart")
	}
	if _, err := restarted.StartUnit(ctx, req); err == nil {
		t.Fatal("fresh fake broker started a unit without durable creation")
	}
}

func TestFakeSupervisorPhaseBindingAndConflicts(t *testing.T) {
	ctx := context.Background()
	u := fixtureUnit()
	exp := fakeExpectation(t, u)
	q := fakeQuiescence(t, u)
	s := NewFakeSupervisor(nil)
	if err := s.VerifyQuiescence(ctx, &q, exp); err != nil {
		t.Fatal(err)
	}
	if !s.QuiescenceRecordedForPhase(exp.AttemptID, strict.PhaseWorkload) {
		t.Fatal("workload phase quiescence not recorded")
	}
	eu := u
	eu.Phase = strict.PhaseEvaluator
	eexp, err := strict.NewQuiescenceExpectation("attempt-fake-0001", eu, "00112233445566778899aabbccddeeff", "fake-approved-owner")
	if err != nil {
		t.Fatal(err)
	}
	eq := fakeQuiescence(t, eu)
	eq.CgroupEventsPopulated = new(bool)
	if err := s.VerifyQuiescence(ctx, &eq, eexp); err != nil {
		t.Fatal(err)
	}
	if !s.QuiescenceRecordedForPhase(exp.AttemptID, strict.PhaseEvaluator) {
		t.Fatal("evaluator phase quiescence not recorded")
	}

	exp2, err := strict.NewQuiescenceExpectation("attempt-fake-0001", u, "ff112233445566778899aabbccddeeff", "other-approved-owner")
	if err != nil {
		t.Fatal(err)
	}
	q2 := fakeQuiescence(t, u)
	q2.InvocationID = exp2.InvocationID
	q2.WriteRevocationOwner = exp2.ApprovedWriteRevocationOwner
	if err := s.VerifyQuiescence(ctx, &q2, exp2); err == nil {
		t.Fatal("conflicting quiescence expectation for same attempt/phase accepted")
	}

	proof := strict.CleanupProof{
		SchemaVersion: "1", AttemptID: exp.AttemptID, SlotID: u.SlotID,
		UnitName: q.UnitName, BootID: u.BootID, FencingGeneration: u.FencingGeneration,
		Passed: true, ResidueRemoved: true, SlotReset: true,
		EvidenceSource: "fake-cleanup", ObservedAt: "2026-12-24T10:05:00Z",
	}
	cexp := strict.CleanupExpectation{AttemptID: exp.AttemptID, Unit: u}
	if err := s.RecordCleanup(ctx, &proof, cexp); err != nil {
		t.Fatal(err)
	}
	u2 := u
	u2.SlotID = "apex-wl-3"
	proof2 := proof
	proof2.SlotID = u2.SlotID
	cexp2 := strict.CleanupExpectation{AttemptID: exp.AttemptID, Unit: u2}
	if err := s.RecordCleanup(ctx, &proof2, cexp2); err == nil {
		t.Fatal("conflicting cleanup expectation accepted")
	}
	failedProof := proof
	failedProof.Passed = false
	failedProof.ResidueRemoved = false
	failedProof.SlotReset = false
	failedProof.Reason = "residue remained"
	if err := s.RecordCleanup(ctx, &failedProof, cexp); err == nil {
		t.Fatal("conflicting cleanup proof for same attempt/expectation accepted")
	}
	if ok, passed := s.CleanupRecorded(exp.AttemptID); !ok || !passed {
		t.Fatalf("cleanup conflict altered recorded result: %v %v", ok, passed)
	}
}

func TestFakeCollectorStoredImmutabilityAndSelfConsistentTampering(t *testing.T) {
	ctx := context.Background()
	req, sexp := collectFixture(t)
	c := NewFakeCollector(nil)
	staged, err := c.Collect(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if c.CollectEffects() != 1 {
		t.Fatalf("collect effects = %d", c.CollectEffects())
	}
	// Mutate every returned alias; the collector's stored copy must be unchanged.
	*staged.Manifest.Quiescence.CgroupEventsPopulated = true
	staged.Manifest.Files[0].Path = "mutated"
	staged.Contents["out/a.txt"][0] = 'X'
	tamperedReport, err := c.Verify(ctx, staged)
	if err != nil {
		t.Fatalf("tampered staging returned error instead of report: %v", err)
	}
	if tamperedReport.ContentIntegrityValid {
		t.Fatal("tampered staging reported valid content integrity")
	}

	clean, ok := c.StagedSnapshot(sexp.Quiescence.AttemptID)
	if !ok {
		t.Fatal("stored staging missing")
	}
	if clean.Manifest.Quiescence.CgroupEventsPopulated == nil || *clean.Manifest.Quiescence.CgroupEventsPopulated {
		t.Fatal("stored quiescence pointer was aliased and mutated")
	}
	if clean.Manifest.Files[0].Path == "mutated" || clean.Contents["out/a.txt"][0] == 'X' {
		t.Fatal("stored files or contents were aliased and mutated")
	}
	report, err := c.Verify(ctx, clean)
	if err != nil {
		t.Fatal(err)
	}
	if !report.ContentIntegrityValid {
		t.Fatalf("clean freshly retrieved staging failed verification: %+v", report)
	}

	// Idempotent replay of the exact same request returns a fresh clone and no
	// new collection effect.
	again, err := c.Collect(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if c.CollectEffects() != 1 {
		t.Fatalf("reconcile duplicated collection effect: %d", c.CollectEffects())
	}
	*again.Manifest.Quiescence.CgroupEventsPopulated = true
	if stored, _ := c.StagedSnapshot(sexp.Quiescence.AttemptID); *stored.Manifest.Quiescence.CgroupEventsPopulated {
		t.Fatal("reconciled clone aliases stored staging")
	}

	// A self-consistent replacement with recomputed hashes must still fail
	// because it differs from the collector-preserved staging.
	selfConsistent := collectStagedConflict(t, clean)
	report, err = c.Verify(ctx, selfConsistent)
	if err != nil {
		t.Fatalf("verify self-consistent replacement returned error: %v", err)
	}
	if report.ContentIntegrityValid {
		t.Fatal("self-consistent replacement staging accepted")
	}

	// A conflicting second collection for the same attempt is rejected.
	conflict := req
	conflict.Files = map[string][]byte{"out/a.txt": []byte("different"), "b.bin": {0xff, 0x00}}
	if _, err := c.Collect(ctx, conflict); err == nil {
		t.Fatal("conflicting collection accepted")
	}
	if c.CollectEffects() != 1 {
		t.Fatalf("conflicting collection increased effects: %d", c.CollectEffects())
	}
}

func TestFakeEvidenceStoreImmutabilityAndConflictBinding(t *testing.T) {
	ctx := context.Background()
	req, sexp := collectFixture(t)
	collector := NewFakeCollector(nil)
	staged, err := collector.Collect(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	store := NewFakeEvidenceStore(nil)
	pub, err := store.Publish(ctx, staged, sexp)
	if err != nil {
		t.Fatal(err)
	}
	*pub.Manifest.Quiescence.CgroupEventsPopulated = true
	pub.Manifest.Files[0].Path = "mutated"
	lookup, ok, err := store.Lookup(ctx, sexp.Quiescence.AttemptID)
	if err != nil || !ok {
		t.Fatalf("lookup failed: %v %v", ok, err)
	}
	if lookup.Manifest.Quiescence.CgroupEventsPopulated == nil || *lookup.Manifest.Quiescence.CgroupEventsPopulated {
		t.Fatal("published quiescence pointer was aliased")
	}
	if lookup.Manifest.Files[0].Path == "mutated" {
		t.Fatal("published file slice was aliased")
	}
	lookup.Manifest.Files[0].Path = "second-mutation"
	lookup2, _, _ := store.Lookup(ctx, sexp.Quiescence.AttemptID)
	if lookup2.Manifest.Files[0].Path == "second-mutation" {
		t.Fatal("Lookup returned aliased manifest")
	}
	if store.PublishEffects() != 1 {
		t.Fatalf("publish effects = %d", store.PublishEffects())
	}

	// A fresh store models a non-persistent fake process; it must not claim data.
	fresh := NewFakeEvidenceStore(nil)
	if _, ok, err := fresh.Lookup(ctx, sexp.Quiescence.AttemptID); err != nil || ok {
		t.Fatalf("fresh fake evidence store retained state: %v %v", ok, err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
