package strict

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
)

// Legacy schema 1 is the Phase 5C.2A metadata-only execution store. Strict
// execution uses schema 2 in a service-owned location. These constants describe
// the pure mapping; no store is created or mutated by this package.
const (
	LegacyExecutionSchemaVersion = "1"
	StrictExecutionSchemaVersion = "2"

	legacyEvidenceSchemaVersion = "1"
)

// LegacyAttemptState is the closed set of Phase 5C.2A Attempt states.
type LegacyAttemptState string

const (
	LegacyStateAdmitted      LegacyAttemptState = "ADMITTED"
	LegacyStateClaimed       LegacyAttemptState = "CLAIMED"
	LegacyStateAborted       LegacyAttemptState = "ABORTED"
	LegacyStateIndeterminate LegacyAttemptState = "INDETERMINATE"
)

// LegacyIntegrityStatus is the closed verification outcome supplied by the
// caller that read a legacy record or store. Empty is invalid so a zero-value
// record is never silently treated as verified. It is a structural status, not
// an independent proof of filesystem integrity.
type LegacyIntegrityStatus string

const (
	LegacyIntegrityVerified LegacyIntegrityStatus = "verified"
	LegacyIntegrityCorrupt  LegacyIntegrityStatus = "corrupt"
)

// LegacyNoLaunchProof is structured proof that no workload launch was ever
// possible for a legacy Attempt. It replaces a bare caller boolean.
type LegacyNoLaunchProof struct {
	SchemaVersion string `json:"schema_version"`
	Source        string `json:"source"`
	Digest        string `json:"digest"`
	ObservedAt    string `json:"observed_at"`
}

// LegacyLaunchObservation is structured evidence that a workload launch was
// observed for a legacy Attempt. It replaces a bare caller boolean.
type LegacyLaunchObservation struct {
	SchemaVersion string `json:"schema_version"`
	Source        string `json:"source"`
	Digest        string `json:"digest"`
	ObservedAt    string `json:"observed_at"`
}

// LegacyAmbiguityRecord is structured evidence that a legacy record cannot be
// interpreted safely. Any presence rejects the record and whole migration.
type LegacyAmbiguityRecord struct {
	SchemaVersion string `json:"schema_version"`
	Source        string `json:"source"`
	Reason        string `json:"reason"`
	Digest        string `json:"digest"`
	ObservedAt    string `json:"observed_at"`
}

// LegacyPendingTransaction is structured notice that a schema-1 transaction
// journal was present. Any presence rejects the whole migration.
type LegacyPendingTransaction struct {
	SchemaVersion   string `json:"schema_version"`
	TransactionType string `json:"transaction_type"`
	Digest          string `json:"digest"`
	ObservedAt      string `json:"observed_at"`
}

func validateLegacyEvidenceBase(name, schemaVersion, source, digest, observedAt string) error {
	if schemaVersion != legacyEvidenceSchemaVersion {
		return fmt.Errorf("strict: %s schema_version must be %q", name, legacyEvidenceSchemaVersion)
	}
	if !isSafeID(source, 1, 128) {
		return fmt.Errorf("strict: %s source is invalid", name)
	}
	if !isSHA256Hex(digest) {
		return fmt.Errorf("strict: %s digest must be a lowercase SHA-256 digest", name)
	}
	if _, err := parseRFC3339(observedAt); err != nil {
		return fmt.Errorf("strict: %s observed_at: %w", name, err)
	}
	return nil
}

func validateLegacyNoLaunchProof(p *LegacyNoLaunchProof) error {
	if p == nil {
		return errors.New("strict: legacy no-launch proof is required")
	}
	if err := validateLegacyEvidenceBase("legacy no-launch proof", p.SchemaVersion, p.Source, p.Digest, p.ObservedAt); err != nil {
		return err
	}
	return nil
}

func validateLegacyLaunchObservation(o *LegacyLaunchObservation) error {
	if o == nil {
		return errors.New("strict: legacy launch observation is required")
	}
	if err := validateLegacyEvidenceBase("legacy launch observation", o.SchemaVersion, o.Source, o.Digest, o.ObservedAt); err != nil {
		return err
	}
	return nil
}

func validateLegacyAmbiguityRecord(a *LegacyAmbiguityRecord) error {
	if a == nil {
		return errors.New("strict: legacy ambiguity record is required")
	}
	if err := validateLegacyEvidenceBase("legacy ambiguity record", a.SchemaVersion, a.Source, a.Digest, a.ObservedAt); err != nil {
		return err
	}
	if err := validateEvidenceText("legacy ambiguity reason", a.Reason, 1, 1024); err != nil {
		return err
	}
	return nil
}

