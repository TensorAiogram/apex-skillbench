package strict

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

const evidenceSchemaVersion = "1"

// QuiescenceExpectation is the exact identity a quiescence proof must match.
// ApprovedWriteRevocationOwner must name an authority that has actually been
// established; this package does not invent or supply such an owner.
type QuiescenceExpectation struct {
	Phase                        string
	AttemptID                    string
	Unit                         UnitIdentity
	InvocationID                 string
	ControlGroupPath             string
	ApprovedWriteRevocationOwner string
}

// NewQuiescenceExpectation derives the exact expectation, including the
// deterministic cgroup path, from validated identity fields.
func NewQuiescenceExpectation(attemptID string, unit UnitIdentity, invocationID, approvedRevocationOwner string) (QuiescenceExpectation, error) {
	e := QuiescenceExpectation{
		Phase: unit.Phase, AttemptID: attemptID, Unit: unit,
		InvocationID: invocationID, ApprovedWriteRevocationOwner: approvedRevocationOwner,
	}
	cg, err := unit.ExpectedCgroupPath()
	if err != nil {
		return QuiescenceExpectation{}, err
	}
	e.ControlGroupPath = cg
	if err := e.Validate(); err != nil {
		return QuiescenceExpectation{}, err
	}
	return e, nil
}

// Validate checks the expectation itself before evidence is compared to it.
func (e QuiescenceExpectation) Validate() error {
	if err := e.Unit.Validate(); err != nil {
		return fmt.Errorf("strict: expectation unit: %w", err)
	}
	if e.Phase != e.Unit.Phase {
		return errors.New("strict: expectation phase does not match unit phase")
	}
	if err := ValidateAttemptID(e.AttemptID); err != nil {
		return errors.New("strict: expectation attempt id is invalid")
	}
	if err := ValidateInvocationID(e.InvocationID); err != nil {
		return errors.New("strict: expectation invocation id must be 16..128 lowercase hex")
	}
	expectedCG, err := e.Unit.ExpectedCgroupPath()
	if err != nil {
		return err
	}
	if e.ControlGroupPath != expectedCG {
		return errors.New("strict: expectation control group path does not match deterministic identity")
	}
	if !validOwnerName(e.ApprovedWriteRevocationOwner) {
		return errors.New("strict: an approved write-revocation owner must be named")
	}
	return nil
}

func validOwnerName(s string) bool {
	if s == "" || len(s) > 128 || strings.Contains(s, "..") {
		return false
	}
	// Approved revocation owners are single ASCII authority tokens. This is a
	// grammar check only; it does not establish that the named owner exists or
	// actually revoked write authority.
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '.', c == '_', c == '-', c == ':', c == '@':
		default:
			return false
		}
	}
	return true
}

// Clone returns a deep copy that does not share the CgroupEventsPopulated
// pointer with the receiver.
func (ev QuiescenceEvidence) Clone() QuiescenceEvidence {
	out := ev
	if ev.CgroupEventsPopulated != nil {
		v := *ev.CgroupEventsPopulated
		out.CgroupEventsPopulated = &v
	}
	return out
}

// QuiescenceEvidence is the proof that no workload or evaluator process can
// still run or write. Stop acknowledgement alone is not evidence.
type QuiescenceEvidence struct {
	SchemaVersion         string `json:"schema_version"`
	Phase                 string `json:"phase"`
	AttemptID             string `json:"attempt_id"`
	SlotID                string `json:"slot_id"`
	UnitName              string `json:"unit_name"`
	SliceName             string `json:"slice_name"`
	InvocationID          string `json:"invocation_id"`
	ControlGroupPath      string `json:"control_group_path"`
	BootID                string `json:"boot_id"`
	FencingGeneration     uint64 `json:"fencing_generation"`
	CgroupEventsPopulated *bool  `json:"cgroup_events_populated"`
	ScopePopulated        bool   `json:"scope_populated"`
	LiveProcessCount      int    `json:"live_process_count"`
	PendingStart          bool   `json:"pending_start"`
	PendingStop           bool   `json:"pending_stop"`
	WriteAuthorityRevoked bool   `json:"write_authority_revoked"`
	WriteRevocationOwner  string `json:"write_revocation_owner"`
	ObservationSource     string `json:"observation_source"`
	ObservedAt            string `json:"observed_at"`
}

