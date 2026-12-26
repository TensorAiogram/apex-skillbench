package postgres

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"github.com/apex-skillbench/apex-skillbench/internal/feasibility/protocol"
)

// Envelope metadata stored outside the source v1 digest input.
const (
	RecordFormatVersion int64 = 1
	DigestAlgorithmID         = "sha256"
)

var errCanonicalDecode = fmt.Errorf("postgres: malformed canonical record payload")

// EncodeCanonicalRecord produces a deterministic, lossless byte encoding of
// every source protocol.Record field. It is storage encoding, not the record
// digest input: the digest remains exact source Record.Digest() over the
// source v1 field encoding. The encoding is versioned by RecordFormatVersion.
func EncodeCanonicalRecord(r protocol.Record) []byte {
	b := make([]byte, 0, 512)

	b = appendUint64(b, uint64(len(r.Identity.AttemptID)))
	b = append(b, r.Identity.AttemptID...)
	b = appendUint64(b, uint64(len(r.Identity.OperationID)))
	b = append(b, r.Identity.OperationID...)
	b = appendUint64(b, uint64(len(r.Identity.ExternalEffectID)))
	b = append(b, r.Identity.ExternalEffectID...)
	b = appendUint64(b, uint64(len(r.Identity.IdempotencyKey)))
	b = append(b, r.Identity.IdempotencyKey...)
	b = appendUint64(b, uint64(len(r.Identity.EffectFingerprint)))
	b = append(b, r.Identity.EffectFingerprint...)
	b = appendUint64(b, uint64(len(r.Identity.IntentDigest)))
	b = append(b, r.Identity.IntentDigest...)
	b = appendUint64(b, uint64(r.Identity.ProtocolEpoch))
	b = appendUint64(b, r.Identity.FencingGeneration)

	fields := []string{
		string(r.TransitionType),
		string(r.PriorState),
		string(r.State),
	}
	for _, field := range fields {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, r.ExecutionAttempt)
	b = appendUint64(b, r.ExecutionCount)

	strings1 := []string{
		r.RecoveryOwner,
	}
	for _, field := range strings1 {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, r.RecoveryGeneration)
	b = appendUint64(b, r.FencingGeneration)
	b = appendUint64(b, r.CounterGeneration)

	strings2 := []string{
		r.CounterRequestID,
		r.EvidenceID,
		r.EvidenceDigest,
		string(r.EvidenceAssurance),
		string(r.ObservationType),
	}
	for _, field := range strings2 {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}

	evidenceStrings1 := []string{
		r.Evidence.EvidenceID,
		r.Evidence.AttemptID,
		r.Evidence.OperationID,
		r.Evidence.ExternalEffectID,
		r.Evidence.EffectFingerprint,
	}
	for _, field := range evidenceStrings1 {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, uint64(r.Evidence.ProtocolEpoch))
	b = appendUint64(b, r.Evidence.ExecutionAttempt)

	evidenceStrings2 := []string{
		r.Evidence.ObserverID,
		string(r.Evidence.ObservationType),
		r.Evidence.Result,
		string(r.Evidence.Assurance),
		r.Evidence.EvidenceDigest,
	}
	for _, field := range evidenceStrings2 {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}

	strings3 := []string{
		r.ExecutionAuthorizationID,
		r.RetryAuthorizationID,
		r.TakeoverID,
		r.PreviousOwner,
	}
	for _, field := range strings3 {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, r.PreviousRecoveryGeneration)
	b = appendUint64(b, r.PreviousFencingGeneration)
	b = appendUint64(b, r.JournalSequence)

	tail := []string{r.RecordDigest, r.PreviousDigest}
	for _, field := range tail {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	return b
}

func appendUint64(dst []byte, v uint64) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], v)
	return append(dst, buf[:]...)
}