func validateLegacyPendingTransaction(p *LegacyPendingTransaction) error {
	if p == nil {
		return errors.New("strict: legacy pending transaction record is required")
	}
	if err := validateLegacyEvidenceBase("legacy pending transaction", p.SchemaVersion, p.TransactionType, p.Digest, p.ObservedAt); err != nil {
		return err
	}
	return nil
}

// LegacyAttempt is a source-grounded representation of one schema-1 record.
// Launch/ambiguity state is expressed only through structured evidence records,
// never bare booleans. ABORTED without structured no-launch proof and without a
// launch observation can never be upgraded to FAILED.
type LegacyAttempt struct {
	AttemptID         string                   `json:"attempt_id"`
	State             LegacyAttemptState       `json:"state"`
	Integrity         LegacyIntegrityStatus    `json:"integrity"`
	NoLaunchProof     *LegacyNoLaunchProof     `json:"no_launch_proof,omitempty"`
	LaunchObservation *LegacyLaunchObservation `json:"launch_observation,omitempty"`
	Ambiguity         *LegacyAmbiguityRecord   `json:"ambiguity,omitempty"`
	RecordHash        string                   `json:"record_hash"`
}

// LegacyStore is the immutable input to a migration plan.
type LegacyStore struct {
	SourceSchemaVersion string                    `json:"source_schema_version"`
	Integrity           LegacyIntegrityStatus     `json:"integrity"`
	PendingTransaction  *LegacyPendingTransaction `json:"pending_transaction,omitempty"`
	Records             []LegacyAttempt           `json:"records"`
}

// MigrationMapping is one deterministic legacy-to-strict mapping.
type MigrationMapping struct {
	AttemptID        string             `json:"attempt_id"`
	SourceRecordHash string             `json:"source_record_hash"`
	LegacyState      LegacyAttemptState `json:"legacy_state"`
	CanonicalState   State              `json:"canonical_state"`
	OwnershipOnly    bool               `json:"ownership_only"`
	ProcessEvidence  bool               `json:"process_evidence"`
	RequiresCleanup  bool               `json:"requires_cleanup"`
	RequiresHalt     bool               `json:"requires_halt"`
	Reason           string             `json:"reason"`
}

// MigrationPlan is a fail-closed, non-mutating plan. When any input is
// ambiguous, corrupt or pending, PlanLegacyMigration returns an error and no
// partial plan. Source records must remain preserved for audit. Mappings are
// sorted by AttemptID so the plan digest is independent of input order.
type MigrationPlan struct {
	SourceSchemaVersion string             `json:"source_schema_version"`
	TargetSchemaVersion string             `json:"target_schema_version"`
	Mappings            []MigrationMapping `json:"mappings"`
	Atomic              bool               `json:"atomic"`
	PreserveLegacy      bool               `json:"preserve_legacy"`
}

