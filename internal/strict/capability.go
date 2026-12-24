package strict

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// CapabilityCategory is the closed set of privileged-operation categories that
// a capability may bind. Authorization policy ceilings remain external.
type CapabilityCategory string

const (
	CapUnitCreate      CapabilityCategory = "unit.create"
	CapUnitStart       CapabilityCategory = "unit.start"
	CapUnitStop        CapabilityCategory = "unit.stop"
	CapUnitObserve     CapabilityCategory = "unit.observe"
	CapSlotLease       CapabilityCategory = "slot.lease"
	CapMountSetup      CapabilityCategory = "mount.setup"
	CapEvidencePublish CapabilityCategory = "evidence.publish"
	CapEvaluationAdmit CapabilityCategory = "evaluation.admit"
	CapCleanupRelease  CapabilityCategory = "cleanup.release"
)

var capabilityCategories = map[CapabilityCategory]bool{
	CapUnitCreate: true, CapUnitStart: true, CapUnitStop: true, CapUnitObserve: true,
	CapSlotLease: true, CapMountSetup: true, CapEvidencePublish: true,
	CapEvaluationAdmit: true, CapCleanupRelease: true,
}

// CapabilityBinding is the complete, canonical payload bound to one privileged
// capability. It contains no private key, shared secret or signature material.
// A digest proves content integrity only; it does not prove issuer authenticity.
type CapabilityBinding struct {
	SchemaVersion    string             `json:"schema_version"`
	CapabilityID     string             `json:"capability_id"`
	Category         CapabilityCategory `json:"category"`
	IssuerID         string             `json:"issuer_id"`
	KeyID            string             `json:"key_id"`
	AttemptID        string             `json:"attempt_id"`
	ExperimentID     string             `json:"experiment_id"`
	Unit             UnitIdentity       `json:"unit"`
	ManifestHash     string             `json:"manifest_hash"`
	PlanHash         string             `json:"plan_hash"`
	PolicyHash       string             `json:"policy_hash"`
	ProfileID        string             `json:"profile_id"`
	SnapshotRootHash string             `json:"snapshot_root_hash,omitempty"`
	IssuedAt         string             `json:"issued_at"`
	NotBefore        string             `json:"not_before"`
	NotAfter         string             `json:"not_after"`
}

const capabilitySchemaVersion = "1"

// IsKnownCapabilityCategory reports whether c is in the fixed category set.
func IsKnownCapabilityCategory(c CapabilityCategory) bool { return capabilityCategories[c] }

func requiresSnapshot(c CapabilityCategory) bool {
	return c == CapEvidencePublish || c == CapEvaluationAdmit
}

// Validate checks structural bounds, closed enums, identity consistency and
// SHA-256 hex fields. It does not verify a signature or key custody.
func (b CapabilityBinding) Validate() error {
	if b.SchemaVersion != capabilitySchemaVersion {
		return fmt.Errorf("strict: capability schema_version must be %q", capabilitySchemaVersion)
	}
	if !isSafeID(b.CapabilityID, 8, 128) {
		return errors.New("strict: capability_id must be a safe 8..128 character identifier")
	}
	if !IsKnownCapabilityCategory(b.Category) {
		return fmt.Errorf("strict: unknown capability category %q", b.Category)
	}
	if !isSafeID(b.IssuerID, 1, 128) {
		return errors.New("strict: issuer_id is invalid")
	}
	if !isSafeID(b.KeyID, 1, 128) {
		return errors.New("strict: key_id is invalid")
	}
	if !isSafeID(b.AttemptID, 8, 128) {
		return errors.New("strict: attempt_id is invalid")
	}
	if !isSafeID(b.ExperimentID, 8, 128) {
		return errors.New("strict: experiment_id is invalid")
	}
	if err := b.Unit.Validate(); err != nil {
		return fmt.Errorf("strict: capability unit identity: %w", err)
	}
	if !isSHA256Hex(b.ManifestHash) {
		return errors.New("strict: manifest_hash must be a lowercase SHA-256 digest")
	}
	if !isSHA256Hex(b.PlanHash) {
		return errors.New("strict: plan_hash must be a lowercase SHA-256 digest")
	}
	if !isSHA256Hex(b.PolicyHash) {
		return errors.New("strict: policy_hash must be a lowercase SHA-256 digest")
	}
	if !isSafeID(b.ProfileID, 1, 128) {
		return errors.New("strict: profile_id is invalid")
	}
	if requiresSnapshot(b.Category) {
		if !isSHA256Hex(b.SnapshotRootHash) {
			return fmt.Errorf("strict: category %s requires snapshot_root_hash", b.Category)
		}
	} else if b.SnapshotRootHash != "" && !isSHA256Hex(b.SnapshotRootHash) {
		return errors.New("strict: snapshot_root_hash must be empty or a lowercase SHA-256 digest")
	}
	issuedTime, notBeforeTime, notAfterTime, err := b.times()
	if err != nil {
		return err
	}
	if !notBeforeTime.Before(notAfterTime) {
		return errors.New("strict: capability not_before must precede not_after")
	}
	if issuedTime.After(notBeforeTime) {
		return errors.New("strict: capability issued_at must not be after not_before")
	}
	return nil
}