// ValidateQuiescenceEvidence verifies exact identity, complete drain,
// cgroup.events populated=0, zero live processes, no pending jobs and revoked
// workload write authority. Timeout elapsed or stop acknowledgement are not
// accepted substitutes.
func ValidateQuiescenceEvidence(ev *QuiescenceEvidence, expected QuiescenceExpectation) error {
	if err := expected.Validate(); err != nil {
		return fmt.Errorf("strict: quiescence expectation invalid: %w", err)
	}
	if ev == nil {
		return errors.New("strict: quiescence evidence is required")
	}
	if ev.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: quiescence schema_version must be %q", evidenceSchemaVersion)
	}
	serviceName, err := expected.Unit.ServiceName()
	if err != nil {
		return err
	}
	sliceName, err := expected.Unit.SliceName()
	if err != nil {
		return err
	}
	if ev.Phase != expected.Phase || ev.AttemptID != expected.AttemptID ||
		ev.SlotID != expected.Unit.SlotID ||
		ev.UnitName != serviceName || ev.SliceName != sliceName ||
		ev.InvocationID != expected.InvocationID ||
		ev.ControlGroupPath != expected.ControlGroupPath ||
		ev.BootID != expected.Unit.BootID ||
		ev.FencingGeneration != expected.Unit.FencingGeneration {
		return errors.New("strict: quiescence evidence identity does not match exact expectation")
	}
	if ev.CgroupEventsPopulated == nil {
		return errors.New("strict: cgroup.events populated observation is missing")
	}
	if *ev.CgroupEventsPopulated || ev.ScopePopulated {
		return errors.New("strict: cgroup scope is still populated")
	}
	if ev.LiveProcessCount < 0 {
		return errors.New("strict: quiescence evidence live_process_count must be non-negative")
	}
	if ev.LiveProcessCount != 0 {
		return fmt.Errorf("strict: %d live processes remain in scope", ev.LiveProcessCount)
	}
	if ev.PendingStart || ev.PendingStop {
		return errors.New("strict: pending start/stop jobs contradict quiescence")
	}
	if !ev.WriteAuthorityRevoked {
		return errors.New("strict: workload write authority is not revoked")
	}
	if ev.WriteRevocationOwner != expected.ApprovedWriteRevocationOwner {
		return errors.New("strict: write-revocation owner does not match approved owner")
	}
	if !isSafeID(ev.ObservationSource, 1, 128) {
		return errors.New("strict: observation source is invalid")
	}
	if _, err := parseRFC3339(ev.ObservedAt); err != nil {
		return fmt.Errorf("strict: observed_at: %w", err)
	}
	return nil
}

func validateEvidenceText(name, s string, minLen, maxLen int) error {
	if len(s) < minLen || len(s) > maxLen || !hasOnlyPrintable(s) || strings.TrimSpace(s) == "" {
		return fmt.Errorf("strict: %s must be printable nonblank text between %d and %d bytes", name, minLen, maxLen)
	}
	return nil
}

func validateWorkloadIdentity(attemptID string, unit UnitIdentity) error {
	if err := ValidateAttemptID(attemptID); err != nil {
		return fmt.Errorf("attempt id: %w", err)
	}
	if err := unit.Validate(); err != nil {
		return fmt.Errorf("strict: unit identity: %w", err)
	}
	if unit.Phase != PhaseWorkload {
		return errors.New("strict: identity must be phase-tagged workload")
	}
	return nil
}

// NoCreateProof is the structured durable proof that no unit was created. A
// bare caller boolean is never accepted in its place.
type NoCreateProof struct {
	SchemaVersion  string       `json:"schema_version"`
	AttemptID      string       `json:"attempt_id"`
	Unit           UnitIdentity `json:"unit"`
	Reason         string       `json:"reason"`
	EvidenceSource string       `json:"evidence_source"`
	ObservedAt     string       `json:"observed_at"`
}

// ValidateNoCreateProof checks the exact structural fields of a no-create proof.
func ValidateNoCreateProof(p *NoCreateProof) error {
	if p == nil {
		return errors.New("strict: no-create proof is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: no-create proof schema_version must be %q", evidenceSchemaVersion)
	}
	if err := validateWorkloadIdentity(p.AttemptID, p.Unit); err != nil {
		return fmt.Errorf("strict: no-create proof: %w", err)
	}
	if err := validateEvidenceText("no-create reason", p.Reason, 1, 1024); err != nil {
		return err
	}
	if !isSafeID(p.EvidenceSource, 1, 128) {
		return errors.New("strict: no-create evidence_source is invalid")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: no-create observed_at: %w", err)
	}
	return nil
}