// DecodeCanonicalRecord is the exact inverse of EncodeCanonicalRecord. It
// rejects truncated, trailing, or malformed input without allocating based on
// untrusted lengths beyond the supplied payload.
func DecodeCanonicalRecord(b []byte) (protocol.Record, error) {
	r := canonReader{b: b}
	var rec protocol.Record
	var err error

	if rec.Identity.AttemptID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Identity.OperationID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Identity.ExternalEffectID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Identity.IdempotencyKey, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Identity.EffectFingerprint, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Identity.IntentDigest, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	var epoch uint64
	if epoch, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	rec.Identity.ProtocolEpoch = protocol.ProtocolEpoch(epoch)
	if rec.Identity.FencingGeneration, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}

	var s string
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.TransitionType = protocol.TransitionType(s)
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.PriorState = protocol.State(s)
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.State = protocol.State(s)
	if rec.ExecutionAttempt, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.ExecutionCount, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}

	if rec.RecoveryOwner, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.RecoveryGeneration, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.FencingGeneration, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.CounterGeneration, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.CounterRequestID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.EvidenceID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.EvidenceDigest, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.EvidenceAssurance = protocol.EvidenceAssurance(s)
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.ObservationType = protocol.ObservationType(s)

	if rec.Evidence.EvidenceID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Evidence.AttemptID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Evidence.OperationID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Evidence.ExternalEffectID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Evidence.EffectFingerprint, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if epoch, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	rec.Evidence.ProtocolEpoch = protocol.ProtocolEpoch(epoch)
	if rec.Evidence.ExecutionAttempt, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.Evidence.ObserverID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.Evidence.ObservationType = protocol.ObservationType(s)
	if rec.Evidence.Result, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if s, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	rec.Evidence.Assurance = protocol.EvidenceAssurance(s)
	if rec.Evidence.EvidenceDigest, err = r.string(); err != nil {
		return protocol.Record{}, err
	}

	if rec.ExecutionAuthorizationID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.RetryAuthorizationID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.TakeoverID, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.PreviousOwner, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.PreviousRecoveryGeneration, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.PreviousFencingGeneration, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.JournalSequence, err = r.uint64(); err != nil {
		return protocol.Record{}, err
	}
	if rec.RecordDigest, err = r.string(); err != nil {
		return protocol.Record{}, err
	}
	if rec.PreviousDigest, err = r.string(); err != nil {
		return protocol.Record{}, err
	}

	if r.off != len(b) {
		return protocol.Record{}, fmt.Errorf("%w: %d trailing bytes", errCanonicalDecode, len(b)-r.off)
	}
	return rec, nil
}

type canonReader struct {
	b   []byte
	off int
}

func (r *canonReader) uint64() (uint64, error) {
	if len(r.b)-r.off < 8 {
		return 0, fmt.Errorf("%w: truncated uint64", errCanonicalDecode)
	}
	v := binary.BigEndian.Uint64(r.b[r.off : r.off+8])
	r.off += 8
	return v, nil
}

func (r *canonReader) string() (string, error) {
	n, err := r.uint64()
	if err != nil {
		return "", err
	}
	remaining := uint64(len(r.b) - r.off)
	if n > remaining {
		return "", fmt.Errorf("%w: field length %d exceeds remaining %d", errCanonicalDecode, n, remaining)
	}
	start := r.off
	r.off += int(n)
	return string(r.b[start:r.off]), nil
}

func canonicalPayloadSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// creationPayloadDigest is the deterministic T1 idempotency payload digest
// binding the request identity and initial lease.
func creationPayloadDigest(identity protocol.OperationIdentity, lease protocol.Lease) string {
	b := make([]byte, 0, 256)
	b = appendUint64(b, uint64(len("APEX_T1_OPERATION_CREATE_V1")))
	b = append(b, "APEX_T1_OPERATION_CREATE_V1"...)
	for _, field := range []string{
		identity.AttemptID,
		identity.OperationID,
		identity.ExternalEffectID,
		identity.IdempotencyKey,
		identity.EffectFingerprint,
		identity.IntentDigest,
	} {
		b = appendUint64(b, uint64(len(field)))
		b = append(b, field...)
	}
	b = appendUint64(b, uint64(identity.ProtocolEpoch))
	b = appendUint64(b, identity.FencingGeneration)
	b = appendUint64(b, uint64(len(lease.RecoveryOwner)))
	b = append(b, lease.RecoveryOwner...)
	b = appendUint64(b, lease.RecoveryGeneration)
	return canonicalPayloadSHA256(b)
}
