package postgres

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

func sampleTakeoverRequest() TakeoverRequest {
	return TakeoverRequest{
		OperationID:                "op-1",
		PreviousOwner:              "recovery-1",
		PreviousRecoveryGeneration: 1,
		PreviousFencingGeneration:  7,
		NewOwner:                   "recovery-2",
	}
}

func TestNormalizeTakeoverRequestDerivesDeterministicMetadata(t *testing.T) {
	req := sampleTakeoverRequest()
	norm, err := normalizeTakeoverRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(norm.payloadDigest) != 64 || !isLowerHexDigest(norm.payloadDigest) {
		t.Fatalf("payload digest = %q", norm.payloadDigest)
	}
	if norm.commandKey == "" || norm.transactionID == "" {
		t.Fatalf("derived metadata missing: %+v", norm)
	}
	if norm.commandKey != req.OperationID+":"+norm.payloadDigest {
		t.Fatalf("unexpected default command key %q", norm.commandKey)
	}
	if norm.transactionID != t9CommandScope+":"+norm.commandKey {
		t.Fatalf("unexpected default transaction ID %q", norm.transactionID)
	}
	again, err := normalizeTakeoverRequest(req)
	if err != nil || again != norm {
		t.Fatalf("normalization not deterministic: %+v err=%v", again, err)
	}

	changes := []struct {
		name string
		fn   func(*TakeoverRequest)
	}{
		{"operation", func(r *TakeoverRequest) { r.OperationID = "op-2" }},
		{"previous owner", func(r *TakeoverRequest) { r.PreviousOwner = "recovery-other" }},
		{"previous recovery generation", func(r *TakeoverRequest) { r.PreviousRecoveryGeneration++ }},
		{"previous fencing generation", func(r *TakeoverRequest) { r.PreviousFencingGeneration++ }},
		{"new owner", func(r *TakeoverRequest) { r.NewOwner = "recovery-3" }},
		{"expected head sequence", func(r *TakeoverRequest) { r.ExpectedHeadSequence++ }},
		{"expected head digest", func(r *TakeoverRequest) { r.ExpectedHeadDigest = strings.Repeat("a", 64) }},
	}
	for _, change := range changes {
		changed := req
		change.fn(&changed)
		other, err := normalizeTakeoverRequest(changed)
		if err != nil {
			t.Fatalf("%s: %v", change.name, err)
		}
		if other.payloadDigest == norm.payloadDigest {
			t.Fatalf("%s did not change payload digest", change.name)
		}
	}

	explicit := req
	explicit.CommandKey = "custom-key"
	explicit.TransactionID = "custom-tx"
	explicitNorm, err := normalizeTakeoverRequest(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if explicitNorm.payloadDigest != norm.payloadDigest || explicitNorm.commandKey != "custom-key" || explicitNorm.transactionID != "custom-tx" {
		t.Fatalf("explicit metadata changed payload or was not retained: %+v", explicitNorm)
	}
}

func TestNormalizeTakeoverRequestRejectsMalformedMetadata(t *testing.T) {
	req := sampleTakeoverRequest()
	req.ExpectedHeadDigest = "not-a-digest"
	if _, err := normalizeTakeoverRequest(req); !errors.Is(err, ErrStaleHead) {
		t.Fatalf("malformed head digest err=%v", err)
	}
	req = sampleTakeoverRequest()
	req.CommandKey = "   "
	if _, err := normalizeTakeoverRequest(req); err == nil {
		t.Fatal("whitespace command key accepted")
	}
	req = sampleTakeoverRequest()
	req.TransactionID = "\t"
	if _, err := normalizeTakeoverRequest(req); err == nil {
		t.Fatal("whitespace transaction ID accepted")
	}
}

func TestBuildTakeoverRecordMatchesSourceProtocol(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID:         "attempt-1",
		OperationID:       "op-1",
		ExternalEffectID:  "effect-1",
		IdempotencyKey:    "idem-1",
		EffectFingerprint: "fingerprint-1",
		IntentDigest:      "intent-1",
		ProtocolEpoch:     7,
		FencingGeneration: 7,
	}
	lease := protocol.Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1}
	_, intent, err := buildCreationRecords(identity, lease, 1, "")
	if err != nil {
		t.Fatal(err)
	}

	source := protocol.NewInMemoryJournal()
	if _, err := source.CreateOperationWithIntent(protocol.CreationRequest{Identity: identity, Lease: lease}); err != nil {
		t.Fatal(err)
	}
	leaseAfter, err := source.Takeover("op-1", "recovery-1", 1, 7, "recovery-2")
	if err != nil {
		t.Fatal(err)
	}
	history, err := source.History("op-1")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := source.CloneSnapshot()
	if len(history) != 3 || len(snapshot.Takeovers) != 1 {
		t.Fatalf("unexpected source history/takeovers: %d/%d", len(history), len(snapshot.Takeovers))
	}

	auth := operationAuthority{
		Identity:          intent.Identity,
		Lease:             lease,
		FencingGeneration: intent.FencingGeneration,
		CounterGeneration: intent.CounterGeneration,
		LatestSequence:    intent.JournalSequence,
		LatestDigest:      intent.RecordDigest,
		LatestState:       string(intent.State),
		ProjectionVersion: 1,
		ProjectionCurrent: true,
		Terminal:          false,
		BudgetMaximum:     t1ReconciliationBudgetMaximum,
		BudgetCurrent:     0,
	}
	norm, err := normalizeTakeoverRequest(sampleTakeoverRequest())
	if err != nil {
		t.Fatal(err)
	}
	record, event, err := buildTakeoverRecord(auth, intent, norm, 3)
	if err != nil {
		t.Fatal(err)
	}
	if record != history[2] {
		t.Fatalf("takeover record mismatch:\n got=%+v\nwant=%+v", record, history[2])
	}
	if event != snapshot.Takeovers[0] {
		t.Fatalf("takeover event mismatch:\n got=%+v\nwant=%+v", event, snapshot.Takeovers[0])
	}
	if record.RecordDigest != record.Digest() || event.NewOwner != leaseAfter.RecoveryOwner || event.NewRecoveryGeneration != leaseAfter.RecoveryGeneration {
		t.Fatalf("takeover binding mismatch: record=%+v event=%+v lease=%+v", record, event, leaseAfter)
	}
	if !takeoverRecordMatchesRequest(record, norm) {
		t.Fatal("built record does not match request")
	}

	expected := canonicalAuthorityState{
		Identity:          intent.Identity,
		Lease:             lease,
		State:             intent.State,
		FencingGeneration: intent.FencingGeneration,
		CounterGeneration: intent.CounterGeneration,
	}
	next, err := validateCanonicalTakeoverTransition(intent, record, expected)
	if err != nil {
		t.Fatalf("valid takeover rejected by verifier: %v", err)
	}
	if next.Identity != record.Identity || next.Lease != leaseAfter || next.FencingGeneration != record.FencingGeneration || next.State != intent.State {
		t.Fatalf("replayed takeover authority mismatch: %+v", next)
	}
}

