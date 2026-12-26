package postgres

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

func TestCreationRecordsMatchSourceProtocol(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID:         "attempt-1",
		OperationID:       "op-1",
		ExternalEffectID:  "effect-1",
		IdempotencyKey:    "idem-1",
		EffectFingerprint: "fingerprint-1",
		IntentDigest:      "intent-1",
		ProtocolEpoch:     7,
		FencingGeneration: 42,
	}
	lease := protocol.Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 3}

	prepared, intent, err := buildCreationRecords(identity, lease, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	source := protocol.NewInMemoryJournal()
	srcIntent, err := source.CreateOperationWithIntent(protocol.CreationRequest{Identity: identity, Lease: lease})
	if err != nil {
		t.Fatal(err)
	}
	history, err := source.History("op-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("source history length = %d", len(history))
	}
	if prepared != history[0] {
		t.Fatalf("prepared mismatch:\n got=%+v\nwant=%+v", prepared, history[0])
	}
	if intent != history[1] || intent != srcIntent {
		t.Fatalf("intent mismatch:\n got=%+v\nwant=%+v", intent, history[1])
	}
	if prepared.Digest() != prepared.RecordDigest || intent.Digest() != intent.RecordDigest {
		t.Fatal("source digest methods do not match stored record digests")
	}
	if intent.PreviousDigest != prepared.RecordDigest {
		t.Fatal("intent does not link to prepared digest")
	}
}

func TestGoldenSourceRecordDigest(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID:         "attempt-1",
		OperationID:       "op-1",
		ExternalEffectID:  "effect-1",
		IdempotencyKey:    "idem-1",
		EffectFingerprint: "fingerprint-1",
		IntentDigest:      "intent-1",
		ProtocolEpoch:     7,
		FencingGeneration: 42,
	}
	lease := protocol.Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 3}
	prepared, intent, err := buildCreationRecords(identity, lease, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	// Fixed vector from the accepted source v1 Record.Digest algorithm.
	const wantPreparedDigest = "9b1b9f539b822d5896099dda4b27558523e18bf55b932655d36dca87ee098c66"
	const wantIntentDigest = "ae15faa2410288b7053fe790fbf8fde599ec2e624e6d73b49f19826384ee756f"
	if prepared.RecordDigest != wantPreparedDigest || prepared.Digest() != wantPreparedDigest {
		t.Fatalf("prepared digest = %s, want %s", prepared.RecordDigest, wantPreparedDigest)
	}
	if intent.RecordDigest != wantIntentDigest || intent.Digest() != wantIntentDigest {
		t.Fatalf("intent digest = %s, want %s", intent.RecordDigest, wantIntentDigest)
	}
}

