package orchestrator

import "time"

type InitialPolicy struct {
	SchemaVersion        int    `json:"schema_version"`
	AgentExecution       bool   `json:"agent_execution"`
	CommandExecution     bool   `json:"command_execution"`
	SuiteSourceAllowed   bool   `json:"suite_source_allowed"`
	MaxWorkers           int    `json:"max_workers"`
	QueueCapacity        int    `json:"queue_capacity"`
	PerTrialTimeoutSec   int    `json:"per_trial_timeout_seconds"`
	ExperimentTimeoutSec int    `json:"experiment_timeout_seconds"`
	MaxOutputBytes       int64  `json:"max_output_bytes"`
	RetryCount           int    `json:"retry_count"`
	PolicyHash           string `json:"policy_hash"`
}

func (p *InitialPolicy) Validate() error {
	if p == nil {
		return ErrCorrupt
	}
	if p.SchemaVersion != PolicySchemaVersion {
		return ErrCorrupt
	}
	if p.AgentExecution || p.CommandExecution {
		return ErrCorrupt
	}
	if p.MaxWorkers < 0 || p.QueueCapacity < 0 || p.PerTrialTimeoutSec < 0 || p.ExperimentTimeoutSec < 0 || p.MaxOutputBytes < 0 || p.RetryCount < 0 {
		return ErrCorrupt
	}
	copyPolicy := *p
	copyPolicy.PolicyHash = ""
	hash, err := canonicalHash(copyPolicy)
	if err != nil {
		return ErrCorrupt
	}
	if err := validateDigest("policy_hash", p.PolicyHash); err != nil {
		return err
	}
	if hash != p.PolicyHash {
		return ErrCorrupt
	}
	return nil
}

type ImmutableExperimentIdentity struct {
	ExperimentID           string `json:"experiment_id"`
	ExperimentManifestHash string `json:"experiment_manifest_hash"`
	PlanningHash           string `json:"planning_hash"`
	TrialPlanHash          string `json:"trial_plan_hash"`
	PlanningComplete       bool   `json:"planning_complete"`
}

func (i ImmutableExperimentIdentity) Validate() error {
	if !validIdentifier(i.ExperimentID) {
		return ErrCorrupt
	}
	if err := validateDigest("experiment_manifest_hash", i.ExperimentManifestHash); err != nil {
		return err
	}
	if err := validateDigest("planning_hash", i.PlanningHash); err != nil {
		return err
	}
	if err := validateDigest("trial_plan_hash", i.TrialPlanHash); err != nil {
		return err
	}
	if !i.PlanningComplete {
		return ErrIncomplete
	}
	return nil
}

type OrchestrationManifest struct {
	SchemaVersion   int                         `json:"schema_version"`
	OrchestrationID string                      `json:"orchestration_id"`
	Experiment      ImmutableExperimentIdentity `json:"experiment"`
	InitialPolicy   InitialPolicy               `json:"initial_policy"`
	InitialPolicyID string                      `json:"initial_policy_id"`
	CreatedAt       time.Time                   `json:"created_at"`
	ManifestHash    string                      `json:"manifest_hash"`
}

func (m *OrchestrationManifest) Validate() error {
	if m == nil {
		return ErrCorrupt
	}
	if m.SchemaVersion != ManifestSchemaVersion {
		return ErrCorrupt
	}
	if !validOrchestrationID(m.OrchestrationID) {
		return ErrCorrupt
	}
	if err := m.Experiment.Validate(); err != nil {
		return err
	}
	if err := m.InitialPolicy.Validate(); err != nil {
		return err
	}
	if m.InitialPolicyID == "" || hasControl(m.InitialPolicyID) {
		return ErrCorrupt
	}
	if m.InitialPolicyID != "initial-"+m.InitialPolicy.PolicyHash[:16] {
		return ErrCorrupt
	}
	if m.CreatedAt.IsZero() {
		return ErrCorrupt
	}
	if m.ManifestHash == "" {
		return ErrCorrupt
	}
	if err := validateDigest("manifest_hash", m.ManifestHash); err != nil {
		return err
	}
	copyManifest := *m
	copyManifest.ManifestHash = ""
	hash, err := canonicalHash(copyManifest)
	if err != nil {
		return ErrCorrupt
	}
	if hash != m.ManifestHash {
		return ErrCorrupt
	}
	return nil
}