func TestTakeoverRequestAndBuildRejectInvalidBoundaries(t *testing.T) {
	auth := operationAuthority{
		Identity: protocol.OperationIdentity{
			AttemptID: "attempt-1", OperationID: "op-1", ExternalEffectID: "effect-1",
			IdempotencyKey: "idem-1", EffectFingerprint: "fingerprint-1", IntentDigest: "intent-1",
			ProtocolEpoch: 1, FencingGeneration: 7,
		},
		Lease:             protocol.Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1},
		FencingGeneration: 7,
	}
	latest := protocol.Record{
		Identity:           auth.Identity,
		TransitionType:     protocol.TransitionIntentDurable,
		PriorState:         protocol.StatePrepared,
		State:              protocol.StateIntentDurable,
		ExecutionAttempt:   1,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  7,
		EvidenceDigest:     auth.Identity.Digest(),
		EvidenceAssurance:  protocol.AssuranceModelOnly,
		JournalSequence:    2,
	}
	latest.RecordDigest = latest.Digest()
	norm, err := normalizeTakeoverRequest(TakeoverRequest{
		OperationID:                "op-1",
		PreviousOwner:              "recovery-1",
		PreviousRecoveryGeneration: 1,
		PreviousFencingGeneration:  7,
		NewOwner:                   "recovery-2",
		ExpectedHeadSequence:       2,
		ExpectedHeadDigest:         latest.RecordDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, event, err := buildTakeoverRecord(auth, latest, norm, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !takeoverRecordMatchesRequest(rec, norm) {
		t.Fatal("expected-head request did not match built record")
	}

	overRecovery := auth
	overRecovery.Lease.RecoveryGeneration = math.MaxUint64
	if _, _, err := buildTakeoverRecord(overRecovery, latest, norm, 3); !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("recovery overflow err=%v", err)
	}
	overFencing := auth
	overFencing.FencingGeneration = math.MaxUint64
	if _, _, err := buildTakeoverRecord(overFencing, latest, norm, 3); !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("fencing overflow err=%v", err)
	}
	if _, _, err := buildTakeoverRecord(auth, latest, norm, 0); !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("zero sequence err=%v", err)
	}

	sameOwnerNorm, _ := normalizeTakeoverRequest(TakeoverRequest{
		OperationID: "op-1", PreviousOwner: "recovery-1", PreviousRecoveryGeneration: 1,
		PreviousFencingGeneration: 7, NewOwner: "recovery-1",
	})
	if _, _, err := buildTakeoverRecord(auth, latest, sameOwnerNorm, 3); !errors.Is(err, protocol.ErrLeaseConflict) {
		t.Fatalf("same owner err=%v", err)
	}

	expected := canonicalAuthorityState{
		Identity: auth.Identity, Lease: auth.Lease, State: latest.State,
		FencingGeneration: 7, CounterGeneration: 0,
	}
	badEvent := event
	badEvent.PreviousOwner = "recovery-forged"
	bad := rec
	bad.PreviousOwner = "recovery-forged"
	if _, err := validateCanonicalTakeoverTransition(latest, bad, expected); err == nil {
		t.Fatal("mutated takeover record passed history verification")
	}
}