func (b CapabilityBinding) times() (issued, notBefore, notAfter time.Time, err error) {
	issued, err = parseRFC3339(b.IssuedAt)
	if err != nil {
		return time.Time{}, time.Time{}, time.Time{}, fmt.Errorf("strict: issued_at: %w", err)
	}
	notBefore, err = parseRFC3339(b.NotBefore)
	if err != nil {
		return time.Time{}, time.Time{}, time.Time{}, fmt.Errorf("strict: not_before: %w", err)
	}
	notAfter, err = parseRFC3339(b.NotAfter)
	if err != nil {
		return time.Time{}, time.Time{}, time.Time{}, fmt.Errorf("strict: not_after: %w", err)
	}
	return issued.UTC(), notBefore.UTC(), notAfter.UTC(), nil
}

// ValidateAt additionally checks the caller-supplied UTC instant against the
// capability validity window. It does not use the wall clock.
func (b CapabilityBinding) ValidateAt(now time.Time) error {
	if err := b.Validate(); err != nil {
		return err
	}
	issued, nb, na, err := b.times()
	if err != nil {
		return err
	}
	now = now.UTC()
	if now.Before(issued) {
		return errors.New("strict: capability was not yet issued")
	}
	if now.Before(nb) {
		return errors.New("strict: capability is not yet valid")
	}
	if now.After(na) {
		return errors.New("strict: capability has expired")
	}
	return nil
}

// ClaimDigest returns the domain-separated canonical SHA-256 digest of the
// complete capability binding. No field is omitted from the signed payload.
// Callers must separately establish issuer authenticity through an external
// trust anchor and signature verification mechanism.
func (b CapabilityBinding) ClaimDigest() (string, error) {
	if err := b.Validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(b)
	if err != nil {
		return "", fmt.Errorf("strict: canonical capability encoding: %w", err)
	}
	h := sha256.New()
	h.Write([]byte("apex.strict.capability.claim.v1\n"))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyClaimDigest compares a claimed digest in constant time.
func (b CapabilityBinding) VerifyClaimDigest(expected string) error {
	actual, err := b.ClaimDigest()
	if err != nil {
		return err
	}
	if len(expected) != len(actual) || subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return errors.New("strict: capability claim digest mismatch")
	}
	return nil
}

// CapabilityAuthenticityNotEstablished indicates that only binding structure
// and digest consistency were checked. No signer, key custody, trust anchor or
// Broker replay ledger exists in this package.
const CapabilityAuthenticityNotEstablished = "not_established"

// RequireAuthenticatedCapability always refuses authorization after structural
// validation because no signature/trust-anchor verifier or replay-consumption
// owner is implemented. It exists so callers cannot mistake a valid claim
// digest for an authenticated, unspent capability.
func (b CapabilityBinding) RequireAuthenticatedCapability() error {
	if err := b.Validate(); err != nil {
		return err
	}
	return errors.New("strict: capability binding is structurally valid, but issuer authenticity and Broker replay consumption are not established; external signer verification and a protected replay ledger are required")
}

// DecodeCapabilityBinding strictly decodes JSON, rejecting unknown fields such
// as private key or signature material and duplicate keys.
func DecodeCapabilityBinding(data []byte) (CapabilityBinding, error) {
	var b CapabilityBinding
	if err := DecodeStrictJSON(data, &b); err != nil {
		return CapabilityBinding{}, err
	}
	if err := b.Validate(); err != nil {
		return CapabilityBinding{}, err
	}
	return b, nil
}

func parseRFC3339(s string) (time.Time, error) {
	if s == "" || !hasOnlyPrintable(s) {
		return time.Time{}, errors.New("timestamp must be nonempty printable RFC3339")
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, errors.New("timestamp must be RFC3339 with timezone")
	}
	return t.UTC(), nil
}
