package postgres

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

func sampleExecutionAdmissionRequest() ExecutionAdmissionRequest {
	identity := protocol.OperationIdentity{
		AttemptID:         "attempt-t4",
		OperationID:       "operation-t4",
		ExternalEffectID:  "effect-t4",
		IdempotencyKey:    "intent-idempotency-t4",
		EffectFingerprint: "fingerprint-t4",
		IntentDigest:      "intent-digest-t4",
		ProtocolEpoch:     7,
		FencingGeneration: 3,
	}
	return ExecutionAdmissionRequest{
		Identity: identity, Owner: "owner-t4", RecoveryGeneration: 2,
		FencingGeneration: 3, ExpectedHeadSequence: 4,
		ExpectedHeadDigest: strings.Repeat("a", 64),
	}
}

func TestNormalizeExecutionAdmissionRequestFirstAttemptAndIdempotency(t *testing.T) {
	req := sampleExecutionAdmissionRequest()
	norm, err := normalizeExecutionAdmissionRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if norm.payloadDigest == "" || norm.commandKey == "" || norm.transactionID == "" {
		t.Fatalf("normalized command metadata missing: %+v", norm)
	}
	again, err := normalizeExecutionAdmissionRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if norm.payloadDigest != again.payloadDigest || norm.commandKey != again.commandKey || norm.transactionID != again.transactionID {
		t.Fatal("T4 command normalization is not deterministic")
	}

	changed := req
	changed.Owner = "different-owner"
	other, err := normalizeExecutionAdmissionRequest(changed)
	if err != nil {
		t.Fatal(err)
	}
	if norm.payloadDigest == other.payloadDigest {
		t.Fatal("different T4 payload produced identical digest")
	}

	retry := req
	retry.RetryAuthorizationID = "retry-auth"
	if _, err := normalizeExecutionAdmissionRequest(retry); !errors.Is(err, ErrUnsupportedLifecycleOperation) {
		t.Fatalf("retry request error = %v, want unsupported lifecycle", err)
	}
}

func TestBuildFirstAttemptAdmissionRecordsDerivesCanonicalChain(t *testing.T) {
	req := sampleExecutionAdmissionRequest()
	latest := protocol.Record{
		Identity: req.Identity, TransitionType: protocol.TransitionCounterAdvancementConfirmed,
		PriorState: protocol.StateTPMAdvancementRequested, State: protocol.StateTPMAdvancementConfirmed,
		ExecutionAttempt: 1, ExecutionCount: 0, RecoveryOwner: req.Owner,
		RecoveryGeneration: req.RecoveryGeneration, FencingGeneration: req.FencingGeneration,
		CounterGeneration: 1, CounterRequestID: "counter-request", EvidenceDigest: "counter-confirmed",
		EvidenceAssurance: protocol.AssuranceModelOnly, JournalSequence: 4,
		PreviousDigest: strings.Repeat("b", 64), RecordDigest: strings.Repeat("a", 64),
	}
	authorized, started, err := buildFirstAttemptAdmissionRecords(req, latest, "exec-auth-operation-t4-9", 5)
	if err != nil {
		t.Fatal(err)
	}
	if authorized.State != protocol.StateEffectAuthorized || authorized.PriorState != protocol.StateTPMAdvancementConfirmed ||
		authorized.TransitionType != protocol.TransitionEffectAuthorized || authorized.JournalSequence != 5 ||
		authorized.PreviousDigest != latest.RecordDigest || authorized.ExecutionCount != 0 ||
		authorized.ExecutionAttempt != 1 || authorized.ExecutionAuthorizationID != "exec-auth-operation-t4-9" ||
		authorized.EvidenceDigest != req.Identity.Digest() || authorized.RecordDigest != authorized.Digest() {
		t.Fatalf("unexpected EFFECT_AUTHORIZED record: %+v", authorized)
	}
	if started.State != protocol.StateEffectStarted || started.PriorState != protocol.StateEffectAuthorized ||
		started.TransitionType != protocol.TransitionEffectStarted || started.JournalSequence != 6 ||
		started.PreviousDigest != authorized.RecordDigest || started.ExecutionCount != 0 ||
		started.ExecutionAttempt != 1 || started.ExecutionAuthorizationID != authorized.ExecutionAuthorizationID ||
		started.EvidenceDigest != "effect-started:"+req.Identity.ExternalEffectID || started.RecordDigest != started.Digest() {
		t.Fatalf("unexpected EFFECT_STARTED record: %+v", started)
	}
}

func TestBuildFirstAttemptAdmissionRecordsRejectsInvalidPredecessor(t *testing.T) {
	req := sampleExecutionAdmissionRequest()
	latest := protocol.Record{
		Identity: req.Identity, State: protocol.StateIntentDurable,
		ExecutionAttempt: 1, ExecutionCount: 0, RecoveryOwner: req.Owner,
		RecoveryGeneration: req.RecoveryGeneration, FencingGeneration: req.FencingGeneration,
		CounterGeneration: 1, EvidenceDigest: req.Identity.Digest(),
	}
	if _, _, err := buildFirstAttemptAdmissionRecords(req, latest, "auth", 5); !errors.Is(err, protocol.ErrInvalidTransition) {
		t.Fatalf("invalid predecessor error = %v, want invalid transition", err)
	}
	latest.State = protocol.StateTPMAdvancementConfirmed
	latest.TransitionType = protocol.TransitionCounterAdvancementConfirmed
	latest.JournalSequence = 5
	if _, _, err := buildFirstAttemptAdmissionRecords(req, latest, "auth", math.MaxUint64); !errors.Is(err, protocol.ErrSequenceExhausted) {
		t.Fatalf("overflow sequence error = %v, want exhausted", err)
	}
}
