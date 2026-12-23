// Package experiment defines reproducible experiment manifests, immutable
// trial plans, pairing metadata, and planning state for Phase 5B.
// It does not execute benchmarks, agents, providers, or statistical analysis.
package experiment

import "time"

const (
	SchemaVersion          = 1
	StateSchemaVersion     = 1
	TrialPlanSchemaVersion = 1
	PairSchemaVersion      = 1
	EventSchemaVersion     = 1
)

const (
	StateDraft     = "draft"
	StateValidated = "validated"
	StateActivated = "activated"
)

type Status string

const (
	StatusDraft     Status = StateDraft
	StatusValidated Status = StateValidated
	StatusActivated Status = StateActivated
)

type DesignType string

const (
	DesignPaired   DesignType = "paired"
	DesignUnpaired DesignType = "unpaired"
)

type ConditionRole string

const (
	RoleControl   ConditionRole = "control"
	RoleTreatment ConditionRole = "treatment"
)

type SkillMode string

const (
	SkillDisabled SkillMode = "disabled"
	SkillFull     SkillMode = "full"
)

type PairState string

const (
	PairPlanned    PairState = "planned"
	PairValidated  PairState = "validated"
	PairIncomplete PairState = "incomplete"
	PairInvalid    PairState = "invalid"
)

type Experiment struct {
	SchemaVersion  int                 `json:"schema_version" yaml:"schema_version"`
	ID             string              `json:"id" yaml:"id"`
	Name           string              `json:"name" yaml:"name"`
	Description    string              `json:"description,omitempty" yaml:"description,omitempty"`
	Benchmark      BenchmarkRef        `json:"benchmark" yaml:"benchmark"`
	Design         Design              `json:"design" yaml:"design"`
	Pairing        PairingPolicy       `json:"pairing" yaml:"pairing"`
	Randomization  RandomizationPolicy `json:"randomization" yaml:"randomization"`
	Conditions     []Condition         `json:"conditions" yaml:"conditions"`
	Execution      ExecutionPolicy     `json:"execution" yaml:"execution"`
	Analysis       AnalysisMetadata    `json:"analysis,omitempty" yaml:"analysis,omitempty"`
	CreatedAt      time.Time           `json:"created_at,omitempty" yaml:"-"`
	ManifestHash   string              `json:"manifest_hash,omitempty" yaml:"-"`
	StructuralHash string              `json:"structural_hash,omitempty" yaml:"-"`
}

type BenchmarkRef struct {
	SuiteID             string `json:"suite_id" yaml:"suite_id"`
	SuiteVersion        string `json:"suite_version,omitempty" yaml:"suite_version,omitempty"`
	SuiteHash           string `json:"suite_hash" yaml:"suite_hash"`
	TaskID              string `json:"task_id" yaml:"task_id"`
	TaskDefinitionHash  string `json:"task_definition_hash" yaml:"task_definition_hash"`
	FixtureManifestHash string `json:"fixture_manifest_hash" yaml:"fixture_manifest_hash"`
}

type Design struct {
	Type        DesignType `json:"type" yaml:"type"`
	Repetitions int        `json:"repetitions" yaml:"repetitions"`
	ControlID   string     `json:"control_id" yaml:"control_id"`
}

type PairingPolicy struct {
	Mode        DesignType `json:"mode" yaml:"mode"`
	Key         []string   `json:"key,omitempty" yaml:"key,omitempty"`
	Match       []string   `json:"match,omitempty" yaml:"match,omitempty"`
	AllowedDiff []string   `json:"allowed_differences,omitempty" yaml:"allowed_differences,omitempty"`
}

type RandomizationPolicy struct {
	Algorithm        string  `json:"algorithm" yaml:"algorithm"`
	AlgorithmVersion int     `json:"algorithm_version" yaml:"algorithm_version"`
	Seed             *string `json:"seed" yaml:"seed"`
	BlockSize        int     `json:"block_size" yaml:"block_size"`
}