// MapLegacyAttempt maps one validated legacy Attempt. Ownership records are
// never promoted to process evidence.
func MapLegacyAttempt(a LegacyAttempt) (MigrationMapping, error) {
	if err := ValidateAttemptID(a.AttemptID); err != nil {
		return MigrationMapping{}, fmt.Errorf("strict: legacy attempt id is invalid: %w", err)
	}
	if !isSHA256Hex(a.RecordHash) {
		return MigrationMapping{}, errors.New("strict: legacy record_hash must be a lowercase SHA-256 digest")
	}
	switch a.Integrity {
	case LegacyIntegrityVerified:
	case LegacyIntegrityCorrupt:
		return MigrationMapping{}, errors.New("strict: corrupt legacy record rejected")
	default:
		return MigrationMapping{}, fmt.Errorf("strict: legacy record integrity status %q is not verified", a.Integrity)
	}
	if a.Ambiguity != nil {
		if err := validateLegacyAmbiguityRecord(a.Ambiguity); err != nil {
			return MigrationMapping{}, err
		}
		return MigrationMapping{}, errors.New("strict: ambiguous legacy record rejected")
	}
	if a.NoLaunchProof != nil && a.LaunchObservation != nil {
		return MigrationMapping{}, errors.New("strict: legacy no-launch proof contradicts launch observation")
	}
	if a.State != LegacyStateAborted && (a.NoLaunchProof != nil || a.LaunchObservation != nil) {
		return MigrationMapping{}, errors.New("strict: launch/no-launch evidence is only valid for legacy ABORTED records")
	}
	if a.NoLaunchProof != nil {
		if err := validateLegacyNoLaunchProof(a.NoLaunchProof); err != nil {
			return MigrationMapping{}, err
		}
	}
	if a.LaunchObservation != nil {
		if err := validateLegacyLaunchObservation(a.LaunchObservation); err != nil {
			return MigrationMapping{}, err
		}
	}
	m := MigrationMapping{
		AttemptID: a.AttemptID, SourceRecordHash: a.RecordHash, LegacyState: a.State,
		ProcessEvidence: false, OwnershipOnly: false,
	}
	switch a.State {
	case LegacyStateAdmitted:
		m.CanonicalState = StateAdmitted
		m.Reason = "logical admission only; no process intent or evidence"
	case LegacyStateClaimed:
		m.CanonicalState = StateClaimed
		m.OwnershipOnly = true
		m.Reason = "ownership/fencing state only; CLAIMED is never process or unit evidence"
	case LegacyStateAborted:
		if a.NoLaunchProof != nil && a.LaunchObservation == nil {
			m.CanonicalState = StateFailed
			m.RequiresCleanup = true
			m.Reason = "ABORTED mapped to FAILED only because structured proof establishes no launch"
		} else {
			m.CanonicalState = StateIndeterminate
			m.RequiresHalt = true
			m.RequiresCleanup = true
			m.Reason = "ABORTED without structured proven no-launch maps to INDETERMINATE, then HALTED; never guessed as FAILED"
		}
	case LegacyStateIndeterminate:
		m.CanonicalState = StateHalted
		m.RequiresHalt = true
		m.RequiresCleanup = true
		m.Reason = "legacy INDETERMINATE maps to terminal HALTED and cannot be cleared"
	default:
		return MigrationMapping{}, fmt.Errorf("strict: unknown legacy attempt state %q", a.State)
	}
	return m, nil
}

// PlanLegacyMigration validates the whole store and returns an all-or-nothing
// plan. Corrupt, ambiguous or pending source state rejects the entire migration
// and preserves the source. Downgrades, same-version migration and unversioned
// schemas are rejected.
func PlanLegacyMigration(store LegacyStore, targetSchemaVersion string) (MigrationPlan, error) {
	if store.SourceSchemaVersion == "" {
		return MigrationPlan{}, errors.New("strict: legacy source schema version is required")
	}
	switch store.Integrity {
	case LegacyIntegrityVerified:
	case LegacyIntegrityCorrupt:
		return MigrationPlan{}, errors.New("strict: corrupt legacy store rejected and preserved")
	default:
		return MigrationPlan{}, fmt.Errorf("strict: legacy store integrity status %q is not verified", store.Integrity)
	}
	if store.PendingTransaction != nil {
		if err := validateLegacyPendingTransaction(store.PendingTransaction); err != nil {
			return MigrationPlan{}, fmt.Errorf("strict: invalid pending transaction record: %w", err)
		}
		return MigrationPlan{}, errors.New("strict: legacy store has a pending transaction; rejected and preserved")
	}
	src, err := strconv.ParseUint(store.SourceSchemaVersion, 10, 64)
	if err != nil || src == 0 || strconv.FormatUint(src, 10) != store.SourceSchemaVersion {
		return MigrationPlan{}, errors.New("strict: legacy source schema version must be a canonical positive decimal integer")
	}
	dst, err := strconv.ParseUint(targetSchemaVersion, 10, 64)
	if err != nil || dst == 0 || strconv.FormatUint(dst, 10) != targetSchemaVersion {
		return MigrationPlan{}, errors.New("strict: target schema version must be a canonical positive decimal integer")
	}
	if targetSchemaVersion != StrictExecutionSchemaVersion {
		return MigrationPlan{}, fmt.Errorf("strict: target schema version must be %s", StrictExecutionSchemaVersion)
	}
	if dst <= src {
		return MigrationPlan{}, errors.New("strict: migration target must be strictly greater than source; rollback and same-version migration are forbidden")
	}
	plan := MigrationPlan{
		SourceSchemaVersion: store.SourceSchemaVersion,
		TargetSchemaVersion: targetSchemaVersion,
		Atomic:              true,
		PreserveLegacy:      true,
	}
	seen := make(map[string]bool, len(store.Records))
	for _, rec := range store.Records {
		if seen[rec.AttemptID] {
			return MigrationPlan{}, fmt.Errorf("strict: duplicate legacy attempt id %q", rec.AttemptID)
		}
		seen[rec.AttemptID] = true
		mapping, err := MapLegacyAttempt(rec)
		if err != nil {
			return MigrationPlan{}, fmt.Errorf("strict: legacy attempt %q: %w", rec.AttemptID, err)
		}
		plan.Mappings = append(plan.Mappings, mapping)
	}
	sort.Slice(plan.Mappings, func(i, j int) bool {
		return plan.Mappings[i].AttemptID < plan.Mappings[j].AttemptID
	})
	return plan, nil
}

