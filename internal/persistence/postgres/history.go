package postgres

import (
	"context"
	"fmt"
	"math"
	"strconv"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

const takeoverReason = "coordinator-takeover"

// canonicalAuthorityState is the ownership/fencing state expected after
// replaying an operation's verified canonical history. It is reconstructed from
// canonical creation/takeover records only; authoritative side rows are
// cross-checked against it inside the transaction.
type canonicalAuthorityState struct {
	Identity          protocol.OperationIdentity
	Lease             protocol.Lease
	State             protocol.State
	FencingGeneration uint64
	CounterGeneration uint64
	CounterRequestID  string
}

func validateCanonicalTakeoverTransition(prev, rec protocol.Record, expected canonicalAuthorityState) (canonicalAuthorityState, error) {
	if rec.TransitionType != protocol.TransitionLeaseTakeover {
		return canonicalAuthorityState{}, corruptf("takeover validator received transition type %q", rec.TransitionType)
	}
	if protocol.IsTerminal(prev.State) {
		return canonicalAuthorityState{}, corruptf("canonical takeover follows terminal state %s", prev.State)
	}
	if rec.PriorState != prev.State || rec.State != prev.State || rec.PriorState != expected.State {
		return canonicalAuthorityState{}, corruptf("canonical takeover changed lifecycle state from %s to %s", prev.State, rec.State)
	}
	if rec.PreviousOwner == "" || rec.RecoveryOwner == "" || rec.RecoveryOwner == rec.PreviousOwner {
		return canonicalAuthorityState{}, corruptf("canonical takeover owner transition is invalid")
	}
	if rec.PreviousOwner != expected.Lease.RecoveryOwner ||
		rec.PreviousRecoveryGeneration != expected.Lease.RecoveryGeneration ||
		rec.PreviousFencingGeneration != expected.FencingGeneration {
		return canonicalAuthorityState{}, corruptf("canonical takeover predecessor does not match current authority")
	}
	if expected.Lease.RecoveryGeneration == math.MaxUint64 || expected.FencingGeneration == math.MaxUint64 {
		return canonicalAuthorityState{}, corruptf("canonical takeover generation overflows")
	}
	if rec.RecoveryGeneration != expected.Lease.RecoveryGeneration+1 ||
		rec.FencingGeneration != expected.FencingGeneration+1 ||
		rec.Identity.FencingGeneration != rec.FencingGeneration {
		return canonicalAuthorityState{}, corruptf("canonical takeover did not increment generations exactly once")
	}
	expectedBase := expected.Identity
	expectedBase.FencingGeneration = 0
	recordBase := rec.Identity
	recordBase.FencingGeneration = 0
	if recordBase != expectedBase {
		return canonicalAuthorityState{}, corruptf("canonical takeover changed immutable operation identity")
	}
	if rec.TakeoverID != fmt.Sprintf("takeover-%s-%d", rec.Identity.OperationID, rec.JournalSequence) {
		return canonicalAuthorityState{}, corruptf("canonical takeover ID is not deterministic")
	}
	if rec.ExecutionAttempt != prev.ExecutionAttempt ||
		rec.ExecutionCount != prev.ExecutionCount ||
		rec.CounterGeneration != prev.CounterGeneration ||
		rec.CounterGeneration != expected.CounterGeneration ||
		rec.CounterRequestID != prev.CounterRequestID {
		return canonicalAuthorityState{}, corruptf("canonical takeover did not preserve execution/counter fields")
	}
	if rec.ExecutionAuthorizationID != prev.ExecutionAuthorizationID ||
		rec.RetryAuthorizationID != prev.RetryAuthorizationID ||
		rec.EvidenceID != prev.EvidenceID ||
		rec.EvidenceDigest != prev.EvidenceDigest ||
		rec.EvidenceAssurance != prev.EvidenceAssurance ||
		rec.ObservationType != prev.ObservationType ||
		rec.Evidence != prev.Evidence {
		return canonicalAuthorityState{}, corruptf("canonical takeover did not preserve evidence/authorization fields")
	}
	return canonicalAuthorityState{
		Identity:          rec.Identity,
		Lease:             protocol.Lease{RecoveryOwner: rec.RecoveryOwner, RecoveryGeneration: rec.RecoveryGeneration},
		State:             rec.State,
		FencingGeneration: rec.FencingGeneration,
		CounterGeneration: rec.CounterGeneration,
		CounterRequestID:  rec.CounterRequestID,
	}, nil
}

func validateCanonicalOrdinaryTransition(prev, rec protocol.Record, expected canonicalAuthorityState) (canonicalAuthorityState, error) {
	expectedType, ok := transitionTypeForCanonicalState(rec.State)
	if !ok || rec.TransitionType != expectedType {
		return canonicalAuthorityState{}, corruptf("canonical transition type %q disagrees with state %s", rec.TransitionType, rec.State)
	}
	if rec.PriorState != prev.State {
		return canonicalAuthorityState{}, corruptf("canonical transition prior state %s disagrees with predecessor state %s", rec.PriorState, prev.State)
	}
	if err := protocol.ValidateTransition(prev.State, rec.State); err != nil {
		return canonicalAuthorityState{}, corruptf("canonical transition violates lifecycle table: %v", err)
	}
	if rec.Identity != expected.Identity ||
		rec.RecoveryOwner != expected.Lease.RecoveryOwner ||
		rec.RecoveryGeneration != expected.Lease.RecoveryGeneration ||
		rec.FencingGeneration != expected.FencingGeneration {
		return canonicalAuthorityState{}, corruptf("canonical transition authority differs from replayed operation authority")
	}
	if rec.TakeoverID != "" || rec.PreviousOwner != "" || rec.PreviousRecoveryGeneration != 0 || rec.PreviousFencingGeneration != 0 {
		return canonicalAuthorityState{}, corruptf("ordinary canonical transition carries takeover fields")
	}
	counterGeneration := expected.CounterGeneration
	counterRequestID := expected.CounterRequestID
	switch rec.State {
	case protocol.StateTPMAdvancementRequested:
		if rec.CounterGeneration != expected.CounterGeneration || rec.CounterRequestID == "" ||
			(expected.CounterRequestID != "" && rec.CounterRequestID != expected.CounterRequestID) {
			return canonicalAuthorityState{}, corruptf("counter request transition has invalid generation/request binding")
		}
		counterRequestID = rec.CounterRequestID
	case protocol.StateTPMAdvancementConfirmed:
		if expected.CounterGeneration == math.MaxUint64 || expected.CounterRequestID == "" ||
			rec.CounterRequestID != expected.CounterRequestID || rec.CounterGeneration != expected.CounterGeneration+1 {
			return canonicalAuthorityState{}, corruptf("counter confirmation does not resolve the current request with one generation increment")
		}
		counterGeneration = rec.CounterGeneration
		counterRequestID = ""
	default:
		if rec.CounterGeneration != expected.CounterGeneration {
			return canonicalAuthorityState{}, corruptf("canonical transition changed counter generation outside confirmation")
		}
		if rec.CounterRequestID != "" {
			if expected.CounterRequestID != "" && rec.CounterRequestID != expected.CounterRequestID {
				return canonicalAuthorityState{}, corruptf("canonical transition changed an outstanding counter request")
			}
			counterRequestID = rec.CounterRequestID
		}
	}
	expected.State = rec.State
	expected.CounterGeneration = counterGeneration
	expected.CounterRequestID = counterRequestID
	return expected, nil
}

func leaseTakeoverEventForRecord(rec protocol.Record) protocol.LeaseTakeoverEvent {
	return protocol.LeaseTakeoverEvent{
		TakeoverID:                 rec.TakeoverID,
		AttemptID:                  rec.Identity.AttemptID,
		ProtocolEpochText:          fmt.Sprint(uint64(rec.Identity.ProtocolEpoch)),
		OperationID:                rec.Identity.OperationID,
		PreviousOwner:              rec.PreviousOwner,
		NewOwner:                   rec.RecoveryOwner,
		TakeoverReason:             takeoverReason,
		PreviousRecoveryGeneration: rec.PreviousRecoveryGeneration,
		NewRecoveryGeneration:      rec.RecoveryGeneration,
		PreviousFencingGeneration:  rec.PreviousFencingGeneration,
		NewFencingGeneration:       rec.FencingGeneration,
		JournalSequence:            rec.JournalSequence,
		PreviousDigest:             rec.PreviousDigest,
		EventDigest:                rec.RecordDigest,
	}
}

func loadLeaseTakeoverEvents(ctx context.Context, q queryRower, operationID string) ([]protocol.LeaseTakeoverEvent, error) {
	rows, err := q.QueryContext(ctx, `
SELECT takeover_id,
       attempt_id,
       protocol_epoch::text,
       operation_id,
       previous_owner,
       new_owner,
       takeover_reason,
       previous_recovery_generation::text,
       new_recovery_generation::text,
       previous_fencing_generation::text,
       new_fencing_generation::text,
       journal_sequence::text,
       previous_digest,
       event_digest
FROM apex_lease_takeovers
WHERE operation_id = $1
ORDER BY journal_sequence ASC`, operationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []protocol.LeaseTakeoverEvent
	for rows.Next() {
		var (
			event                                                protocol.LeaseTakeoverEvent
			epochText                                            string
			prevRecText, newRecText, prevFenceText, newFenceText string
			sequenceText                                         string
		)
		if err := rows.Scan(
			&event.TakeoverID,
			&event.AttemptID,
			&epochText,
			&event.OperationID,
			&event.PreviousOwner,
			&event.NewOwner,
			&event.TakeoverReason,
			&prevRecText,
			&newRecText,
			&prevFenceText,
			&newFenceText,
			&sequenceText,
			&event.PreviousDigest,
			&event.EventDigest,
		); err != nil {
			return nil, err
		}
		epoch, err := parseUintField("takeover protocol_epoch", epochText)
		if err != nil {
			return nil, err
		}
		prevRec, err := parseUintField("takeover previous_recovery_generation", prevRecText)
		if err != nil {
			return nil, err
		}
		newRec, err := parseUintField("takeover new_recovery_generation", newRecText)
		if err != nil {
			return nil, err
		}
		prevFence, err := parseUintField("takeover previous_fencing_generation", prevFenceText)
		if err != nil {
			return nil, err
		}
		newFence, err := parseUintField("takeover new_fencing_generation", newFenceText)
		if err != nil {
			return nil, err
		}
		sequence, err := parseUintField("takeover journal_sequence", sequenceText)
		if err != nil {
			return nil, err
		}
		event.ProtocolEpochText = strconv.FormatUint(epoch, 10)
		event.PreviousRecoveryGeneration = prevRec
		event.NewRecoveryGeneration = newRec
		event.PreviousFencingGeneration = prevFence
		event.NewFencingGeneration = newFence
		event.JournalSequence = sequence
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