// StopIntentEvidence records the authorized stop reason and bounded policy
// identity. Authorization to act on it remains a runtime privilege not present
// in this package.
type StopIntentEvidence struct {
	SchemaVersion  string       `json:"schema_version"`
	AttemptID      string       `json:"attempt_id"`
	Unit           UnitIdentity `json:"unit"`
	Reason         StopReason   `json:"reason"`
	PolicyHash     string       `json:"policy_hash"`
	DecisionSource string       `json:"decision_source"`
	ObservedAt     string       `json:"observed_at"`
}

// ValidateStopIntentEvidence validates a stop intent record.
func ValidateStopIntentEvidence(p *StopIntentEvidence) error {
	if p == nil {
		return errors.New("strict: stop intent evidence is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: stop intent schema_version must be %q", evidenceSchemaVersion)
	}
	if err := validateWorkloadIdentity(p.AttemptID, p.Unit); err != nil {
		return fmt.Errorf("strict: stop intent: %w", err)
	}
	if !isKnownStopReason(p.Reason) || p.Reason == StopReasonNone {
		return errors.New("strict: stop intent reason must be timeout, cancel or manual")
	}
	if !isSHA256Hex(p.PolicyHash) {
		return errors.New("strict: stop intent policy_hash must be a lowercase SHA-256 digest")
	}
	if !isSafeID(p.DecisionSource, 1, 128) {
		return errors.New("strict: stop intent decision_source is invalid")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: stop intent observed_at: %w", err)
	}
	return nil
}

// TerminalEvidence records a terminal result commitment for an attempt. The
// terminal state must equal the lifecycle transition target.
type TerminalEvidence struct {
	SchemaVersion  string       `json:"schema_version"`
	AttemptID      string       `json:"attempt_id"`
	Unit           UnitIdentity `json:"unit"`
	TerminalState  State        `json:"terminal_state"`
	EvidenceSource string       `json:"evidence_source"`
	EvidenceDigest string       `json:"evidence_digest"`
	ObservedAt     string       `json:"observed_at"`
}

// ValidateTerminalEvidence checks a terminal evidence record.
func ValidateTerminalEvidence(p *TerminalEvidence) error {
	if p == nil {
		return errors.New("strict: terminal evidence is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: terminal evidence schema_version must be %q", evidenceSchemaVersion)
	}
	if err := validateWorkloadIdentity(p.AttemptID, p.Unit); err != nil {
		return fmt.Errorf("strict: terminal evidence: %w", err)
	}
	switch p.TerminalState {
	case StateCompleted, StateFailed, StateTimedOut, StateCancelled:
	default:
		return fmt.Errorf("strict: terminal evidence state %q is not a committable result state", p.TerminalState)
	}
	if !isSafeID(p.EvidenceSource, 1, 128) {
		return errors.New("strict: terminal evidence_source is invalid")
	}
	if !isSHA256Hex(p.EvidenceDigest) {
		return errors.New("strict: terminal evidence_digest must be a lowercase SHA-256 digest")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: terminal evidence observed_at: %w", err)
	}
	return nil
}

// WorkloadFailureEvidence records a known workload failure distinct from
// evaluation outcomes.
type WorkloadFailureEvidence struct {
	SchemaVersion  string       `json:"schema_version"`
	AttemptID      string       `json:"attempt_id"`
	Unit           UnitIdentity `json:"unit"`
	Reason         string       `json:"reason"`
	EvidenceSource string       `json:"evidence_source"`
	EvidenceDigest string       `json:"evidence_digest"`
	ObservedAt     string       `json:"observed_at"`
}

// ValidateWorkloadFailureEvidence checks workload failure evidence.
func ValidateWorkloadFailureEvidence(p *WorkloadFailureEvidence) error {
	if p == nil {
		return errors.New("strict: workload failure evidence is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: workload failure schema_version must be %q", evidenceSchemaVersion)
	}
	if err := validateWorkloadIdentity(p.AttemptID, p.Unit); err != nil {
		return fmt.Errorf("strict: workload failure: %w", err)
	}
	if err := validateEvidenceText("workload failure reason", p.Reason, 1, 1024); err != nil {
		return err
	}
	if !isSafeID(p.EvidenceSource, 1, 128) {
		return errors.New("strict: workload failure evidence_source is invalid")
	}
	if !isSHA256Hex(p.EvidenceDigest) {
		return errors.New("strict: workload failure evidence_digest must be a lowercase SHA-256 digest")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: workload failure observed_at: %w", err)
	}
	return nil
}

