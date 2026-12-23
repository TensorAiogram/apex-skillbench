package experiment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	identifierPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	digestPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
)

var ErrInvalidExperiment = fmt.Errorf("invalid experiment")

const (
	MaxExperimentNameBytes      = 256
	MaxDescriptionBytes         = 4096
	MaxConditions               = 64
	MaxRepetitions              = 10000
	MaxTrialTimeoutSeconds      = 24 * 60 * 60
	MaxExperimentTimeoutSeconds = 7 * 24 * 60 * 60
	MaxConcurrency              = 256
	MaxRelativePathBytes        = 512
	MaxSeedBytes                = 256
	MaxPromptTextBytes          = 1 << 20
	MaxEnvironmentEntries       = 128
	MaxEnvironmentKeyBytes      = 128
	MaxEnvironmentValueBytes    = 1024
)

var allowedPermissionActions = map[string]bool{
	"*":                  true,
	"read":               true,
	"edit":               true,
	"write":              true,
	"glob":               true,
	"grep":               true,
	"shell":              true,
	"bash":               true,
	"external_directory": true,
	"subagent":           true,
	"task":               true,
	"webfetch":           true,
	"websearch":          true,
	"question":           true,
	"generate_image":     true,
	"execute":            true,
	"skill":              true,
}

func validIdentifier(s string, max int) bool {
	return s != "" && len(s) <= max && identifierPattern.MatchString(s)
}

func validateDigest(field, value string) error {
	if value == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalidExperiment, field)
	}
	if !digestPattern.MatchString(value) {
		return fmt.Errorf("%w: %s must be 64 lowercase hex characters", ErrInvalidExperiment, field)
	}
	return nil
}

func hasControl(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateSafeRelativePath(field, value string) error {
	if value == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalidExperiment, field)
	}
	if len(value) > MaxRelativePathBytes {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidExperiment, field, MaxRelativePathBytes)
	}
	if hasControl(value) || strings.ContainsRune(value, '\\') {
		return fmt.Errorf("%w: %s contains a control character or backslash", ErrInvalidExperiment, field)
	}
	if strings.HasPrefix(value, "/") || path.IsAbs(value) || strings.Contains(value, ":") {
		return fmt.Errorf("%w: %s must be a relative path", ErrInvalidExperiment, field)
	}
	if path.Clean(value) != value {
		return fmt.Errorf("%w: %s is not normalized", ErrInvalidExperiment, field)
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("%w: %s contains an unsafe path segment", ErrInvalidExperiment, field)
		}
	}
	return nil
}

func validateBoundedText(field, value string, max int) error {
	if len(value) > max {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidExperiment, field, max)
	}
	if hasControl(value) {
		return fmt.Errorf("%w: %s contains a control character", ErrInvalidExperiment, field)
	}
	return nil
}

func validateSeed(seed *string) error {
	if seed == nil {
		return fmt.Errorf("%w: randomization seed is required", ErrInvalidExperiment)
	}
	if len(*seed) == 0 || len(*seed) > MaxSeedBytes {
		return fmt.Errorf("%w: randomization seed must be between 1 and %d bytes", ErrInvalidExperiment, MaxSeedBytes)
	}
	if hasControl(*seed) {
		return fmt.Errorf("%w: randomization seed contains a control character", ErrInvalidExperiment)
	}
	return nil
}

func validatePrompt(c *Condition) error {
	if len(c.Prompt.Text) > MaxPromptTextBytes {
		return fmt.Errorf("%w: condition %q prompt text exceeds %d bytes", ErrInvalidExperiment, c.ID, MaxPromptTextBytes)
	}
	if !utf8.ValidString(c.Prompt.Text) {
		return fmt.Errorf("%w: condition %q prompt text is not valid UTF-8", ErrInvalidExperiment, c.ID)
	}
	if c.Prompt.Fingerprint == "" {
		return fmt.Errorf("%w: condition %q must declare a prompt fingerprint", ErrInvalidExperiment, c.ID)
	}
	if err := validateDigest("prompt.fingerprint", c.Prompt.Fingerprint); err != nil {
		return err
	}
	if c.Prompt.ArtifactHash != "" {
		if err := validateDigest("prompt.artifact_hash", c.Prompt.ArtifactHash); err != nil {
			return err
		}
	}
	if c.Prompt.SourcePath != "" {
		if err := validateSafeRelativePath("prompt.source_path", c.Prompt.SourcePath); err != nil {
			return err
		}
		if c.Prompt.ArtifactHash == "" {
			return fmt.Errorf("%w: condition %q uses prompt.source_path without prompt.artifact_hash", ErrInvalidExperiment, c.ID)
		}
	}
	if c.Prompt.Text != "" {
		sum := sha256.Sum256([]byte(c.Prompt.Text))
		if c.Prompt.Fingerprint != hex.EncodeToString(sum[:]) {
			return fmt.Errorf("%w: prompt fingerprint mismatch for condition %q", ErrInvalidExperiment, c.ID)
		}
		return nil
	}
	if c.Prompt.ArtifactHash == "" {
		return fmt.Errorf("%w: condition %q lacks exact prompt content or prompt artifact identity", ErrInvalidExperiment, c.ID)
	}
	if c.Prompt.Fingerprint != c.Prompt.ArtifactHash {
		return fmt.Errorf("%w: condition %q prompt fingerprint must equal artifact hash when prompt text is omitted", ErrInvalidExperiment, c.ID)
	}
	return nil
}