func TestCanonicalRecordRoundTripAllFields(t *testing.T) {
	r := protocol.Record{
		Identity: protocol.OperationIdentity{
			AttemptID:         "attempt",
			OperationID:       "operation",
			ExternalEffectID:  "effect",
			IdempotencyKey:    "idempotency",
			EffectFingerprint: "fingerprint",
			IntentDigest:      "intent",
			ProtocolEpoch:     99,
			FencingGeneration: 123,
		},
		TransitionType:             protocol.TransitionEffectObserved,
		PriorState:                 protocol.StateEffectStarted,
		State:                      protocol.StateEffectObserved,
		ExecutionAttempt:           2,
		ExecutionCount:             3,
		RecoveryOwner:              "owner",
		RecoveryGeneration:         4,
		FencingGeneration:          123,
		CounterGeneration:          5,
		CounterRequestID:           "counter-request",
		EvidenceID:                 "evidence-id",
		EvidenceDigest:             "evidence-digest",
		EvidenceAssurance:          protocol.AssuranceModelOnly,
		ObservationType:            protocol.ObservationEffectPresent,
		ExecutionAuthorizationID:   "auth-id",
		RetryAuthorizationID:       "retry-id",
		TakeoverID:                 "takeover-id",
		PreviousOwner:              "previous-owner",
		PreviousRecoveryGeneration: 6,
		PreviousFencingGeneration:  7,
		JournalSequence:            8,
		PreviousDigest:             "previous-digest",
		Evidence: protocol.Evidence{
			EvidenceID:        "eid",
			AttemptID:         "attempt",
			OperationID:       "operation",
			ExternalEffectID:  "effect",
			EffectFingerprint: "fingerprint",
			ProtocolEpoch:     99,
			ExecutionAttempt:  2,
			ObserverID:        "observer",
			ObservationType:   protocol.ObservationEffectPresent,
			Result:            "result",
			Assurance:         protocol.AssuranceModelOnly,
			EvidenceDigest:    "evidence-digest",
		},
	}
	r.RecordDigest = r.Digest()

	encoded := EncodeCanonicalRecord(r)
	decoded, err := DecodeCanonicalRecord(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if decoded != r {
		t.Fatalf("round-trip mismatch:\n got=%+v\nwant=%+v", decoded, r)
	}
	if !bytes.Equal(encoded, EncodeCanonicalRecord(decoded)) {
		t.Fatal("encoding is not deterministic after round trip")
	}
}

func TestCanonicalRecordDecodeRejectsMalformed(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID: "attempt", OperationID: "operation", ExternalEffectID: "effect",
		IdempotencyKey: "idempotency", EffectFingerprint: "fingerprint",
		IntentDigest: "intent", ProtocolEpoch: 1, FencingGeneration: 1,
	}
	lease := protocol.Lease{RecoveryOwner: "owner", RecoveryGeneration: 1}
	prepared, _, err := buildCreationRecords(identity, lease, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	encoded := EncodeCanonicalRecord(prepared)

	cases := map[string][]byte{
		"empty":     nil,
		"truncated": encoded[:len(encoded)-1],
		"trailing":  append(append([]byte{}, encoded...), 0),
	}
	for name, input := range cases {
		if _, err := DecodeCanonicalRecord(input); err == nil {
			t.Errorf("%s payload decoded without error", name)
		}
	}

	// A field length larger than the remaining input must be rejected.
	overlong := append([]byte{}, encoded...)
	binary.BigEndian.PutUint64(overlong[:8], uint64(len(overlong)+1000))
	if _, err := DecodeCanonicalRecord(overlong); err == nil {
		t.Error("overlong field decoded without error")
	}
}

func TestCreationPayloadDigestBinding(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID: "attempt", OperationID: "operation", ExternalEffectID: "effect",
		IdempotencyKey: "idempotency", EffectFingerprint: "fingerprint",
		IntentDigest: "intent", ProtocolEpoch: 1, FencingGeneration: 1,
	}
	lease := protocol.Lease{RecoveryOwner: "owner", RecoveryGeneration: 1}
	base := creationPayloadDigest(identity, lease)
	if len(base) != 64 || !isLowerHexDigest(base) {
		t.Fatalf("payload digest is not a lowercase sha256 hex string: %q", base)
	}
	if got := creationPayloadDigest(identity, lease); got != base {
		t.Fatal("payload digest is not deterministic")
	}
	otherIdentity := identity
	otherIdentity.IntentDigest = "intent-2"
	if got := creationPayloadDigest(otherIdentity, lease); got == base {
		t.Fatal("payload digest did not bind identity")
	}
	otherLease := lease
	otherLease.RecoveryGeneration = 2
	if got := creationPayloadDigest(identity, otherLease); got == base {
		t.Fatal("payload digest did not bind lease")
	}
}

func TestBuildCreationRecordsBounds(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID: "attempt", OperationID: "operation", ExternalEffectID: "effect",
		IdempotencyKey: "idempotency", EffectFingerprint: "fingerprint",
		IntentDigest: "intent", ProtocolEpoch: 1, FencingGeneration: 1,
	}
	lease := protocol.Lease{RecoveryOwner: "owner", RecoveryGeneration: 1}
	for _, seq := range []uint64{0, math.MaxUint64} {
		if _, _, err := buildCreationRecords(identity, lease, seq, ""); err == nil {
			t.Fatalf("sequence %d was accepted", seq)
		}
	}
	prepared, intent, err := buildCreationRecords(identity, lease, math.MaxUint64-1, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	if prepared.JournalSequence != math.MaxUint64-1 || intent.JournalSequence != math.MaxUint64 {
		t.Fatalf("unexpected boundary sequences: %d, %d", prepared.JournalSequence, intent.JournalSequence)
	}
}