// EvaluationRequirementEvidence records a policy decision about whether an
// attempt requires evaluation. It is a structured record, never a bare flag.
type EvaluationRequirementEvidence struct {
	SchemaVersion      string       `json:"schema_version"`
	AttemptID          string       `json:"attempt_id"`
	Unit               UnitIdentity `json:"unit"`
	PolicyHash         string       `json:"policy_hash"`
	EvaluationRequired bool         `json:"evaluation_required"`
	DecisionSource     string       `json:"decision_source"`
	ObservedAt         string       `json:"observed_at"`
}

// ValidateEvaluationRequirementEvidence checks an evaluation requirement record.
func ValidateEvaluationRequirementEvidence(p *EvaluationRequirementEvidence) error {
	if p == nil {
		return errors.New("strict: evaluation requirement evidence is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: evaluation requirement schema_version must be %q", evidenceSchemaVersion)
	}
	if err := validateWorkloadIdentity(p.AttemptID, p.Unit); err != nil {
		return fmt.Errorf("strict: evaluation requirement: %w", err)
	}
	if !isSHA256Hex(p.PolicyHash) {
		return errors.New("strict: evaluation requirement policy_hash must be a lowercase SHA-256 digest")
	}
	if !isSafeID(p.DecisionSource, 1, 128) {
		return errors.New("strict: evaluation requirement decision_source is invalid")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: evaluation requirement observed_at: %w", err)
	}
	return nil
}

// EvaluationEvidence records the trusted post-quiescence evaluation outcome.
// It binds the exact published snapshot root hash and manifest digest that was
// evaluated. TrustClass is closed; callers may not represent a submission
// artifact as trusted_harness.
type EvaluationEvidence struct {
	SchemaVersion          string            `json:"schema_version"`
	AttemptID              string            `json:"attempt_id"`
	Unit                   UnitIdentity      `json:"unit"`
	SnapshotRootHash       string            `json:"snapshot_root_hash"`
	SnapshotManifestDigest string            `json:"snapshot_manifest_digest"`
	Outcome                EvaluationOutcome `json:"outcome"`
	TrustClass             TrustClass        `json:"trust_class"`
	ResultDigest           string            `json:"result_digest"`
	EvidenceSource         string            `json:"evidence_source"`
	ObservedAt             string            `json:"observed_at"`
}

// ValidateEvaluationEvidence checks evaluator phase identity, published
// snapshot binding, outcome and trust class structure.
func ValidateEvaluationEvidence(p *EvaluationEvidence) error {
	if p == nil {
		return errors.New("strict: evaluation evidence is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: evaluation evidence schema_version must be %q", evidenceSchemaVersion)
	}
	if err := ValidateAttemptID(p.AttemptID); err != nil {
		return fmt.Errorf("strict: evaluation evidence attempt id: %w", err)
	}
	if err := p.Unit.Validate(); err != nil {
		return fmt.Errorf("strict: evaluation evidence unit: %w", err)
	}
	if p.Unit.Phase != PhaseEvaluator {
		return errors.New("strict: evaluation evidence must be phase-tagged evaluator")
	}
	if !isSHA256Hex(p.SnapshotRootHash) {
		return errors.New("strict: evaluation evidence snapshot_root_hash must be a lowercase SHA-256 digest")
	}
	if !isSHA256Hex(p.SnapshotManifestDigest) {
		return errors.New("strict: evaluation evidence snapshot_manifest_digest must be a lowercase SHA-256 digest")
	}
	switch p.Outcome {
	case EvaluationOutcomePassed, EvaluationOutcomeFailed, EvaluationOutcomeTimeout, EvaluationOutcomeCancelled:
	default:
		return fmt.Errorf("strict: evaluation outcome %q is invalid", p.Outcome)
	}
	if !IsKnownTrustClass(p.TrustClass) {
		return fmt.Errorf("strict: unknown evaluation trust class %q", p.TrustClass)
	}
	if !isSHA256Hex(p.ResultDigest) {
		return errors.New("strict: evaluation result_digest must be a lowercase SHA-256 digest")
	}
	if !isSafeID(p.EvidenceSource, 1, 128) {
		return errors.New("strict: evaluation evidence_source is invalid")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: evaluation observed_at: %w", err)
	}
	return nil
}