type Condition struct {
	ID          string                   `json:"id" yaml:"id"`
	Role        ConditionRole            `json:"role" yaml:"role"`
	Label       string                   `json:"label,omitempty" yaml:"label,omitempty"`
	Agent       AgentConfiguration       `json:"agent" yaml:"agent"`
	Model       ModelConfiguration       `json:"model" yaml:"model"`
	Skill       SkillConfiguration       `json:"skill" yaml:"skill"`
	Prompt      PromptConfiguration      `json:"prompt" yaml:"prompt"`
	Environment EnvironmentConfiguration `json:"environment" yaml:"environment"`
}

type AgentConfiguration struct {
	Adapter           string           `json:"adapter" yaml:"adapter"`
	AdapterVersion    string           `json:"adapter_version,omitempty" yaml:"adapter_version,omitempty"`
	Profile           string           `json:"profile,omitempty" yaml:"profile,omitempty"`
	ToolPermissions   []PermissionRule `json:"tool_permissions,omitempty" yaml:"tool_permissions,omitempty"`
	ConfigFingerprint string           `json:"config_fingerprint,omitempty" yaml:"-"`
}

type PermissionRule struct {
	Action   string `json:"action" yaml:"action"`
	Effect   string `json:"effect" yaml:"effect"`
	Resource string `json:"resource,omitempty" yaml:"resource,omitempty"`
}

type ModelConfiguration struct {
	Provider             string         `json:"provider" yaml:"provider"`
	RequestedModel       string         `json:"requested_model" yaml:"requested_model"`
	ResolvedModel        *string        `json:"resolved_model,omitempty" yaml:"resolved_model,omitempty"`
	ResolvedAvailability string         `json:"resolved_model_availability,omitempty" yaml:"resolved_model_availability,omitempty"`
	Sampling             map[string]any `json:"sampling,omitempty" yaml:"sampling,omitempty"`
	SamplingAvailable    bool           `json:"sampling_available" yaml:"sampling_available"`
	SamplingAvailability string         `json:"sampling_availability,omitempty" yaml:"sampling_availability,omitempty"`
	SamplingFingerprint  string         `json:"sampling_fingerprint,omitempty" yaml:"-"`
}

type SkillConfiguration struct {
	Mode         SkillMode `json:"mode" yaml:"mode"`
	SourcePath   string    `json:"source_path,omitempty" yaml:"source_path,omitempty"`
	SourceHash   string    `json:"source_hash,omitempty" yaml:"source_hash,omitempty"`
	ArtifactHash string    `json:"artifact_hash,omitempty" yaml:"artifact_hash,omitempty"`
}

type PromptConfiguration struct {
	Text         string `json:"text,omitempty" yaml:"text,omitempty"`
	SourcePath   string `json:"source_path,omitempty" yaml:"source_path,omitempty"`
	Fingerprint  string `json:"fingerprint" yaml:"fingerprint"`
	ArtifactHash string `json:"artifact_hash,omitempty" yaml:"artifact_hash,omitempty"`
}

type EnvironmentConfiguration struct {
	Metadata    map[string]string `json:"metadata,omitempty" yaml:"metadata,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty" yaml:"-"`
}

type ExecutionPolicy struct {
	PerTrialTimeoutSeconds   int  `json:"per_trial_timeout_seconds" yaml:"per_trial_timeout_seconds"`
	ExperimentTimeoutSeconds int  `json:"experiment_timeout_seconds" yaml:"experiment_timeout_seconds"`
	MaxConcurrency           int  `json:"max_concurrency" yaml:"max_concurrency"`
	ContinueOnFailure        bool `json:"continue_on_failure" yaml:"continue_on_failure"`
}

type AnalysisMetadata struct {
	PrimaryMetric string `json:"primary_metric,omitempty" yaml:"primary_metric,omitempty"`
	Notes         string `json:"notes,omitempty" yaml:"notes,omitempty"`
}

