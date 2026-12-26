package protocol

import (
	"errors"
	"testing"
)

func newIntentOperation(t *testing.T) (*InMemoryJournal, OperationIdentity, Record) {
	t.Helper()
	journal := NewInMemoryJournal()
	identity := testIdentity()
	intent, err := journal.CreateOperationWithIntent(CreationRequest{
		Identity: identity,
		Lease:    Lease{RecoveryOwner: "recovery-1", RecoveryGeneration: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	return journal, identity, intent
}

func signedReconciliationRecord(identity OperationIdentity, sequence uint64, previous string, prior State) Record {
	r := Record{
		Identity:           identity,
		TransitionType:     TransitionReconciliationRequired,
		PriorState:         prior,
		State:              StateReconciliationRequired,
		ExecutionAttempt:   1,
		ExecutionCount:     0,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  identity.FencingGeneration,
		CounterGeneration:  0,
		EvidenceDigest:     "reconciliation:test",
		EvidenceAssurance:  AssuranceModelOnly,
		JournalSequence:    sequence,
		PreviousDigest:     previous,
	}
	r.RecordDigest = r.Digest()
	return r
}

func TestP0APriorStateIsJournalDerived(t *testing.T) {
	journal, identity, intent := newIntentOperation(t)
	if intent.State != StateIntentDurable {
		t.Fatalf("unexpected intent state: %+v", intent)
	}

	// Empty caller PriorState must be filled from journal latest state.
	unsigned := Record{
		Identity:           identity,
		TransitionType:     TransitionReconciliationRequired,
		State:              StateReconciliationRequired,
		ExecutionAttempt:   intent.ExecutionAttempt,
		ExecutionCount:     intent.ExecutionCount,
		RecoveryOwner:      "recovery-1",
		RecoveryGeneration: 1,
		FencingGeneration:  identity.FencingGeneration,
		EvidenceDigest:     "reconciliation:unsigned",
		EvidenceAssurance:  AssuranceModelOnly,
	}
	stored, err := journal.AppendTransition(unsigned)
	if err != nil {
		t.Fatalf("empty prior state rejected: %v", err)
	}
	if stored.PriorState != StateIntentDurable {
		t.Fatalf("stored prior state=%s want=%s", stored.PriorState, StateIntentDurable)
	}
	if stored.JournalSequence != intent.JournalSequence+1 {
		t.Fatalf("journal sequence=%d want=%d", stored.JournalSequence, intent.JournalSequence+1)
	}
	if stored.PreviousDigest != intent.RecordDigest {
		t.Fatalf("previous digest=%s want=%s", stored.PreviousDigest, intent.RecordDigest)
	}
	if stored.RecordDigest != stored.Digest() {
		t.Fatalf("stored canonical digest mismatch: %s != %s", stored.RecordDigest, stored.Digest())
	}
	history, err := journal.History(identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 3 || history[2] != stored {
		t.Fatalf("history not exact: len=%d record=%+v", len(history), history)
	}

	// Exact signed duplicate returns the existing stored record unchanged.
	duplicate, err := journal.AppendTransition(stored)
	if !errors.Is(err, ErrDuplicateRecord) || duplicate != stored {
		t.Fatalf("duplicate=%+v err=%v want exact stored record and ErrDuplicateRecord", duplicate, err)
	}
	history2, _ := journal.History(identity.OperationID)
	if len(history2) != len(history) {
		t.Fatalf("duplicate changed history: %d -> %d", len(history), len(history2))
	}
}

func TestP0AConflictingAndForgedPriorStateRejected(t *testing.T) {
	t.Run("forged prior state rejected", func(t *testing.T) {
		journal, identity, intent := newIntentOperation(t)
		forged := signedReconciliationRecord(identity, intent.JournalSequence+1, intent.RecordDigest, StatePrepared)
		if _, err := journal.AppendTransition(forged); !errors.Is(err, ErrPriorStateConflict) {
			t.Fatalf("forged prior state err=%v", err)
		}
		assertJournalUnchanged(t, journal, identity, intent)
	})

	t.Run("matching caller prior state accepted with canonical digest", func(t *testing.T) {
		journal, identity, intent := newIntentOperation(t)
		signed := signedReconciliationRecord(identity, intent.JournalSequence+1, intent.RecordDigest, StateIntentDurable)
		stored, err := journal.AppendTransition(signed)
		if err != nil {
			t.Fatalf("matching prior state rejected: %v", err)
		}
		if stored.PriorState != StateIntentDurable || stored != signed {
			t.Fatalf("stored=%+v signed=%+v", stored, signed)
		}
	})

	t.Run("conflicting digest with forged prior state rejected", func(t *testing.T) {
		journal, identity, intent := newIntentOperation(t)
		forged := signedReconciliationRecord(identity, intent.JournalSequence+1, intent.RecordDigest, StatePrepared)
		forged.EvidenceDigest = "different-evidence"
		forged.RecordDigest = forged.Digest()
		if _, err := journal.AppendTransition(forged); !errors.Is(err, ErrPriorStateConflict) {
			t.Fatalf("conflicting forged prior state err=%v", err)
		}
		assertJournalUnchanged(t, journal, identity, intent)
	})

	t.Run("conflicting duplicate rejected without changing stored record", func(t *testing.T) {
		journal, identity, intent := newIntentOperation(t)
		stored, err := journal.AppendTransition(Record{
			Identity:           identity,
			TransitionType:     TransitionReconciliationRequired,
			State:              StateReconciliationRequired,
			ExecutionAttempt:   1,
			ExecutionCount:     0,
			RecoveryOwner:      "recovery-1",
			RecoveryGeneration: 1,
			FencingGeneration:  identity.FencingGeneration,
			EvidenceDigest:     "reconciliation:original",
			EvidenceAssurance:  AssuranceModelOnly,
		})
		if err != nil {
			t.Fatal(err)
		}
		conflicting := stored
		conflicting.EvidenceDigest = "reconciliation:conflicting"
		conflicting.RecordDigest = ""
		conflicting.JournalSequence = 0
		conflicting.PreviousDigest = ""
		conflicting.PriorState = ""
		if _, err := journal.AppendTransition(conflicting); err == nil {
			t.Fatal("conflicting duplicate accepted")
		}
		history, err := journal.History(identity.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		if len(history) != 3 || history[2] != stored || history[2].EvidenceDigest != "reconciliation:original" {
			t.Fatalf("stored history mutated: %+v", history)
		}
		_ = intent
	})
}

func assertJournalUnchanged(t *testing.T, journal *InMemoryJournal, identity OperationIdentity, latest Record) {
	t.Helper()
	history, err := journal.History(identity.OperationID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[len(history)-1] != latest {
		t.Fatalf("journal changed on rejected append: %+v", history)
	}
	if journal.Sequence() != latest.JournalSequence {
		t.Fatalf("journal sequence changed: %d want %d", journal.Sequence(), latest.JournalSequence)
	}
}