// CleanupExpectation is the exact identity a cleanup proof must match.
type CleanupExpectation struct {
	AttemptID string
	Unit      UnitIdentity
}

// Validate checks the cleanup expectation.
func (e CleanupExpectation) Validate() error {
	if err := e.Unit.Validate(); err != nil {
		return fmt.Errorf("strict: cleanup expectation unit: %w", err)
	}
	if err := ValidateAttemptID(e.AttemptID); err != nil {
		return fmt.Errorf("strict: cleanup expectation attempt id: %w", err)
	}
	return nil
}

// CleanupProof records verified cleanup or an explicit cleanup failure. A
// passing proof is required to release a slot.
type CleanupProof struct {
	SchemaVersion      string `json:"schema_version"`
	AttemptID          string `json:"attempt_id"`
	SlotID             string `json:"slot_id"`
	UnitName           string `json:"unit_name"`
	BootID             string `json:"boot_id"`
	FencingGeneration  uint64 `json:"fencing_generation"`
	Passed             bool   `json:"passed"`
	RemainingProcesses int    `json:"remaining_processes"`
	ResidueRemoved     bool   `json:"residue_removed"`
	SlotReset          bool   `json:"slot_reset"`
	EvidenceSource     string `json:"evidence_source"`
	Reason             string `json:"reason"`
	ObservedAt         string `json:"observed_at"`
}

// ValidateCleanupProof checks exact identity and release preconditions. A
// failed proof must state a printable reason and can never authorize release.
func ValidateCleanupProof(p *CleanupProof, expected CleanupExpectation) error {
	if err := expected.Validate(); err != nil {
		return fmt.Errorf("strict: cleanup expectation invalid: %w", err)
	}
	if p == nil {
		return errors.New("strict: cleanup proof is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: cleanup proof schema_version must be %q", evidenceSchemaVersion)
	}
	serviceName, err := expected.Unit.ServiceName()
	if err != nil {
		return err
	}
	if p.AttemptID != expected.AttemptID || p.SlotID != expected.Unit.SlotID ||
		p.UnitName != serviceName || p.BootID != expected.Unit.BootID ||
		p.FencingGeneration != expected.Unit.FencingGeneration {
		return errors.New("strict: cleanup proof identity does not match expectation")
	}
	if p.RemainingProcesses < 0 {
		return errors.New("strict: cleanup proof remaining_processes is negative")
	}
	if !isSafeID(p.EvidenceSource, 1, 128) {
		return errors.New("strict: cleanup proof evidence_source is invalid")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: cleanup observed_at: %w", err)
	}
	if p.Passed {
		if p.RemainingProcesses != 0 || !p.ResidueRemoved || !p.SlotReset {
			return errors.New("strict: passing cleanup proof requires zero processes, removed residue and reset slot")
		}
		if p.Reason != "" && (!hasOnlyPrintable(p.Reason) || len(p.Reason) > 1024) {
			return errors.New("strict: cleanup proof reason is invalid")
		}
	} else if strings.TrimSpace(p.Reason) == "" || !hasOnlyPrintable(p.Reason) || len(p.Reason) > 1024 {
		return errors.New("strict: failed cleanup proof requires a printable reason")
	}
	return nil
}

// SnapshotExpectation binds a snapshot manifest to one attempt identity and
// one approved write-revocation owner.
type SnapshotExpectation struct {
	Quiescence QuiescenceExpectation
}

// NewSnapshotExpectation derives a snapshot expectation from identity fields.
func NewSnapshotExpectation(attemptID string, unit UnitIdentity, invocationID, approvedRevocationOwner string) (SnapshotExpectation, error) {
	q, err := NewQuiescenceExpectation(attemptID, unit, invocationID, approvedRevocationOwner)
	if err != nil {
		return SnapshotExpectation{}, err
	}
	return SnapshotExpectation{Quiescence: q}, nil
}

// SnapshotFile describes one regular file in a staged snapshot. Symlinks and
// special files are not representable.
type SnapshotFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