func TestCreateOperationRequestValidation(t *testing.T) {
	validIdentity := protocol.OperationIdentity{
		AttemptID: "attempt", OperationID: "operation", ExternalEffectID: "effect",
		IdempotencyKey: "idempotency", EffectFingerprint: "fingerprint",
		IntentDigest: "intent", ProtocolEpoch: 1, FencingGeneration: 1,
	}
	validLease := protocol.Lease{RecoveryOwner: "owner", RecoveryGeneration: 1}
	validReq := CreateOperationRequest{Identity: validIdentity, Lease: validLease, TransactionID: "tx-1"}
	if err := validReq.validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if got := validReq.effectiveTransactionID(); got != "tx-1" {
		t.Fatalf("explicit transaction ID = %q", got)
	}
	defaulted := CreateOperationRequest{Identity: validIdentity, Lease: validLease}
	if err := defaulted.validate(); err != nil {
		t.Fatalf("request with omitted transaction ID rejected: %v", err)
	}
	if got := defaulted.effectiveTransactionID(); got != t1CommandScope+":"+validIdentity.OperationID {
		t.Fatalf("default transaction ID = %q", got)
	}
	if got := defaulted.effectiveTransactionID(); got != defaulted.effectiveTransactionID() {
		t.Fatal("default transaction ID is not deterministic")
	}
	badIdentity := validIdentity
	badIdentity.FencingGeneration = 0
	if err := (CreateOperationRequest{Identity: badIdentity, Lease: validLease, TransactionID: "tx-1"}).validate(); err == nil {
		t.Fatal("zero fencing generation accepted")
	}
	badLease := validLease
	badLease.RecoveryOwner = ""
	if err := (CreateOperationRequest{Identity: validIdentity, Lease: badLease, TransactionID: "tx-1"}).validate(); err == nil {
		t.Fatal("empty recovery owner accepted")
	}
	if err := (CreateOperationRequest{Identity: validIdentity, Lease: validLease, TransactionID: "   "}).validate(); err == nil {
		t.Fatal("whitespace-only transaction ID accepted")
	}
}

func TestHasCreationSequenceCapacityBounds(t *testing.T) {
	tests := []struct {
		name   string
		store  storeState
		alloc  allocatorState
		expect bool
	}{
		{"empty", storeState{highestSequence: 0}, allocatorState{highWatermark: 0, maximum: math.MaxUint64}, true},
		{"highest max-2", storeState{highestSequence: math.MaxUint64 - 2}, allocatorState{highWatermark: math.MaxUint64 - 2, maximum: math.MaxUint64}, true},
		{"highest max-1", storeState{highestSequence: math.MaxUint64 - 1}, allocatorState{highWatermark: math.MaxUint64 - 1, maximum: math.MaxUint64}, false},
		{"highest max", storeState{highestSequence: math.MaxUint64}, allocatorState{highWatermark: math.MaxUint64, maximum: math.MaxUint64}, false},
		{"maximum one short", storeState{highestSequence: 5}, allocatorState{highWatermark: 5, maximum: 6}, false},
		{"maximum exact", storeState{highestSequence: 5}, allocatorState{highWatermark: 5, maximum: 7}, true},
		{"watermark mismatch", storeState{highestSequence: 5}, allocatorState{highWatermark: 4, maximum: 100}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasCreationSequenceCapacity(tt.store, tt.alloc); got != tt.expect {
				t.Fatalf("hasCreationSequenceCapacity() = %v, want %v", got, tt.expect)
			}
		})
	}
}

func TestValidateCreationPairRejectsNonemptyObservationType(t *testing.T) {
	identity := protocol.OperationIdentity{
		AttemptID: "attempt", OperationID: "operation", ExternalEffectID: "effect",
		IdempotencyKey: "idempotency", EffectFingerprint: "fingerprint",
		IntentDigest: "intent", ProtocolEpoch: 1, FencingGeneration: 1,
	}
	lease := protocol.Lease{RecoveryOwner: "owner", RecoveryGeneration: 1}
	prepared, intent, err := buildCreationRecords(identity, lease, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	prepared.ObservationType = protocol.ObservationEffectUnknown
	prepared.RecordDigest = prepared.Digest()
	intent = prepared
	intent.TransitionType = protocol.TransitionIntentDurable
	intent.PriorState = protocol.StatePrepared
	intent.State = protocol.StateIntentDurable
	intent.JournalSequence = 2
	intent.PreviousDigest = prepared.RecordDigest
	intent.RecordDigest = intent.Digest()
	if err := validateCreationPair(prepared, intent); err == nil {
		t.Fatal("creation pair with nonempty ObservationType was accepted")
	}
}

func TestClassifyResolutionReadError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want CommitOutcome
	}{
		{"corrupt store", corruptf("bad state"), CorruptInconsistent},
		{"undefined table", testPQError{state: "42P01"}, CorruptInconsistent},
		{"data exception", testPQError{state: "22023"}, CorruptInconsistent},
		{"connection loss", errors.New("connection reset"), Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyResolutionReadError(tt.err); got != tt.want {
				t.Fatalf("classifyResolutionReadError(%v) = %s, want %s", tt.err, got, tt.want)
			}
		})
	}
}