func validateSkill(c *Condition) error {
	if c.Skill.Mode != SkillDisabled && c.Skill.Mode != SkillFull {
		return fmt.Errorf("%w: invalid skill mode %q", ErrInvalidExperiment, c.Skill.Mode)
	}
	if c.Role == RoleControl {
		if c.Skill.Mode != SkillDisabled {
			return fmt.Errorf("%w: control condition %q must use skill mode disabled", ErrInvalidExperiment, c.ID)
		}
	}
	if c.Role == RoleTreatment {
		if c.Skill.Mode != SkillFull {
			return fmt.Errorf("%w: treatment condition %q must use skill mode full", ErrInvalidExperiment, c.ID)
		}
	}
	switch c.Skill.Mode {
	case SkillDisabled:
		if c.Skill.SourcePath != "" || c.Skill.SourceHash != "" || c.Skill.ArtifactHash != "" {
			return fmt.Errorf("%w: disabled skill condition %q must not declare skill paths or hashes", ErrInvalidExperiment, c.ID)
		}
	case SkillFull:
		if err := validateDigest("skill.source_hash", c.Skill.SourceHash); err != nil {
			return err
		}
		if err := validateDigest("skill.artifact_hash", c.Skill.ArtifactHash); err != nil {
			return err
		}
		if c.Skill.SourcePath != "" {
			if err := validateSafeRelativePath("skill.source_path", c.Skill.SourcePath); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateEnvironment(c *Condition) error {
	if len(c.Environment.Metadata) > MaxEnvironmentEntries {
		return fmt.Errorf("%w: condition %q environment metadata has too many entries", ErrInvalidExperiment, c.ID)
	}
	for key, value := range c.Environment.Metadata {
		if key == "" || len(key) > MaxEnvironmentKeyBytes || strings.TrimSpace(key) == "" || hasControl(key) {
			return fmt.Errorf("%w: condition %q has an invalid environment metadata key", ErrInvalidExperiment, c.ID)
		}
		if len(value) > MaxEnvironmentValueBytes || hasControl(value) {
			return fmt.Errorf("%w: condition %q has an invalid environment metadata value for %q", ErrInvalidExperiment, c.ID, key)
		}
	}
	return nil
}

func validateModel(c *Condition) error {
	if err := validateBoundedText("model.provider", c.Model.Provider, 256); err != nil {
		return err
	}
	if err := validateBoundedText("model.requested_model", c.Model.RequestedModel, 256); err != nil {
		return err
	}
	if c.Model.Provider == "" || strings.TrimSpace(c.Model.Provider) == "" {
		return fmt.Errorf("%w: condition %q must explicitly declare provider and requested model", ErrInvalidExperiment, c.ID)
	}
	if strings.TrimSpace(c.Model.RequestedModel) == "" {
		return fmt.Errorf("%w: condition %q must explicitly declare provider and requested model", ErrInvalidExperiment, c.ID)
	}
	if c.Model.ResolvedModel != nil {
		if strings.TrimSpace(*c.Model.ResolvedModel) == "" || len(*c.Model.ResolvedModel) > 256 || hasControl(*c.Model.ResolvedModel) {
			return fmt.Errorf("%w: condition %q has an invalid resolved model", ErrInvalidExperiment, c.ID)
		}
	}
	switch c.Model.ResolvedAvailability {
	case "":
		if c.Model.ResolvedModel != nil {
			return fmt.Errorf("%w: condition %q supplies resolved_model without resolved_model_availability", ErrInvalidExperiment, c.ID)
		}
	case "available":
		if c.Model.ResolvedModel == nil {
			return fmt.Errorf("%w: condition %q declares resolved_model_availability available without a resolved model", ErrInvalidExperiment, c.ID)
		}
	case "unknown", "unsupported", "unavailable", "not_applicable":
		if c.Model.ResolvedModel != nil {
			return fmt.Errorf("%w: condition %q supplies a resolved model while availability is %q", ErrInvalidExperiment, c.ID, c.Model.ResolvedAvailability)
		}
	default:
		return fmt.Errorf("%w: invalid resolved_model_availability %q", ErrInvalidExperiment, c.Model.ResolvedAvailability)
	}

	if c.Model.SamplingAvailable {
		if len(c.Model.Sampling) == 0 {
			return fmt.Errorf("%w: condition %q declares sampling_available without sampling data", ErrInvalidExperiment, c.ID)
		}
		if err := validateCanonicalSampling(c.Model.Sampling); err != nil {
			return fmt.Errorf("%w: invalid sampling configuration in condition %q: %v", ErrInvalidExperiment, c.ID, err)
		}
	} else if len(c.Model.Sampling) != 0 {
		return fmt.Errorf("%w: condition %q provides sampling values but sampling_available is false", ErrInvalidExperiment, c.ID)
	}
	switch c.Model.SamplingAvailability {
	case "":
	case "available":
		if !c.Model.SamplingAvailable {
			return fmt.Errorf("%w: sampling_availability contradicts sampling_available", ErrInvalidExperiment)
		}
	case "unknown", "unsupported", "unavailable", "not_applicable":
		if c.Model.SamplingAvailable {
			return fmt.Errorf("%w: sampling_available contradicts sampling_availability", ErrInvalidExperiment)
		}
	default:
		return fmt.Errorf("%w: invalid sampling_availability %q", ErrInvalidExperiment, c.Model.SamplingAvailability)
	}
	return nil
}

func validatePermissions(c *Condition) error {
	seen := make(map[string]bool)
	previousAction, previousResource := "", ""
	for i, rule := range c.Agent.ToolPermissions {
		if !allowedPermissionActions[rule.Action] {
			return fmt.Errorf("%w: invalid tool permission action %q in condition %q", ErrInvalidExperiment, rule.Action, c.ID)
		}
		if rule.Effect != "allow" && rule.Effect != "deny" {
			return fmt.Errorf("%w: invalid tool permission effect in condition %q", ErrInvalidExperiment, c.ID)
		}
		if rule.Resource == "" || len(rule.Resource) > 256 || hasControl(rule.Resource) || strings.TrimSpace(rule.Resource) == "" {
			return fmt.Errorf("%w: invalid tool permission resource in condition %q", ErrInvalidExperiment, c.ID)
		}
		if rule.Action == "*" && rule.Resource != "*" {
			return fmt.Errorf("%w: wildcard tool action in condition %q must use resource '*'", ErrInvalidExperiment, c.ID)
		}
		key := rule.Action + "\x00" + rule.Resource
		if seen[key] {
			return fmt.Errorf("%w: duplicate tool permission in condition %q", ErrInvalidExperiment, c.ID)
		}
		seen[key] = true
		if i > 0 {
			if rule.Action < previousAction || (rule.Action == previousAction && rule.Resource <= previousResource) {
				return fmt.Errorf("%w: tool permissions in condition %q must be sorted by action then resource", ErrInvalidExperiment, c.ID)
			}
		}
		previousAction, previousResource = rule.Action, rule.Resource
	}
	return nil
}

func Validate(e *Experiment) error {
	if e == nil {
		return fmt.Errorf("%w: experiment is nil", ErrInvalidExperiment)
	}
	if e.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %d", ErrInvalidExperiment, e.SchemaVersion)
	}
	if !validIdentifier(e.ID, 96) {
		return fmt.Errorf("%w: invalid experiment id %q", ErrInvalidExperiment, e.ID)
	}
	if len(e.Name) == 0 || len(e.Name) > MaxExperimentNameBytes || strings.TrimSpace(e.Name) == "" || hasControl(e.Name) {
		return fmt.Errorf("%w: invalid experiment name", ErrInvalidExperiment)
	}
	if len(e.Description) > MaxDescriptionBytes {
		return fmt.Errorf("%w: description exceeds %d bytes", ErrInvalidExperiment, MaxDescriptionBytes)
	}
	if !utf8.ValidString(e.Description) {
		return fmt.Errorf("%w: description is not valid UTF-8", ErrInvalidExperiment)
	}
	if !e.CreatedAt.IsZero() {
		return fmt.Errorf("%w: created_at is not a persisted manifest input", ErrInvalidExperiment)
	}
	if err := validateBenchmark(e.Benchmark); err != nil {
		return err
	}
	if e.Design.Type != DesignPaired && e.Design.Type != DesignUnpaired {
		return fmt.Errorf("%w: invalid design type %q", ErrInvalidExperiment, e.Design.Type)
	}
	if e.Design.Repetitions < 1 || e.Design.Repetitions > MaxRepetitions {
		return fmt.Errorf("%w: repetitions out of range", ErrInvalidExperiment)
	}
	if len(e.Conditions) < 1 || len(e.Conditions) > MaxConditions {
		return fmt.Errorf("%w: conditions count out of range", ErrInvalidExperiment)
	}

	seen := make(map[string]bool, len(e.Conditions))
	controlCount := 0
	treatmentCount := 0
	for i := range e.Conditions {
		c := &e.Conditions[i]
		if !validIdentifier(c.ID, 96) {
			return fmt.Errorf("%w: invalid condition id %q", ErrInvalidExperiment, c.ID)
		}
		if seen[c.ID] {
			return fmt.Errorf("%w: duplicate condition id %q", ErrInvalidExperiment, c.ID)
		}
		seen[c.ID] = true
		if c.Role != RoleControl && c.Role != RoleTreatment {
			return fmt.Errorf("%w: invalid role %q for condition %q", ErrInvalidExperiment, c.Role, c.ID)
		}
		if c.Role == RoleControl {
			controlCount++
		} else {
			treatmentCount++
		}
		if len(c.Label) > 256 || hasControl(c.Label) {
			return fmt.Errorf("%w: invalid label for condition %q", ErrInvalidExperiment, c.ID)
		}
		if strings.TrimSpace(c.Agent.Adapter) == "" {
			return fmt.Errorf("%w: condition %q has no adapter", ErrInvalidExperiment, c.ID)
		}
		if err := validateBoundedText("agent.adapter", c.Agent.Adapter, 128); err != nil {
			return err
		}
		if err := validateBoundedText("agent.adapter_version", c.Agent.AdapterVersion, 128); err != nil {
			return err
		}
		if err := validateBoundedText("agent.profile", c.Agent.Profile, 128); err != nil {
			return err
		}
		if err := validatePermissions(c); err != nil {
			return err
		}
		if err := validateModel(c); err != nil {
			return err
		}
		if err := validateSkill(c); err != nil {
			return err
		}
		if err := validatePrompt(c); err != nil {
			return err
		}
		if err := validateEnvironment(c); err != nil {
			return err
		}
	}
	if controlCount != 1 {
		return fmt.Errorf("%w: exactly one control condition is required", ErrInvalidExperiment)
	}
	if treatmentCount < 1 {
		return fmt.Errorf("%w: at least one treatment condition is required", ErrInvalidExperiment)
	}
	if e.Design.Type == DesignPaired && treatmentCount != 1 {
		return fmt.Errorf("%w: paired designs require exactly one treatment condition", ErrInvalidExperiment)
	}
	if e.Design.ControlID == "" || !seen[e.Design.ControlID] {
		return fmt.Errorf("%w: control_id references unknown condition", ErrInvalidExperiment)
	}
	control := findCondition(e, e.Design.ControlID)
	if control == nil || control.Role != RoleControl {
		return fmt.Errorf("%w: control_id must identify the control condition", ErrInvalidExperiment)
	}
	if e.Pairing.Mode != e.Design.Type {
		return fmt.Errorf("%w: pairing mode must match design type", ErrInvalidExperiment)
	}

	if e.Randomization.Algorithm == "" || e.Randomization.AlgorithmVersion < 1 {
		return fmt.Errorf("%w: malformed randomization policy", ErrInvalidExperiment)
	}
	if e.Randomization.Algorithm != RandomizationAlgorithm {
		return fmt.Errorf("%w: unsupported randomization algorithm %q", ErrInvalidExperiment, e.Randomization.Algorithm)
	}
	if e.Randomization.AlgorithmVersion != RandomizationAlgorithmVersion {
		return fmt.Errorf("%w: unsupported randomization algorithm_version %d", ErrInvalidExperiment, e.Randomization.AlgorithmVersion)
	}
	if e.Randomization.BlockSize < 1 || e.Randomization.BlockSize > 10000 {
		return fmt.Errorf("%w: randomization block_size out of range", ErrInvalidExperiment)
	}
	if err := validateSeed(e.Randomization.Seed); err != nil {
		return err
	}
	if err := validatePairingPolicy(e); err != nil {
		return err
	}

	if e.Execution.PerTrialTimeoutSeconds < 1 || e.Execution.PerTrialTimeoutSeconds > MaxTrialTimeoutSeconds {
		return fmt.Errorf("%w: per_trial_timeout_seconds out of range", ErrInvalidExperiment)
	}
	if e.Execution.ExperimentTimeoutSeconds < 1 || e.Execution.ExperimentTimeoutSeconds > MaxExperimentTimeoutSeconds {
		return fmt.Errorf("%w: experiment_timeout_seconds out of range", ErrInvalidExperiment)
	}
	if e.Execution.ExperimentTimeoutSeconds < e.Execution.PerTrialTimeoutSeconds {
		return fmt.Errorf("%w: experiment timeout cannot be shorter than per-trial timeout", ErrInvalidExperiment)
	}
	if e.Execution.MaxConcurrency < 1 || e.Execution.MaxConcurrency > MaxConcurrency {
		return fmt.Errorf("%w: max_concurrency out of range", ErrInvalidExperiment)
	}
	if len(e.Analysis.PrimaryMetric) > 256 || hasControl(e.Analysis.PrimaryMetric) {
		return fmt.Errorf("%w: invalid analysis primary_metric", ErrInvalidExperiment)
	}
	if len(e.Analysis.Notes) > MaxDescriptionBytes {
		return fmt.Errorf("%w: analysis notes exceed %d bytes", ErrInvalidExperiment, MaxDescriptionBytes)
	}
	if !utf8.ValidString(e.Analysis.Notes) {
		return fmt.Errorf("%w: analysis notes are not valid UTF-8", ErrInvalidExperiment)
	}
	return nil
}

func validateBenchmark(b BenchmarkRef) error {
	if !validIdentifier(b.SuiteID, 96) {
		return fmt.Errorf("%w: invalid benchmark suite id %q", ErrInvalidExperiment, b.SuiteID)
	}
	if b.SuiteVersion != "" {
		if err := validateBoundedText("benchmark.suite_version", b.SuiteVersion, 128); err != nil {
			return err
		}
	}
	if !validIdentifier(b.TaskID, 96) {
		return fmt.Errorf("%w: invalid benchmark task id %q", ErrInvalidExperiment, b.TaskID)
	}
	for _, item := range []struct{ field, value string }{
		{"benchmark.suite_hash", b.SuiteHash},
		{"benchmark.task_definition_hash", b.TaskDefinitionHash},
		{"benchmark.fixture_manifest_hash", b.FixtureManifestHash},
	} {
		if err := validateDigest(item.field, item.value); err != nil {
			return err
		}
	}
	return nil
}

func validateCanonicalSampling(v any) error {
	if v == nil {
		return fmt.Errorf("sampling map is nil")
	}
	switch value := v.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "" || hasControl(key) {
				return fmt.Errorf("sampling key is empty or contains a control character")
			}
			if err := validateCanonicalSampling(child); err != nil {
				return fmt.Errorf("sampling key %q: %w", key, err)
			}
		}
		return nil
	case []any:
		for i, child := range value {
			if err := validateCanonicalSampling(child); err != nil {
				return fmt.Errorf("sampling index %d: %w", i, err)
			}
		}
		return nil
	case string:
		if !utf8.ValidString(value) {
			return fmt.Errorf("sampling string is not valid UTF-8")
		}
		return nil
	case json.Number:
		raw := value.String()
		if raw == "" || !jsonNumberPattern.MatchString(raw) {
			return fmt.Errorf("sampling number %q is not a valid JSON number", raw)
		}
		return nil
	case bool, int, int32, int64, uint, uint32, uint64:
		return nil
	case float32:
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return fmt.Errorf("sampling float is NaN or infinity")
		}
		return nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("sampling float is NaN or infinity")
		}
		return nil
	default:
		return fmt.Errorf("unsupported sampling scalar type %T", v)
	}
}

func findCondition(e *Experiment, id string) *Condition {
	for i := range e.Conditions {
		if e.Conditions[i].ID == id {
			return &e.Conditions[i]
		}
	}
	return nil
}

func ValidateAndFillFingerprint(e *Experiment) error {
	if err := Validate(e); err != nil {
		return err
	}
	return e.FillFingerprints()
}