// SnapshotManifest is a complete staged snapshot record. It carries content
// integrity fields only. Validating them does not establish authenticity.
type SnapshotManifest struct {
	SchemaVersion     string             `json:"schema_version"`
	AttemptID         string             `json:"attempt_id"`
	SlotID            string             `json:"slot_id"`
	UnitName          string             `json:"unit_name"`
	SliceName         string             `json:"slice_name"`
	BootID            string             `json:"boot_id"`
	FencingGeneration uint64             `json:"fencing_generation"`
	Quiescence        QuiescenceEvidence `json:"quiescence"`
	Files             []SnapshotFile     `json:"files"`
	RootHash          string             `json:"root_hash"`
}

func validateSnapshotPath(p string) error {
	if p == "" || len(p) > 4096 || !hasOnlyPrintable(p) {
		return errors.New("path is empty, too long or contains control characters")
	}
	if strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.Contains(p, "\\") {
		return errors.New("path must be a relative slash-separated path")
	}
	if path.Clean(p) != p {
		return errors.New("path is not canonical")
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("path contains an empty, dot or parent component")
		}
	}
	return nil
}

func validateSnapshotFile(f SnapshotFile) error {
	if err := validateSnapshotPath(f.Path); err != nil {
		return fmt.Errorf("strict: snapshot file %q: %w", f.Path, err)
	}
	if f.SizeBytes < 0 {
		return fmt.Errorf("strict: snapshot file %q has negative size", f.Path)
	}
	if !isSHA256Hex(f.SHA256) {
		return fmt.Errorf("strict: snapshot file %q sha256 must be lowercase SHA-256", f.Path)
	}
	return nil
}

