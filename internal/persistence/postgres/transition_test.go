package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

func sampleTransitionRecord(identity protocol.OperationIdentity, owner string, recoveryGeneration uint64, state protocol.State, evidence string) protocol.Record {
	return protocol.Record{
		Identity:           identity,
		State:              state,
		ExecutionAttempt:   1,
		RecoveryOwner:      owner,
		RecoveryGeneration: recoveryGeneration,
		FencingGeneration:  identity.FencingGeneration,
		EvidenceDigest:     evidence,
	}
}

func sampleTransitionRequest() AppendTransitionRequest {
	identity := protocol.OperationIdentity{
		AttemptID:         "attempt-1",
		OperationID:       "op-1",
		ExternalEffectID:  "effect-1",
		IdempotencyKey:    "idem-1",
		EffectFingerprint: "fingerprint-1",
		IntentDigest:      "intent-1",
		ProtocolEpoch:     1,
		FencingGeneration: 7,
	}
	return AppendTransitionRequest{
		Record: sampleTransitionRecord(identity, "owner-1", 1, protocol.StateReconciliationRequired, "reconciliation:test"),
	}
}

func TestNormalizeTransitionRequestDerivesJournalFields(t *testing.T) {
	req := sampleTransitionRequest()
	req.Record.FencingGeneration = 0
	req.Record.EvidenceAssurance = ""
	norm, err := normalizeTransitionRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	rec := norm.req.Record
	if rec.TransitionType != protocol.TransitionReconciliationRequired {
		t.Fatalf("transition type = %q", rec.TransitionType)
	}
	if rec.EvidenceAssurance != protocol.AssuranceModelOnly {
		t.Fatalf("assurance = %q", rec.EvidenceAssurance)
	}
	if rec.FencingGeneration != req.Record.Identity.FencingGeneration {
		t.Fatalf("fencing = %d", rec.FencingGeneration)
	}
	if rec.JournalSequence != 0 || rec.PreviousDigest != "" || rec.RecordDigest != "" {
		t.Fatalf("unsigned request carries journal fields: %+v", rec)
	}
	if norm.commandKey == "" || norm.transactionID == "" || len(norm.payloadDigest) != 64 {
		t.Fatalf("derived command metadata missing: %+v", norm)
	}
	again, err := normalizeTransitionRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if again.payloadDigest != norm.payloadDigest || again.commandKey != norm.commandKey {
		t.Fatal("deterministic request digest/key mismatch")
	}
	changed := sampleTransitionRequest()
	changed.Record.EvidenceDigest = "reconciliation:other"
	other, err := normalizeTransitionRequest(changed)
	if err != nil {
		t.Fatal(err)
	}
	if other.payloadDigest == norm.payloadDigest {
		t.Fatal("different payload produced same request digest")
	}
}