// Validate checks the structural invariants of a produced migration plan.
func (p MigrationPlan) Validate() error {
	if p.SourceSchemaVersion == "" {
		return errors.New("strict: migration plan source schema version is required")
	}
	src, err := strconv.ParseUint(p.SourceSchemaVersion, 10, 64)
	if err != nil || src == 0 || strconv.FormatUint(src, 10) != p.SourceSchemaVersion {
		return errors.New("strict: migration plan source schema version must be a canonical positive decimal integer")
	}
	if p.TargetSchemaVersion != StrictExecutionSchemaVersion {
		return fmt.Errorf("strict: migration plan target schema version must be %s", StrictExecutionSchemaVersion)
	}
	if src >= 2 {
		return errors.New("strict: migration plan target must be greater than source")
	}
	if !p.Atomic || !p.PreserveLegacy {
		return errors.New("strict: migration plan must be atomic and preserve legacy records")
	}
	for i, m := range p.Mappings {
		if err := ValidateAttemptID(m.AttemptID); err != nil {
			return fmt.Errorf("strict: migration mapping %d attempt id: %w", i, err)
		}
		if !isSHA256Hex(m.SourceRecordHash) {
			return fmt.Errorf("strict: migration mapping %d source_record_hash must be a lowercase SHA-256 digest", i)
		}
		if !IsKnownState(m.CanonicalState) {
			return fmt.Errorf("strict: migration mapping %d canonical state %q is unknown", i, m.CanonicalState)
		}
		if m.ProcessEvidence {
			return fmt.Errorf("strict: migration mapping %d must never claim process evidence", i)
		}
		switch m.LegacyState {
		case LegacyStateAdmitted:
			if m.CanonicalState != StateAdmitted || m.OwnershipOnly || m.RequiresCleanup || m.RequiresHalt {
				return fmt.Errorf("strict: migration mapping %d has inconsistent ADMITTED semantics", i)
			}
		case LegacyStateClaimed:
			if m.CanonicalState != StateClaimed || !m.OwnershipOnly || m.RequiresCleanup || m.RequiresHalt {
				return fmt.Errorf("strict: migration mapping %d must map CLAIMED to ownership-only CLAIMED", i)
			}
		case LegacyStateAborted:
			validProven := m.CanonicalState == StateFailed && !m.OwnershipOnly && m.RequiresCleanup && !m.RequiresHalt
			validUnproven := m.CanonicalState == StateIndeterminate && !m.OwnershipOnly && m.RequiresCleanup && m.RequiresHalt
			if !validProven && !validUnproven {
				return fmt.Errorf("strict: migration mapping %d has inconsistent ABORTED semantics", i)
			}
		case LegacyStateIndeterminate:
			if m.CanonicalState != StateHalted || m.OwnershipOnly || !m.RequiresCleanup || !m.RequiresHalt {
				return fmt.Errorf("strict: migration mapping %d must map INDETERMINATE to HALTED requiring halt and cleanup", i)
			}
		default:
			return fmt.Errorf("strict: migration mapping %d has unknown legacy state %q", i, m.LegacyState)
		}
		if m.Reason == "" || !hasOnlyPrintable(m.Reason) {
			return fmt.Errorf("strict: migration mapping %d reason is invalid", i)
		}
		if i > 0 && p.Mappings[i-1].AttemptID >= m.AttemptID {
			return errors.New("strict: migration mappings must be strictly sorted by unique attempt id")
		}
	}
	return nil
}

// Digest returns a domain-separated canonical digest binding the complete plan,
// including source record hashes. Future store implementation can use it as an
// idempotency/binding value; this package performs no store write.
func (p MigrationPlan) Digest() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	canonical := p
	if canonical.Mappings == nil {
		canonical.Mappings = []MigrationMapping{}
	}
	payload, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("strict: migration plan encoding: %w", err)
	}
	h := sha256.New()
	h.Write([]byte("apex.strict.migration.plan.v1\n"))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil)), nil
}