// ComputeSnapshotRootHash returns the canonical root hash over the canonical
// sorted file list. It rejects invalid or duplicate paths.
func ComputeSnapshotRootHash(files []SnapshotFile) (string, error) {
	cp := append([]SnapshotFile(nil), files...)
	seen := make(map[string]bool, len(cp))
	for _, f := range cp {
		if err := validateSnapshotFile(f); err != nil {
			return "", err
		}
		if seen[f.Path] {
			return "", fmt.Errorf("strict: duplicate snapshot path %q", f.Path)
		}
		seen[f.Path] = true
	}
	sort.Slice(cp, func(i, j int) bool { return cp[i].Path < cp[j].Path })
	h := sha256.New()
	h.Write([]byte("apex.strict.snapshot.root.v1\n"))
	for _, f := range cp {
		h.Write([]byte(strconv.Itoa(len(f.Path))))
		h.Write([]byte(":"))
		h.Write([]byte(f.Path))
		h.Write([]byte(":"))
		h.Write([]byte(strconv.FormatInt(f.SizeBytes, 10)))
		h.Write([]byte(":"))
		h.Write([]byte(f.SHA256))
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ValidateSnapshotManifest checks structure, exact identity, quiescence proof,
// sorted unique regular-file entries and the canonical root hash. It does not
// read any file and does not establish authenticity.
func ValidateSnapshotManifest(m *SnapshotManifest, expected SnapshotExpectation) error {
	if err := expected.Quiescence.Validate(); err != nil {
		return fmt.Errorf("strict: snapshot expectation invalid: %w", err)
	}
	if m == nil {
		return errors.New("strict: snapshot manifest is required")
	}
	if m.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: snapshot schema_version must be %q", evidenceSchemaVersion)
	}
	unit := expected.Quiescence.Unit
	serviceName, err := unit.ServiceName()
	if err != nil {
		return err
	}
	sliceName, err := unit.SliceName()
	if err != nil {
		return err
	}
	if m.AttemptID != expected.Quiescence.AttemptID || m.SlotID != unit.SlotID ||
		m.UnitName != serviceName || m.SliceName != sliceName ||
		m.BootID != unit.BootID || m.FencingGeneration != unit.FencingGeneration {
		return errors.New("strict: snapshot manifest identity does not match expectation")
	}
	if err := ValidateQuiescenceEvidence(&m.Quiescence, expected.Quiescence); err != nil {
		return fmt.Errorf("strict: snapshot quiescence invalid: %w", err)
	}
	for i := range m.Files {
		if err := validateSnapshotFile(m.Files[i]); err != nil {
			return err
		}
		if i > 0 && m.Files[i-1].Path >= m.Files[i].Path {
			return errors.New("strict: snapshot files must be strictly sorted by unique path")
		}
	}
	root, err := ComputeSnapshotRootHash(m.Files)
	if err != nil {
		return err
	}
	if m.RootHash != root {
		return errors.New("strict: snapshot root hash does not match file list")
	}
	return nil
}

// Clone returns a deep copy of the manifest including file entries and the
// pointer-bearing quiescence evidence.
func (m SnapshotManifest) Clone() SnapshotManifest {
	out := m
	out.Quiescence = m.Quiescence.Clone()
	out.Files = append([]SnapshotFile(nil), m.Files...)
	return out
}

// SnapshotPublication records the evidence owner's atomic publication of the
// exact verified manifest. It is a structural publication record; the package
// does not perform or authenticate a filesystem publication.
type SnapshotPublication struct {
	SchemaVersion     string `json:"schema_version"`
	AttemptID         string `json:"attempt_id"`
	SlotID            string `json:"slot_id"`
	UnitName          string `json:"unit_name"`
	SliceName         string `json:"slice_name"`
	BootID            string `json:"boot_id"`
	FencingGeneration uint64 `json:"fencing_generation"`
	RootHash          string `json:"root_hash"`
	ManifestDigest    string `json:"manifest_digest"`
	PublicationID     string `json:"publication_id"`
	ObservedAt        string `json:"observed_at"`
}

// ValidateSnapshotPublication checks that the publication proof binds the exact
// validated manifest digest, root hash and expectation identity.
func ValidateSnapshotPublication(p *SnapshotPublication, m *SnapshotManifest, expected SnapshotExpectation) error {
	if err := ValidateSnapshotManifest(m, expected); err != nil {
		return fmt.Errorf("strict: snapshot manifest invalid: %w", err)
	}
	if p == nil {
		return errors.New("strict: snapshot publication proof is required")
	}
	if p.SchemaVersion != evidenceSchemaVersion {
		return fmt.Errorf("strict: snapshot publication schema_version must be %q", evidenceSchemaVersion)
	}
	unit := expected.Quiescence.Unit
	serviceName, err := unit.ServiceName()
	if err != nil {
		return err
	}
	sliceName, err := unit.SliceName()
	if err != nil {
		return err
	}
	if p.AttemptID != expected.Quiescence.AttemptID || p.SlotID != unit.SlotID ||
		p.UnitName != serviceName || p.SliceName != sliceName ||
		p.BootID != unit.BootID || p.FencingGeneration != unit.FencingGeneration {
		return errors.New("strict: snapshot publication identity does not match expectation")
	}
	digest, err := m.ManifestDigest(expected)
	if err != nil {
		return err
	}
	if p.RootHash != m.RootHash {
		return errors.New("strict: snapshot publication root hash does not match verified manifest")
	}
	if p.ManifestDigest != digest {
		return errors.New("strict: snapshot publication manifest digest does not match verified manifest")
	}
	if !isSafeID(p.PublicationID, 1, 128) {
		return errors.New("strict: snapshot publication id is invalid")
	}
	if _, err := parseRFC3339(p.ObservedAt); err != nil {
		return fmt.Errorf("strict: snapshot publication observed_at: %w", err)
	}
	return nil
}

// ManifestDigest returns a canonical digest binding the full manifest,
// including identity, quiescence evidence and file root hash.
func (m SnapshotManifest) ManifestDigest(expected SnapshotExpectation) (string, error) {
	if err := ValidateSnapshotManifest(&m, expected); err != nil {
		return "", err
	}
	canonical := m
	if canonical.Files == nil {
		canonical.Files = []SnapshotFile{}
	}
	payload, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("strict: snapshot manifest encoding: %w", err)
	}
	h := sha256.New()
	h.Write([]byte("apex.strict.snapshot.manifest.v1\n"))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// AuthenticityStatus distinguishes content integrity from issuer authenticity.
type AuthenticityStatus string

const (
	// AuthenticityNotEstablished means only content hashes were checked. No
	// trust anchor, signature or external attestation was verified.
	AuthenticityNotEstablished AuthenticityStatus = "not_established"
)

// IntegrityReport is the result of content verification. Authenticity is
// always AuthenticityNotEstablished in this package.
type IntegrityReport struct {
	ContentIntegrityValid bool               `json:"content_integrity_valid"`
	FilesVerified         int                `json:"files_verified"`
	FilesTotal            int                `json:"files_total"`
	RootHash              string             `json:"root_hash"`
	ManifestDigest        string             `json:"manifest_digest"`
	Authenticity          AuthenticityStatus `json:"authenticity"`
	Limitations           []string           `json:"limitations"`
	Errors                []string           `json:"errors,omitempty"`
}

// VerifySnapshotContents verifies manifest structure and every file's size and
// SHA-256 through the supplied content callback. It never touches the
// filesystem directly. Content integrity does not prove authenticity.
func VerifySnapshotContents(m *SnapshotManifest, expected SnapshotExpectation, read func(path string) ([]byte, error)) IntegrityReport {
	report := IntegrityReport{
		RootHash:     "",
		Authenticity: AuthenticityNotEstablished,
		Limitations: []string{
			"content hashes establish content integrity only",
			"no signature, trust anchor, issuer provenance or external attestation is verified",
		},
	}
	if m != nil {
		report.RootHash = m.RootHash
		report.FilesTotal = len(m.Files)
	}
	if err := ValidateSnapshotManifest(m, expected); err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report
	}
	digest, err := m.ManifestDigest(expected)
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report
	}
	report.ManifestDigest = digest
	if read == nil {
		report.Errors = append(report.Errors, "strict: content reader callback is required")
		return report
	}
	valid := true
	for _, f := range m.Files {
		data, err := read(f.Path)
		if err != nil {
			valid = false
			report.Errors = append(report.Errors, fmt.Sprintf("%s: read failed: %v", f.Path, err))
			continue
		}
		if int64(len(data)) != f.SizeBytes {
			valid = false
			report.Errors = append(report.Errors, fmt.Sprintf("%s: size mismatch", f.Path))
			continue
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != f.SHA256 {
			valid = false
			report.Errors = append(report.Errors, fmt.Sprintf("%s: sha256 mismatch", f.Path))
			continue
		}
		report.FilesVerified++
	}
	report.ContentIntegrityValid = valid && report.FilesVerified == report.FilesTotal
	return report
}