func TestNormalizeTransitionRequestRejectsSensitiveAndMalformed(t *testing.T) {
	sensitiveStates := []protocol.State{
		protocol.StatePrepared,
		protocol.StateIntentDurable,
		protocol.StateTPMAdvancementRequested,
		protocol.StateTPMAdvancementConfirmed,
		protocol.StateEffectAuthorized,
		protocol.StateEffectStarted,
		protocol.StateEffectObserved,
		protocol.StateCompletionDurable,
		protocol.StateAbsenceProven,
	}
	for _, state := range sensitiveStates {
		req := sampleTransitionRequest()
		req.Record.State = state
		req.Record.TransitionType = ""
		_, err := normalizeTransitionRequest(req)
		if state == protocol.StatePrepared || state == protocol.StateIntentDurable {
			if err == nil {
				t.Fatalf("state %q accepted", state)
			}
			continue
		}
		if !errors.Is(err, ErrSensitiveTransition) {
			t.Fatalf("state %q err=%v, want ErrSensitiveTransition", state, err)
		}
	}

	signed := sampleTransitionRequest()
	signed.Record.JournalSequence = 5
	_, err := normalizeTransitionRequest(signed)
	if !errors.Is(err, protocol.ErrPreviousDigestMismatch) {
		t.Fatalf("unsigned sequence err=%v", err)
	}

	signed = sampleTransitionRequest()
	signed.Record.RecordDigest = strings.Repeat("a", 64)
	_, err = normalizeTransitionRequest(signed)
	if !errors.Is(err, protocol.ErrPreviousDigestMismatch) {
		t.Fatalf("incomplete signed link err=%v", err)
	}

	head := sampleTransitionRequest()
	head.ExpectedHeadDigest = "not-a-digest"
	if _, err := normalizeTransitionRequest(head); !errors.Is(err, ErrStaleHead) {
		t.Fatalf("malformed expected head err=%v", err)
	}

	side := sampleTransitionRequest()
	side.Record.ExecutionAuthorizationID = "auth-1"
	if _, err := normalizeTransitionRequest(side); !errors.Is(err, ErrSensitiveTransition) {
		t.Fatalf("side authorization err=%v", err)
	}

	evidence := sampleTransitionRequest()
	evidence.Record.EvidenceID = "evidence-1"
	if _, err := normalizeTransitionRequest(evidence); !errors.Is(err, protocol.ErrInvalidTransition) {
		t.Fatalf("structured evidence err=%v", err)
	}

	quarantine := sampleTransitionRequest()
	quarantine.Record.State = protocol.StateQuarantined
	quarantine.Record.EvidenceDigest = "quarantine:test"
	norm, err := normalizeTransitionRequest(quarantine)
	if err != nil {
		t.Fatal(err)
	}
	if norm.req.Record.TransitionType != protocol.TransitionQuarantined {
		t.Fatalf("quarantine type = %q", norm.req.Record.TransitionType)
	}
}

func TestValidateOrdinaryPrestate(t *testing.T) {
	for _, state := range []protocol.State{protocol.StateIntentDurable, protocol.StateReconciliationRequired} {
		if err := validateOrdinaryPrestate(state); err != nil {
			t.Fatalf("prestate %q: %v", state, err)
		}
	}
	for _, state := range []protocol.State{
		protocol.StatePrepared,
		protocol.StateTPMAdvancementRequested,
		protocol.StateEffectAuthorized,
		protocol.StateEffectStarted,
		protocol.StateCompletionDurable,
		protocol.StateQuarantined,
	} {
		if err := validateOrdinaryPrestate(state); !errors.Is(err, protocol.ErrInvalidTransition) {
			t.Fatalf("prestate %q err=%v", state, err)
		}
	}
}

func TestBuildNextCanonicalTransitionDerivesChain(t *testing.T) {
	identity := sampleTransitionRequest().Record.Identity
	latest := protocol.Record{
		Identity:           identity,
		TransitionType:     protocol.TransitionIntentDurable,
		PriorState:         protocol.StatePrepared,
		State:              protocol.StateIntentDurable,
		ExecutionAttempt:   1,
		RecoveryOwner:      "owner-1",
		RecoveryGeneration: 1,
		FencingGeneration:  7,
		EvidenceDigest:     identity.Digest(),
		EvidenceAssurance:  protocol.AssuranceModelOnly,
		JournalSequence:    12,
		PreviousDigest:     strings.Repeat("b", 64),
	}
	latest.RecordDigest = latest.Digest()
	proposal := sampleTransitionRecord(identity, "owner-1", 1, protocol.StateReconciliationRequired, "reconciliation:test")
	proposal.TransitionType = protocol.TransitionReconciliationRequired
	next := buildNextCanonicalTransition(proposal, latest, 13)
	if next.JournalSequence != 13 || next.PriorState != protocol.StateIntentDurable || next.PreviousDigest != latest.RecordDigest {
		t.Fatalf("derived link mismatch: %+v", next)
	}
	if next.RecordDigest != next.Digest() {
		t.Fatal("derived digest mismatch")
	}
	if proposal.JournalSequence != 0 || proposal.RecordDigest != "" {
		t.Fatal("proposal was mutated")
	}
}