type ExperimentState struct {
	SchemaVersion    int       `json:"schema_version"`
	ExperimentID     string    `json:"experiment_id"`
	Status           Status    `json:"status"`
	ManifestHash     string    `json:"manifest_hash"`
	PlanningComplete bool      `json:"planning_complete"`
	UpdatedAt        time.Time `json:"updated_at"`
	StateHash        string    `json:"state_hash,omitempty"`
}

type ExperimentEvent struct {
	SchemaVersion int       `json:"schema_version"`
	Sequence      int       `json:"sequence"`
	Time          time.Time `json:"time"`
	Event         string    `json:"event"`
	From          Status    `json:"from,omitempty"`
	To            Status    `json:"to,omitempty"`
	Detail        string    `json:"detail,omitempty"`
}

type TrialPlan struct {
	SchemaVersion        int          `json:"schema_version"`
	TrialID              string       `json:"trial_id"`
	ExperimentID         string       `json:"experiment_id"`
	ExperimentHash       string       `json:"experiment_hash"`
	ConditionID          string       `json:"condition_id"`
	PairID               string       `json:"pair_id,omitempty"`
	PairKey              string       `json:"pair_key,omitempty"`
	Repetition           int          `json:"repetition"`
	Block                int          `json:"block"`
	OriginalOrder        int          `json:"original_order"`
	PlannedOrder         int          `json:"planned_order"`
	Seed                 string       `json:"seed,omitempty"`
	ConditionFingerprint string       `json:"condition_fingerprint"`
	Benchmark            BenchmarkRef `json:"benchmark"`
	PlanFingerprint      string       `json:"plan_fingerprint"`
}

type TrialPlanSet struct {
	SchemaVersion  int                 `json:"schema_version"`
	ExperimentID   string              `json:"experiment_id"`
	ExperimentHash string              `json:"experiment_hash"`
	Randomization  RandomizationRecord `json:"randomization"`
	Trials         []TrialPlan         `json:"trials"`
	PlanHash       string              `json:"plan_hash"`
}

type RandomizationUnit struct {
	UnitID   string
	Type     string
	TrialIDs []string
}

type RandomizationBlock struct {
	Block               int      `json:"block"`
	OriginalUnitOrder   []string `json:"original_unit_order"`
	RandomizedUnitOrder []string `json:"randomized_unit_order"`
}

type RandomizationRecord struct {
	Algorithm                string               `json:"algorithm"`
	AlgorithmVersion         int                  `json:"algorithm_version"`
	Seed                     string               `json:"seed,omitempty"`
	SeedAvailable            bool                 `json:"seed_available"`
	BlockSize                int                  `json:"block_size"`
	UnitType                 string               `json:"unit_type"`
	OriginalTrialOrder       []string             `json:"original_trial_order"`
	RandomizedExecutionOrder []string             `json:"randomized_execution_order"`
	OriginalUnitOrder        []string             `json:"original_unit_order,omitempty"`
	RandomizedUnitOrder      []string             `json:"randomized_unit_order,omitempty"`
	Blocks                   []RandomizationBlock `json:"blocks,omitempty"`
}

type PlannedPair struct {
	SchemaVersion            int       `json:"schema_version"`
	PairID                   string    `json:"pair_id"`
	ExperimentID             string    `json:"experiment_id"`
	ExperimentHash           string    `json:"experiment_hash"`
	PairKey                  string    `json:"pair_key"`
	LeftTrialID              string    `json:"left_trial_id,omitempty"`
	RightTrialID             string    `json:"right_trial_id,omitempty"`
	MatchedFactors           []string  `json:"matched_factors"`
	AllowedDifferences       []string  `json:"allowed_differences"`
	State                    PairState `json:"state"`
	Valid                    bool      `json:"valid"`
	Reason                   string    `json:"reason,omitempty"`
	CompatibilityFingerprint string    `json:"compatibility_fingerprint"`
}