// ValidateIntegrityReport checks that a content-integrity report is internally
// consistent with the validated manifest and expectation. It still proves only
// content integrity; authenticity remains not established.
func ValidateIntegrityReport(r *IntegrityReport, m *SnapshotManifest, expected SnapshotExpectation) error {
	if err := ValidateSnapshotManifest(m, expected); err != nil {
		return fmt.Errorf("strict: snapshot manifest invalid: %w", err)
	}
	if r == nil {
		return errors.New("strict: snapshot integrity report is required")
	}
	if !r.ContentIntegrityValid {
		return errors.New("strict: snapshot content integrity is not valid")
	}
	if r.Authenticity != AuthenticityNotEstablished {
		return errors.New("strict: unsafe snapshot authenticity status")
	}
	if len(r.Errors) != 0 {
		return errors.New("strict: snapshot integrity report contains errors")
	}
	if len(r.Limitations) == 0 {
		return errors.New("strict: snapshot integrity report must state authenticity limitations")
	}
	for i, lim := range r.Limitations {
		if err := validateEvidenceText(fmt.Sprintf("integrity report limitation %d", i), lim, 1, 1024); err != nil {
			return err
		}
	}
	digest, err := m.ManifestDigest(expected)
	if err != nil {
		return err
	}
	if r.RootHash != m.RootHash || r.ManifestDigest != digest {
		return errors.New("strict: snapshot integrity report does not match manifest digest and root hash")
	}
	if r.FilesTotal != len(m.Files) || r.FilesVerified != len(m.Files) {
		return errors.New("strict: snapshot integrity report file counts do not match manifest")
	}
	return nil
}

// RequireAuthenticatedEvidence refuses evaluation authorization until both
// content integrity and externally verified authenticity exist. This package
// provides no authenticity verifier, so it always returns an error; the method
// exists to make the trust distinction explicit and non-skippable.
func (r IntegrityReport) RequireAuthenticatedEvidence() error {
	if !r.ContentIntegrityValid {
		return errors.New("strict: snapshot content integrity is not valid")
	}
	if r.Authenticity != AuthenticityNotEstablished {
		return errors.New("strict: unsupported authenticity status")
	}
	return errors.New("strict: content integrity verified, but authenticity is not established; external trust-anchor attestation is required")
}

// TimeNowRFC3339 is a helper for tests and callers that already own a clock.
// The package itself never reads the wall clock.
func TimeNowRFC3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }
