// Package execution implements the Phase 5C.2A execution metadata store:
// immutable Attempt admission records bound to exact Phase 5B TrialPlans,
// Trial/Attempt execution state machines, a persistent OS-locked ownership
// gate with fencing generations, and a separate crash-recoverable transaction
// store. It deliberately does not execute trials, Agents, or benchmarks.
package execution

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
)

const (
	SchemaVersion            = 1
	ManifestSchemaVersion    = 1
	StateSchemaVersion       = 1
	EventSchemaVersion       = 1
	AdmissionSchemaVersion   = 1
	TransactionSchemaVersion = 1
	InventorySchemaVersion   = 1
	GateSchemaVersion        = 1

	MaxManifestBytes    = 1 << 20
	MaxAdmissionBytes   = 1 << 20
	MaxStateBytes       = 2 << 20
	MaxEventBytes       = 4 << 20
	MaxEventLineBytes   = 1 << 20
	MaxEventCount       = 10000
	MaxAttempts         = 5000
	MaxTrials           = 5000
	MaxInventoryEntries = 15000
	MaxInventoryBytes   = 32 << 20
	MaxTransactionBytes = 64 << 20
	MaxTotalStoreBytes  = 256 << 20
	MaxDetailBytes      = 1024
	ExecutionFileMode   = 0o600
)

const (
	StageClaimed = "claimed"
)

var (
	ErrNotFound              = errors.New("execution artifact not found")
	ErrCorrupt               = errors.New("corrupt execution artifact")
	ErrIncomplete            = errors.New("incomplete execution metadata")
	ErrImmutable             = errors.New("execution artifact is immutable")
	ErrLocked                = errors.New("execution metadata is locked")
	ErrInvalidTransition     = errors.New("invalid execution state transition")
	ErrIdentityMismatch      = errors.New("execution identity mismatch")
	ErrPlanMismatch          = errors.New("trial plan binding mismatch")
	ErrOwnershipMismatch     = errors.New("execution ownership mismatch")
	ErrNoMutation            = errors.New("no mutation performed")
	ErrGateActive            = errors.New("execution gate is active")
	ErrGateHalted            = errors.New("execution gate is halted")
	ErrHalted                = ErrGateHalted
	ErrRecoveryIndeterminate = errors.New("recovery committed INDETERMINATE/HALTED")
	ErrRecoveryIncomplete    = errors.New("execution recovery incomplete; metadata may be partially applied")
)

var (
	storeIDPattern       = regexp.MustCompile(`^exec-[0-9a-f]{16}$`)
	attemptIDPattern     = regexp.MustCompile(`^attempt-[0-9a-f]{16}$`)
	transactionIDPattern = regexp.MustCompile(`^txn-[0-9a-f]{16}$`)
	ownerTokenPattern    = regexp.MustCompile(`^owner-[0-9a-f]{64}$`)
	sessionIDPattern     = regexp.MustCompile(`^session-[0-9a-f]{32}$`)
	digestPattern        = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type GateStatus string

const (
	GateIdle   GateStatus = "IDLE"
	GateActive GateStatus = "ACTIVE"
	GateHalted GateStatus = "HALTED"
)

func ValidGateStatus(s GateStatus) bool {
	switch s {
	case GateIdle, GateActive, GateHalted:
		return true
	default:
		return false
	}
}

func ValidGateTransition(from, to GateStatus) bool {
	switch from {
	case GateIdle:
		return to == GateActive || to == GateHalted
	case GateActive:
		return to == GateIdle || to == GateHalted
	case GateHalted:
		return false
	default:
		return false
	}
}

type AttemptState string

const (
	AttemptAdmitted      AttemptState = "ADMITTED"
	AttemptClaimed       AttemptState = "CLAIMED"
	AttemptAborted       AttemptState = "ABORTED"
	AttemptIndeterminate AttemptState = "INDETERMINATE"
)

func ValidAttemptState(s AttemptState) bool {
	switch s {
	case AttemptAdmitted, AttemptClaimed, AttemptAborted, AttemptIndeterminate:
		return true
	default:
		return false
	}
}

func ValidAttemptTransition(from, to AttemptState) bool {
	switch from {
	case AttemptAdmitted:
		return to == AttemptClaimed || to == AttemptAborted || to == AttemptIndeterminate
	case AttemptClaimed:
		return to == AttemptAborted || to == AttemptIndeterminate
	case AttemptAborted, AttemptIndeterminate:
		return false
	default:
		return false
	}
}

type TrialState string

const (
	TrialPending       TrialState = "PENDING"
	TrialClaimed       TrialState = "CLAIMED"
	TrialRetryable     TrialState = "RETRYABLE"
	TrialIndeterminate TrialState = "INDETERMINATE"
)

func ValidTrialState(s TrialState) bool {
	switch s {
	case TrialPending, TrialClaimed, TrialRetryable, TrialIndeterminate:
		return true
	default:
		return false
	}
}

func ValidTrialTransition(from, to TrialState) bool {
	switch from {
	case TrialPending:
		return to == TrialClaimed
	case TrialClaimed:
		return to == TrialRetryable || to == TrialIndeterminate
	case TrialRetryable:
		return to == TrialClaimed || to == TrialIndeterminate
	case TrialIndeterminate:
		return false
	default:
		return false
	}
}

var validEventNames = map[string]bool{
	"attempt_admitted":      true,
	"attempt_claimed":       true,
	"attempt_aborted":       true,
	"attempt_indeterminate": true,
	"recovery_halted":       true,
}

func validateDigest(field, value string) error {
	if value == "" || !digestPattern.MatchString(value) {
		return fmt.Errorf("%w: %s must be 64 lowercase hex characters", ErrCorrupt, field)
	}
	return nil
}

func hasControl(value string) bool {
	if !utf8.ValidString(value) {
		return true
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validIdentifier(id string) bool {
	return experiment.ValidateIdentifier(id) == nil
}

func validAttemptID(id string) bool {
	return attemptIDPattern.MatchString(id)
}

func validStoreID(id string) bool {
	return storeIDPattern.MatchString(id)
}

func validTransactionID(id string) bool {
	return transactionIDPattern.MatchString(id)
}

func marshalJSON(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func sha256Bytes(data []byte) string {
	return experimentSHA256(data)
}

// experimentSHA256 is split out so model helpers remain easy to audit.
func experimentSHA256(data []byte) string {
	sum := sha256Sum(data)
	return hex.EncodeToString(sum[:])
}

func canonicalHash(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return sha256Bytes(data), nil
}

func utcTimestamp(now func() time.Time, floor time.Time) time.Time {
	var t time.Time
	if now == nil {
		t = time.Now().UTC()
	} else {
		t = now().UTC()
	}
	if !floor.IsZero() && t.Before(floor.UTC()) {
		return floor.UTC()
	}
	return t
}

// ExecutionManifest is the immutable execution-store identity bound to the
// immutable Phase 5B experiment manifest and canonical trial plan set.
type ExecutionManifest struct {
	SchemaVersion          int       `json:"schema_version"`
	StoreID                string    `json:"store_id"`
	ExperimentID           string    `json:"experiment_id"`
	ExperimentManifestHash string    `json:"experiment_manifest_hash"`
	PlanHash               string    `json:"plan_hash"`
	CreatedAt              time.Time `json:"created_at"`
	ManifestHash           string    `json:"manifest_hash"`
}

func (m *ExecutionManifest) Validate() error {
	if m == nil || m.SchemaVersion != ManifestSchemaVersion {
		return ErrCorrupt
	}
	if !validStoreID(m.StoreID) || !validIdentifier(m.ExperimentID) {
		return ErrCorrupt
	}
	if err := validateDigest("experiment_manifest_hash", m.ExperimentManifestHash); err != nil {
		return err
	}
	if err := validateDigest("plan_hash", m.PlanHash); err != nil {
		return err
	}
	if m.CreatedAt.IsZero() {
		return ErrCorrupt
	}
	if err := validateDigest("manifest_hash", m.ManifestHash); err != nil {
		return err
	}
	copyManifest := *m
	copyManifest.ManifestHash = ""
	hash, err := canonicalHash(copyManifest)
	if err != nil || hash != m.ManifestHash {
		return ErrCorrupt
	}
	return nil
}

func (m *ExecutionManifest) SetHash() error {
	m.ManifestHash = ""
	hash, err := canonicalHash(*m)
	if err != nil {
		return err
	}
	m.ManifestHash = hash
	return nil
}

// AttemptAdmission is an immutable admission record bound to one exact
// Phase 5B TrialPlan. PairID is only an optional immutable reference copied
// from the trial plan; no pair or lease state is stored.
type AttemptAdmission struct {
	SchemaVersion          int                  `json:"schema_version"`
	AttemptID              string               `json:"attempt_id"`
	AttemptNumber          int                  `json:"attempt_number"`
	ExperimentID           string               `json:"experiment_id"`
	ExperimentManifestHash string               `json:"experiment_manifest_hash"`
	PlanHash               string               `json:"plan_hash"`
	TrialID                string               `json:"trial_id"`
	PairID                 string               `json:"pair_id,omitempty"`
	TrialPlan              experiment.TrialPlan `json:"trial_plan"`
	TrialPlanHash          string               `json:"trial_plan_hash"`
	AdmittedAt             time.Time            `json:"admitted_at"`
	AdmissionHash          string               `json:"admission_hash"`
}

func (a *AttemptAdmission) Validate() error {
	if a == nil || a.SchemaVersion != AdmissionSchemaVersion {
		return ErrCorrupt
	}
	if !validAttemptID(a.AttemptID) || a.AttemptNumber < 1 {
		return ErrCorrupt
	}
	if !validIdentifier(a.ExperimentID) || !validIdentifier(a.TrialID) {
		return ErrCorrupt
	}
	if err := validateDigest("experiment_manifest_hash", a.ExperimentManifestHash); err != nil {
		return err
	}
	if err := validateDigest("plan_hash", a.PlanHash); err != nil {
		return err
	}
	if a.PairID != "" && !validIdentifier(a.PairID) {
		return ErrCorrupt
	}
	if err := validateTrialPlanRecord(&a.TrialPlan); err != nil {
		return err
	}
	if a.TrialPlan.TrialID != a.TrialID || a.TrialPlan.ExperimentID != a.ExperimentID ||
		a.TrialPlan.ExperimentHash != a.ExperimentManifestHash {
		return ErrCorrupt
	}
	if a.PairID != a.TrialPlan.PairID {
		return ErrCorrupt
	}
	trialPlanHash, err := canonicalHash(a.TrialPlan)
	if err != nil || trialPlanHash != a.TrialPlanHash {
		return ErrCorrupt
	}
	if err := validateDigest("trial_plan_hash", a.TrialPlanHash); err != nil {
		return err
	}
	if a.AdmittedAt.IsZero() {
		return ErrCorrupt
	}
	if err := validateDigest("admission_hash", a.AdmissionHash); err != nil {
		return err
	}
	copyAdmission := *a
	copyAdmission.AdmissionHash = ""
	hash, err := canonicalHash(copyAdmission)
	if err != nil || hash != a.AdmissionHash {
		return ErrCorrupt
	}
	return nil
}

func (a *AttemptAdmission) SetHash() error {
	a.AdmissionHash = ""
	hash, err := canonicalHash(*a)
	if err != nil {
		return err
	}
	a.AdmissionHash = hash
	return nil
}

func validateTrialPlanRecord(p *experiment.TrialPlan) error {
	if p == nil || p.SchemaVersion != experiment.TrialPlanSchemaVersion {
		return ErrCorrupt
	}
	if !validIdentifier(p.TrialID) || !validIdentifier(p.ExperimentID) {
		return ErrCorrupt
	}
	if err := validateDigest("trial_plan.experiment_hash", p.ExperimentHash); err != nil {
		return err
	}
	if !validIdentifier(p.ConditionID) || (p.PairID != "" && !validIdentifier(p.PairID)) {
		return ErrCorrupt
	}
	if p.PairKey != "" && (hasControl(p.PairKey) || len(p.PairKey) > 1024) {
		return ErrCorrupt
	}
	if p.Repetition < 1 || p.Block < 0 || p.OriginalOrder < 0 || p.PlannedOrder < 0 {
		return ErrCorrupt
	}
	if len(p.Seed) > 512 || hasControl(p.Seed) {
		return ErrCorrupt
	}
	if err := validateDigest("condition_fingerprint", p.ConditionFingerprint); err != nil {
		return err
	}
	if err := validateDigest("plan_fingerprint", p.PlanFingerprint); err != nil {
		return err
	}
	if p.Benchmark.SuiteID == "" || p.Benchmark.TaskID == "" || hasControl(p.Benchmark.SuiteID) || hasControl(p.Benchmark.TaskID) {
		return ErrCorrupt
	}
	if err := validateDigest("benchmark.suite_hash", p.Benchmark.SuiteHash); err != nil {
		return err
	}
	if err := validateDigest("benchmark.task_definition_hash", p.Benchmark.TaskDefinitionHash); err != nil {
		return err
	}
	if err := validateDigest("benchmark.fixture_manifest_hash", p.Benchmark.FixtureManifestHash); err != nil {
		return err
	}
	return nil
}

// GateState is the persistent execution ownership gate. ACTIVE carries a
// random owner token, monotonic fencing generation, session ID, current
// attempt, and stage. HALTED is terminal and cannot be cleared.
type GateState struct {
	SchemaVersion     int        `json:"schema_version"`
	Status            GateStatus `json:"status"`
	FencingGeneration int64      `json:"fencing_generation"`
	OwnerToken        string     `json:"owner_token,omitempty"`
	SessionID         string     `json:"session_id,omitempty"`
	AttemptID         string     `json:"attempt_id,omitempty"`
	TrialID           string     `json:"trial_id,omitempty"`
	Stage             string     `json:"stage,omitempty"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (g *GateState) Validate() error {
	if g == nil || g.SchemaVersion != GateSchemaVersion {
		return ErrCorrupt
	}
	if !ValidGateStatus(g.Status) || g.FencingGeneration < 0 || g.UpdatedAt.IsZero() {
		return ErrCorrupt
	}
	switch g.Status {
	case GateIdle, GateHalted:
		if g.OwnerToken != "" || g.SessionID != "" || g.AttemptID != "" || g.TrialID != "" || g.Stage != "" {
			return ErrCorrupt
		}
	case GateActive:
		if g.FencingGeneration < 1 || !ownerTokenPattern.MatchString(g.OwnerToken) ||
			!sessionIDPattern.MatchString(g.SessionID) || !validAttemptID(g.AttemptID) ||
			!validIdentifier(g.TrialID) || g.Stage != StageClaimed {
			return ErrCorrupt
		}
	}
	return nil
}

type AttemptExecutionState struct {
	AttemptID     string       `json:"attempt_id"`
	TrialID       string       `json:"trial_id"`
	AttemptNumber int          `json:"attempt_number"`
	AdmissionHash string       `json:"admission_hash"`
	State         AttemptState `json:"state"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

func (a *AttemptExecutionState) Validate() error {
	if a == nil || !validAttemptID(a.AttemptID) || !validIdentifier(a.TrialID) || a.AttemptNumber < 1 {
		return ErrCorrupt
	}
	if err := validateDigest("admission_hash", a.AdmissionHash); err != nil {
		return err
	}
	if !ValidAttemptState(a.State) || a.UpdatedAt.IsZero() {
		return ErrCorrupt
	}
	return nil
}

type TrialExecutionState struct {
	TrialID          string     `json:"trial_id"`
	State            TrialState `json:"state"`
	CurrentAttemptID string     `json:"current_attempt_id,omitempty"`
	AttemptIDs       []string   `json:"attempt_ids"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

func (t *TrialExecutionState) Validate() error {
	if t == nil || !validIdentifier(t.TrialID) || !ValidTrialState(t.State) || t.UpdatedAt.IsZero() {
		return ErrCorrupt
	}
	if len(t.AttemptIDs) == 0 {
		return ErrCorrupt
	}
	seen := make(map[string]bool, len(t.AttemptIDs))
	for _, id := range t.AttemptIDs {
		if !validAttemptID(id) || seen[id] {
			return ErrCorrupt
		}
		seen[id] = true
	}
	if t.State == TrialClaimed {
		if !validAttemptID(t.CurrentAttemptID) || !seen[t.CurrentAttemptID] {
			return ErrCorrupt
		}
	} else if t.CurrentAttemptID != "" {
		return ErrCorrupt
	}
	return nil
}

type ExecutionState struct {
	SchemaVersion          int                     `json:"schema_version"`
	StoreID                string                  `json:"store_id"`
	ExperimentID           string                  `json:"experiment_id"`
	ExperimentManifestHash string                  `json:"experiment_manifest_hash"`
	PlanHash               string                  `json:"plan_hash"`
	Sequence               int64                   `json:"sequence"`
	EventPrefixCount       int                     `json:"event_prefix_count"`
	EventPrefixByteLength  int64                   `json:"event_prefix_byte_length"`
	EventPrefixHash        string                  `json:"event_prefix_hash"`
	Gate                   GateState               `json:"gate"`
	Trials                 []TrialExecutionState   `json:"trials"`
	Attempts               []AttemptExecutionState `json:"attempts"`
	UpdatedAt              time.Time               `json:"updated_at"`
	StateHash              string                  `json:"state_hash"`
}

func (s *ExecutionState) Validate() error {
	if s == nil || s.SchemaVersion != StateSchemaVersion {
		return ErrCorrupt
	}
	if !validStoreID(s.StoreID) || !validIdentifier(s.ExperimentID) {
		return ErrCorrupt
	}
	if err := validateDigest("experiment_manifest_hash", s.ExperimentManifestHash); err != nil {
		return err
	}
	if err := validateDigest("plan_hash", s.PlanHash); err != nil {
		return err
	}
	if s.Sequence < 1 || s.EventPrefixCount != int(s.Sequence) || s.EventPrefixByteLength <= 0 {
		return ErrCorrupt
	}
	if err := validateDigest("event_prefix_hash", s.EventPrefixHash); err != nil {
		return err
	}
	if err := s.Gate.Validate(); err != nil {
		return err
	}
	if len(s.Trials) == 0 || len(s.Trials) > MaxTrials || len(s.Attempts) == 0 || len(s.Attempts) > MaxAttempts || s.EventPrefixCount > MaxEventCount {
		return ErrCorrupt
	}
	if s.UpdatedAt.IsZero() {
		return ErrCorrupt
	}
	trialAttempts := make(map[string]map[string]bool, len(s.Trials))
	for i := range s.Trials {
		if err := s.Trials[i].Validate(); err != nil {
			return err
		}
		if i > 0 && s.Trials[i-1].TrialID >= s.Trials[i].TrialID {
			return ErrCorrupt
		}
		set := make(map[string]bool, len(s.Trials[i].AttemptIDs))
		for _, id := range s.Trials[i].AttemptIDs {
			set[id] = true
		}
		trialAttempts[s.Trials[i].TrialID] = set
	}
	attemptSeen := make(map[string]bool, len(s.Attempts))
	attemptsByTrial := make(map[string]map[string]bool, len(s.Trials))
	for i := range s.Attempts {
		if err := s.Attempts[i].Validate(); err != nil {
			return err
		}
		if i > 0 && s.Attempts[i-1].AttemptID >= s.Attempts[i].AttemptID {
			return ErrCorrupt
		}
		if attemptSeen[s.Attempts[i].AttemptID] {
			return ErrCorrupt
		}
		attemptSeen[s.Attempts[i].AttemptID] = true
		trialSet, ok := trialAttempts[s.Attempts[i].TrialID]
		if !ok || !trialSet[s.Attempts[i].AttemptID] {
			return ErrCorrupt
		}
		set := attemptsByTrial[s.Attempts[i].TrialID]
		if set == nil {
			set = make(map[string]bool)
			attemptsByTrial[s.Attempts[i].TrialID] = set
		}
		set[s.Attempts[i].AttemptID] = true
	}
	for _, trial := range s.Trials {
		if len(trial.AttemptIDs) != len(attemptsByTrial[trial.TrialID]) {
			return ErrCorrupt
		}
	}
	if err := validateDigest("state_hash", s.StateHash); err != nil {
		return err
	}
	copyState := *s
	copyState.StateHash = ""
	hash, err := canonicalHash(copyState)
	if err != nil || hash != s.StateHash {
		return ErrCorrupt
	}
	return nil
}

func (s *ExecutionState) SetHash() error {
	s.StateHash = ""
	hash, err := canonicalHash(*s)
	if err != nil {
		return err
	}
	s.StateHash = hash
	return nil
}

// ValidateConsistency checks cross-artifact semantic invariants between the
// ownership gate, trial states, and attempt states.
func (s *ExecutionState) ValidateConsistency() error {
	if s == nil {
		return ErrCorrupt
	}
	attemptsByID := make(map[string]AttemptExecutionState, len(s.Attempts))
	attemptsByTrial := make(map[string][]AttemptExecutionState, len(s.Trials))
	for _, a := range s.Attempts {
		attemptsByID[a.AttemptID] = a
		attemptsByTrial[a.TrialID] = append(attemptsByTrial[a.TrialID], a)
	}
	claimedTrialID := ""
	claimedAttemptID := ""
	nonTerminal := 0
	anyIndeterminateAttempt := false
	for _, a := range s.Attempts {
		switch a.State {
		case AttemptAdmitted, AttemptClaimed:
			nonTerminal++
		case AttemptIndeterminate:
			anyIndeterminateAttempt = true
		}
	}
	// At most one attempt may be non-terminal across the whole store so that
	// ownership and recovery attribution are unambiguous.
	if nonTerminal > 1 {
		return ErrCorrupt
	}
	anyIndeterminateTrial := false
	for _, trial := range s.Trials {
		trialAttempts := attemptsByTrial[trial.TrialID]
		claimed := 0
		admitted := 0
		indeterminate := 0
		for _, a := range trialAttempts {
			switch a.State {
			case AttemptClaimed:
				claimed++
			case AttemptAdmitted:
				admitted++
			case AttemptIndeterminate:
				indeterminate++
			}
		}
		if claimed > 1 || admitted > 1 {
			return ErrCorrupt
		}
		switch trial.State {
		case TrialPending:
			if claimed != 0 {
				return ErrCorrupt
			}
		case TrialClaimed:
			if claimed != 1 || admitted != 0 || indeterminate != 0 {
				return ErrCorrupt
			}
			if trial.CurrentAttemptID == "" || attemptsByID[trial.CurrentAttemptID].State != AttemptClaimed {
				return ErrCorrupt
			}
			if claimedTrialID != "" || claimedAttemptID != "" {
				return ErrCorrupt
			}
			claimedTrialID = trial.TrialID
			claimedAttemptID = trial.CurrentAttemptID
		case TrialRetryable:
			if claimed != 0 || indeterminate != 0 {
				return ErrCorrupt
			}
		case TrialIndeterminate:
			if claimed != 0 || admitted != 0 {
				return ErrCorrupt
			}
			anyIndeterminateTrial = true
		default:
			return ErrCorrupt
		}
	}
	anyIndeterminate := anyIndeterminateAttempt || anyIndeterminateTrial
	if anyIndeterminate && s.Gate.Status != GateHalted {
		return ErrCorrupt
	}
	switch s.Gate.Status {
	case GateIdle:
		if claimedTrialID != "" || claimedAttemptID != "" {
			return ErrCorrupt
		}
		for _, a := range s.Attempts {
			if a.State == AttemptClaimed || a.State == AttemptIndeterminate {
				return ErrCorrupt
			}
		}
		for _, t := range s.Trials {
			if t.State == TrialClaimed || t.State == TrialIndeterminate {
				return ErrCorrupt
			}
		}
	case GateActive:
		if claimedTrialID == "" || claimedAttemptID == "" ||
			s.Gate.TrialID != claimedTrialID || s.Gate.AttemptID != claimedAttemptID ||
			s.Gate.Stage != StageClaimed {
			return ErrCorrupt
		}
		for _, a := range s.Attempts {
			if a.State == AttemptAdmitted || a.State == AttemptIndeterminate {
				return ErrCorrupt
			}
		}
		for _, t := range s.Trials {
			if t.State == TrialRetryable || t.State == TrialIndeterminate {
				return ErrCorrupt
			}
		}
	case GateHalted:
		if claimedTrialID != "" || claimedAttemptID != "" {
			return ErrCorrupt
		}
		for _, a := range s.Attempts {
			if a.State == AttemptAdmitted || a.State == AttemptClaimed {
				return ErrCorrupt
			}
		}
		for _, t := range s.Trials {
			if t.State == TrialClaimed || t.State == TrialRetryable {
				return ErrCorrupt
			}
		}
	default:
		return ErrCorrupt
	}
	return nil
}

func (s *ExecutionState) Clone() ExecutionState {
	if s == nil {
		return ExecutionState{}
	}
	out := *s
	out.Gate = s.Gate
	out.Trials = make([]TrialExecutionState, len(s.Trials))
	for i, trial := range s.Trials {
		out.Trials[i] = trial
		out.Trials[i].AttemptIDs = append([]string(nil), trial.AttemptIDs...)
	}
	out.Attempts = append([]AttemptExecutionState(nil), s.Attempts...)
	return out
}

type ExecutionEvent struct {
	SchemaVersion     int        `json:"schema_version"`
	Sequence          int64      `json:"sequence"`
	Time              time.Time  `json:"time"`
	Event             string     `json:"event"`
	EntityType        string     `json:"entity_type"`
	EntityID          string     `json:"entity_id"`
	TrialID           string     `json:"trial_id,omitempty"`
	AttemptFrom       string     `json:"attempt_from,omitempty"`
	AttemptTo         string     `json:"attempt_to,omitempty"`
	TrialFrom         string     `json:"trial_from,omitempty"`
	TrialTo           string     `json:"trial_to,omitempty"`
	GateFrom          GateStatus `json:"gate_from,omitempty"`
	GateTo            GateStatus `json:"gate_to,omitempty"`
	FencingGeneration int64      `json:"fencing_generation"`
	TransactionID     string     `json:"transaction_id"`
	Detail            string     `json:"detail,omitempty"`
}

func (e *ExecutionEvent) Validate() error {
	if e == nil || e.SchemaVersion != EventSchemaVersion || e.Sequence < 1 || e.Time.IsZero() || e.FencingGeneration < 0 {
		return ErrCorrupt
	}
	if e.Event == "attempt_claimed" && e.FencingGeneration < 1 {
		return ErrCorrupt
	}
	if !validEventNames[e.Event] || len(e.Detail) > MaxDetailBytes || hasControl(e.Detail) {
		return ErrCorrupt
	}
	if !validTransactionID(e.TransactionID) {
		return ErrCorrupt
	}
	if e.EntityID == "" || hasControl(e.EntityID) {
		return ErrCorrupt
	}
	if e.EntityType != "attempt" && e.EntityType != "store" {
		return ErrCorrupt
	}
	if e.TrialID != "" && !validIdentifier(e.TrialID) {
		return ErrCorrupt
	}
	if e.AttemptFrom != "" && !ValidAttemptState(AttemptState(e.AttemptFrom)) {
		return ErrCorrupt
	}
	if e.AttemptTo != "" && !ValidAttemptState(AttemptState(e.AttemptTo)) {
		return ErrCorrupt
	}
	if e.TrialFrom != "" && !ValidTrialState(TrialState(e.TrialFrom)) {
		return ErrCorrupt
	}
	if e.TrialTo != "" && !ValidTrialState(TrialState(e.TrialTo)) {
		return ErrCorrupt
	}
	if e.GateFrom != "" && !ValidGateStatus(e.GateFrom) {
		return ErrCorrupt
	}
	if e.GateTo != "" && !ValidGateStatus(e.GateTo) {
		return ErrCorrupt
	}
	switch e.Event {
	case "attempt_admitted":
		if e.EntityType != "attempt" || !validAttemptID(e.EntityID) || e.TrialID == "" {
			return ErrCorrupt
		}
		if e.AttemptFrom != "" || e.AttemptTo != string(AttemptAdmitted) {
			return ErrCorrupt
		}
		if e.TrialFrom == "" {
			if e.TrialTo != string(TrialPending) {
				return ErrCorrupt
			}
		} else if e.TrialFrom != e.TrialTo || (e.TrialFrom != string(TrialPending) && e.TrialFrom != string(TrialRetryable)) {
			return ErrCorrupt
		}
		if e.GateFrom == "" {
			if e.GateTo != GateIdle {
				return ErrCorrupt
			}
		} else if e.GateFrom != GateIdle || e.GateTo != GateIdle {
			return ErrCorrupt
		}
	case "attempt_claimed":
		if e.EntityType != "attempt" || !validAttemptID(e.EntityID) || e.TrialID == "" {
			return ErrCorrupt
		}
		if e.AttemptFrom != string(AttemptAdmitted) || e.AttemptTo != string(AttemptClaimed) {
			return ErrCorrupt
		}
		if e.TrialFrom != string(TrialPending) && e.TrialFrom != string(TrialRetryable) {
			return ErrCorrupt
		}
		if e.TrialTo != string(TrialClaimed) || e.GateFrom != GateIdle || e.GateTo != GateActive {
			return ErrCorrupt
		}
	case "attempt_aborted":
		if e.EntityType != "attempt" || !validAttemptID(e.EntityID) || e.TrialID == "" {
			return ErrCorrupt
		}
		if e.AttemptTo != string(AttemptAborted) || !ValidAttemptTransition(AttemptState(e.AttemptFrom), AttemptState(e.AttemptTo)) {
			return ErrCorrupt
		}
		if e.AttemptFrom == string(AttemptClaimed) {
			if e.TrialFrom != string(TrialClaimed) || e.TrialTo != string(TrialRetryable) ||
				e.GateFrom != GateActive || e.GateTo != GateIdle {
				return ErrCorrupt
			}
		} else if e.AttemptFrom == string(AttemptAdmitted) {
			if e.TrialFrom != e.TrialTo || (e.TrialFrom != string(TrialPending) && e.TrialFrom != string(TrialRetryable)) ||
				e.GateFrom != GateIdle || e.GateTo != GateIdle {
				return ErrCorrupt
			}
		} else {
			return ErrCorrupt
		}
	case "attempt_indeterminate":
		if e.EntityType != "attempt" || !validAttemptID(e.EntityID) || e.TrialID == "" {
			return ErrCorrupt
		}
		if e.AttemptTo != string(AttemptIndeterminate) || !ValidAttemptTransition(AttemptState(e.AttemptFrom), AttemptState(e.AttemptTo)) {
			return ErrCorrupt
		}
		if e.AttemptFrom == string(AttemptClaimed) {
			if e.TrialFrom != string(TrialClaimed) || e.TrialTo != string(TrialIndeterminate) ||
				e.GateFrom != GateActive || e.GateTo != GateHalted {
				return ErrCorrupt
			}
		} else if e.AttemptFrom == string(AttemptAdmitted) {
			if e.GateFrom != GateIdle || e.GateTo != GateHalted {
				return ErrCorrupt
			}
			switch e.TrialFrom {
			case string(TrialPending):
				if e.TrialTo != string(TrialPending) {
					return ErrCorrupt
				}
			case string(TrialRetryable):
				if e.TrialTo != string(TrialIndeterminate) {
					return ErrCorrupt
				}
			default:
				return ErrCorrupt
			}
		} else {
			return ErrCorrupt
		}
	case "recovery_halted":
		if e.EntityType != "store" || !validStoreID(e.EntityID) {
			return ErrCorrupt
		}
		if e.TrialID != "" || e.AttemptFrom != "" || e.AttemptTo != "" || e.TrialFrom != "" || e.TrialTo != "" {
			return ErrCorrupt
		}
		if e.GateFrom != GateIdle && e.GateFrom != GateActive {
			return ErrCorrupt
		}
		if e.GateTo != GateHalted {
			return ErrCorrupt
		}
	}
	return nil
}

func attemptStateMap(state *ExecutionState) map[string]AttemptExecutionState {
	out := make(map[string]AttemptExecutionState, len(state.Attempts))
	for _, a := range state.Attempts {
		out[a.AttemptID] = a
	}
	return out
}

func trialStateMap(state *ExecutionState) map[string]TrialExecutionState {
	out := make(map[string]TrialExecutionState, len(state.Trials))
	for _, t := range state.Trials {
		out[t.TrialID] = t
	}
	return out
}

func stringsContains(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func detailString(parts ...string) string {
	var nonempty []string
	for _, p := range parts {
		if p != "" {
			nonempty = append(nonempty, p)
		}
	}
	value := strings.Join(nonempty, "; ")
	if len(value) > MaxDetailBytes {
		value = value[:MaxDetailBytes]
	}
	return value
}