type OrchestrationState struct {
	SchemaVersion         int       `json:"schema_version"`
	OrchestrationID       string    `json:"orchestration_id"`
	ExperimentID          string    `json:"experiment_id"`
	Status                Status    `json:"status"`
	Sequence              int64     `json:"sequence"`
	EventPrefixCount      int       `json:"event_prefix_count"`
	EventPrefixByteLength int64     `json:"event_prefix_byte_length"`
	EventPrefixHash       string    `json:"event_prefix_hash"`
	CancellationIntent    bool      `json:"cancellation_intent"`
	UpdatedAt             time.Time `json:"updated_at"`
	StateHash             string    `json:"state_hash"`
}

func (s *OrchestrationState) Validate() error {
	if s == nil {
		return ErrCorrupt
	}
	if s.SchemaVersion != StateSchemaVersion || !validOrchestrationID(s.OrchestrationID) || !validIdentifier(s.ExperimentID) {
		return ErrCorrupt
	}
	if s.Sequence < 0 || s.EventPrefixCount < 0 || s.EventPrefixByteLength < 0 || s.UpdatedAt.IsZero() {
		return ErrCorrupt
	}
	if err := validateDigest("event_prefix_hash", s.EventPrefixHash); err != nil {
		return err
	}
	if err := validateDigest("state_hash", s.StateHash); err != nil {
		return err
	}
	if !ValidStatus(s.Status) {
		return ErrCorrupt
	}
	copyState := *s
	copyState.StateHash = ""
	hash, err := canonicalHash(copyState)
	if err != nil {
		return ErrCorrupt
	}
	if hash != s.StateHash {
		return ErrCorrupt
	}
	return nil
}

func (s *OrchestrationState) SetHash() error {
	s.StateHash = ""
	hash, err := canonicalHash(*s)
	if err != nil {
		return err
	}
	s.StateHash = hash
	return nil
}

type OrchestrationEvent struct {
	SchemaVersion int       `json:"schema_version"`
	Sequence      int64     `json:"sequence"`
	Time          time.Time `json:"time"`
	Event         string    `json:"event"`
	EntityType    string    `json:"entity_type"`
	EntityID      string    `json:"entity_id"`
	From          Status    `json:"from,omitempty"`
	To            Status    `json:"to,omitempty"`
	TransactionID string    `json:"transaction_id,omitempty"`
	Detail        string    `json:"detail,omitempty"`
}

func (e *OrchestrationEvent) Validate() error {
	if e == nil {
		return ErrCorrupt
	}
	if e.SchemaVersion != EventSchemaVersion || e.Sequence < 1 || e.Time.IsZero() {
		return ErrCorrupt
	}
	if e.Event == "" || hasControl(e.Event) || len(e.Detail) > MaxDetailBytes || hasControl(e.Detail) {
		return ErrCorrupt
	}
	if e.EntityID == "" || hasControl(e.EntityID) {
		return ErrCorrupt
	}
	if e.TransactionID != "" && hasControl(e.TransactionID) {
		return ErrCorrupt
	}
	if e.EntityType != "orchestration" {
		return ErrCorrupt
	}
	if e.From != "" && !ValidStatus(e.From) {
		return ErrCorrupt
	}
	if e.To == "" || !ValidStatus(e.To) {
		return ErrCorrupt
	}
	return nil
}

type CancellationIntent struct {
	SchemaVersion   int       `json:"schema_version"`
	OrchestrationID string    `json:"orchestration_id"`
	RequestID       string    `json:"request_id"`
	Sequence        int64     `json:"sequence"`
	RequestedAt     time.Time `json:"requested_at"`
	Reason          string    `json:"reason,omitempty"`
	IntentHash      string    `json:"intent_hash"`
}

func (c *CancellationIntent) Validate() error {
	if c == nil {
		return ErrCorrupt
	}
	if c.SchemaVersion != CancellationSchemaVersion || !validOrchestrationID(c.OrchestrationID) || c.Sequence < 1 || c.RequestedAt.IsZero() {
		return ErrCorrupt
	}
	if c.RequestID == "" || hasControl(c.RequestID) || len(c.Reason) > MaxDetailBytes || hasControl(c.Reason) {
		return ErrCorrupt
	}
	if err := validateDigest("intent_hash", c.IntentHash); err != nil {
		return err
	}
	copyIntent := *c
	copyIntent.IntentHash = ""
	hash, err := canonicalHash(copyIntent)
	if err != nil {
		return ErrCorrupt
	}
	if hash != c.IntentHash {
		return ErrCorrupt
	}
	return nil
}

func (c *CancellationIntent) SetHash() error {
	c.IntentHash = ""
	hash, err := canonicalHash(*c)
	if err != nil {
		return err
	}
	c.IntentHash = hash
	return nil
}
