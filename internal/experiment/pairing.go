package experiment

import (
	"fmt"
	"reflect"
	"strings"
)

var pairingKeyFactors = map[string]bool{
	"benchmark.suite_id":              true,
	"benchmark.suite_version":         true,
	"benchmark.suite_hash":            true,
	"benchmark.task_id":               true,
	"benchmark.task_definition_hash":  true,
	"benchmark.fixture_manifest_hash": true,
	"random.seed":                     true,
	"randomization.algorithm":         true,
	"randomization.algorithm_version": true,
	"randomization.block_size":        true,
}

var pairingMatchFactors = map[string]bool{
	"benchmark.suite_id":                true,
	"benchmark.suite_version":           true,
	"benchmark.suite_hash":              true,
	"benchmark.task_id":                 true,
	"benchmark.task_definition_hash":    true,
	"benchmark.fixture_manifest_hash":   true,
	"agent.adapter":                     true,
	"agent.adapter_version":             true,
	"agent.profile":                     true,
	"agent.tool_permissions":            true,
	"agent.config_fingerprint":          true,
	"model.provider":                    true,
	"model.requested_model":             true,
	"model.resolved_model":              true,
	"model.resolved_model_availability": true,
	"model.sampling":                    true,
	"model.sampling_available":          true,
	"model.sampling_availability":       true,
	"model.sampling_fingerprint":        true,
	"prompt.text":                       true,
	"prompt.source_path":                true,
	"prompt.fingerprint":                true,
	"prompt.artifact_hash":              true,
	"environment.metadata":              true,
	"environment.fingerprint":           true,
}

var pairingAllowedDifferences = map[string]bool{
	"condition.skill":     true,
	"skill.mode":          true,
	"skill.source_path":   true,
	"skill.source_hash":   true,
	"skill.artifact_hash": true,
}

func validatePairingPolicy(e *Experiment) error {
	paired := e.Design.Type == DesignPaired
	if !paired {
		if len(e.Pairing.Key) != 0 || len(e.Pairing.Match) != 0 || len(e.Pairing.AllowedDiff) != 0 {
			return fmt.Errorf("%w: unpaired design must not declare pairing key, matching factors, or allowed differences", ErrInvalidExperiment)
		}
		return nil
	}
	if len(e.Pairing.Key) == 0 {
		return fmt.Errorf("%w: paired design requires an explicit pairing key", ErrInvalidExperiment)
	}
	if len(e.Pairing.Match) == 0 {
		return fmt.Errorf("%w: paired design requires explicit matched factors", ErrInvalidExperiment)
	}
	if len(e.Pairing.AllowedDiff) == 0 {
		return fmt.Errorf("%w: paired design requires explicit allowed differences", ErrInvalidExperiment)
	}
	if err := validatePairingFactorList("pairing.key", e.Pairing.Key, pairingKeyFactors); err != nil {
		return err
	}
	if err := validatePairingFactorList("pairing.match", e.Pairing.Match, pairingMatchFactors); err != nil {
		return err
	}
	if err := validatePairingFactorList("pairing.allowed_differences", e.Pairing.AllowedDiff, pairingAllowedDifferences); err != nil {
		return err
	}
	matched := make(map[string]bool, len(e.Pairing.Match))
	for _, factor := range e.Pairing.Match {
		matched[factor] = true
	}
	for _, factor := range e.Pairing.AllowedDiff {
		if matched[factor] {
			return fmt.Errorf("%w: pairing factor %q cannot be both matched and allowed to differ", ErrInvalidExperiment, factor)
		}
	}
	control := findCondition(e, e.Design.ControlID)
	if control == nil {
		return fmt.Errorf("%w: paired design control condition is missing", ErrInvalidExperiment)
	}
	var treatment *Condition
	for i := range e.Conditions {
		if e.Conditions[i].Role == RoleTreatment {
			if treatment != nil {
				return fmt.Errorf("%w: paired designs require exactly one treatment condition", ErrInvalidExperiment)
			}
			treatment = &e.Conditions[i]
		}
	}
	if treatment == nil {
		return fmt.Errorf("%w: paired design treatment condition is missing", ErrInvalidExperiment)
	}
	for _, factor := range e.Pairing.Match {
		left, okLeft := pairingFactorValue(e, control, factor)
		right, okRight := pairingFactorValue(e, treatment, factor)
		if !okLeft || !okRight {
			return fmt.Errorf("%w: unsupported pairing match factor %q", ErrInvalidExperiment, factor)
		}
		if left != right {
			return fmt.Errorf("%w: matched factor %q differs between paired conditions", ErrInvalidExperiment, factor)
		}
	}
	if ok, reason := pairConditionsCompatibility(e, control, treatment); !ok {
		return fmt.Errorf("%w: paired conditions are incompatible: %s", ErrInvalidExperiment, reason)
	}
	return nil
}

func validatePairingFactorList(field string, values []string, allowed map[string]bool) error {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value == "" || len(value) > 128 || hasControl(value) {
			return fmt.Errorf("%w: %s contains an invalid factor", ErrInvalidExperiment, field)
		}
		if !allowed[value] {
			return fmt.Errorf("%w: %s contains unsupported factor %q", ErrInvalidExperiment, field, value)
		}
		if seen[value] {
			return fmt.Errorf("%w: %s contains duplicate factor %q", ErrInvalidExperiment, field, value)
		}
		seen[value] = true
	}
	return nil
}

func pairingFactorValue(e *Experiment, c *Condition, factor string) (string, bool) {
	switch factor {
	case "benchmark.suite_id":
		return e.Benchmark.SuiteID, true
	case "benchmark.suite_version":
		return e.Benchmark.SuiteVersion, true
	case "benchmark.suite_hash":
		return e.Benchmark.SuiteHash, true
	case "benchmark.task_id":
		return e.Benchmark.TaskID, true
	case "benchmark.task_definition_hash":
		return e.Benchmark.TaskDefinitionHash, true
	case "benchmark.fixture_manifest_hash":
		return e.Benchmark.FixtureManifestHash, true
	case "agent.adapter":
		return c.Agent.Adapter, true
	case "agent.adapter_version":
		return c.Agent.AdapterVersion, true
	case "agent.profile":
		return c.Agent.Profile, true
	case "agent.tool_permissions":
		value, err := SHA256Canonical(c.Agent.ToolPermissions)
		return value, err == nil
	case "agent.config_fingerprint":
		value, err := agentConfigFingerprint(c.Agent)
		return value, err == nil
	case "model.provider":
		return c.Model.Provider, true
	case "model.requested_model":
		return c.Model.RequestedModel, true
	case "model.resolved_model":
		if c.Model.ResolvedModel == nil {
			return "", true
		}
		return *c.Model.ResolvedModel, true
	case "model.resolved_model_availability":
		return c.Model.ResolvedAvailability, true
	case "model.sampling":
		value, err := samplingFingerprint(c.Model)
		return value, err == nil
	case "model.sampling_available":
		return fmt.Sprintf("%t", c.Model.SamplingAvailable), true
	case "model.sampling_availability":
		return c.Model.SamplingAvailability, true
	case "model.sampling_fingerprint":
		value, err := samplingFingerprint(c.Model)
		return value, err == nil
	case "prompt.text":
		return c.Prompt.Text, true
	case "prompt.source_path":
		return c.Prompt.SourcePath, true
	case "prompt.fingerprint":
		return c.Prompt.Fingerprint, true
	case "prompt.artifact_hash":
		return c.Prompt.ArtifactHash, true
	case "environment.metadata":
		value, err := environmentFingerprint(c.Environment)
		return value, err == nil
	case "environment.fingerprint":
		value, err := environmentFingerprint(c.Environment)
		return value, err == nil
	}
	return "", false
}

func pairConditionsCompatibility(e *Experiment, control, treatment *Condition) (bool, string) {
	if control == nil || treatment == nil {
		return false, "paired condition references are invalid"
	}
	if control.ID == treatment.ID {
		return false, "pair conditions are not distinct"
	}
	if control.Role != RoleControl || treatment.Role != RoleTreatment {
		return false, "pair is not control-to-treatment"
	}
	if control.Skill.Mode != SkillDisabled || treatment.Skill.Mode != SkillFull {
		return false, "paired control must disable Skill and treatment must enable full Skill"
	}
	if control.Agent.Adapter != treatment.Agent.Adapter ||
		control.Agent.AdapterVersion != treatment.Agent.AdapterVersion ||
		control.Agent.Profile != treatment.Agent.Profile {
		return false, "adapter identity or profile is not matched"
	}
	if !reflect.DeepEqual(control.Agent.ToolPermissions, treatment.Agent.ToolPermissions) {
		return false, "tool permission configuration is not matched"
	}
	leftConfig, err := agentConfigFingerprint(control.Agent)
	if err != nil {
		return false, "cannot fingerprint control agent configuration"
	}
	rightConfig, err := agentConfigFingerprint(treatment.Agent)
	if err != nil {
		return false, "cannot fingerprint treatment agent configuration"
	}
	if leftConfig != rightConfig {
		return false, "agent configuration fingerprint is not matched"
	}
	if control.Model.Provider != treatment.Model.Provider ||
		control.Model.RequestedModel != treatment.Model.RequestedModel {
		return false, "provider or requested model is not matched"
	}
	if control.Model.ResolvedAvailability != treatment.Model.ResolvedAvailability {
		return false, "resolved model availability is not matched"
	}
	if (control.Model.ResolvedModel == nil) != (treatment.Model.ResolvedModel == nil) {
		return false, "resolved model availability is not matched"
	}
	if control.Model.ResolvedModel != nil && *control.Model.ResolvedModel != *treatment.Model.ResolvedModel {
		return false, "resolved model is not matched"
	}
	if control.Model.SamplingAvailable != treatment.Model.SamplingAvailable {
		return false, "sampling availability is not matched"
	}
	if control.Model.SamplingAvailability != treatment.Model.SamplingAvailability {
		return false, "sampling availability metadata is not matched"
	}
	leftSampling, err := samplingFingerprint(control.Model)
	if err != nil {
		return false, "cannot fingerprint control sampling configuration"
	}
	rightSampling, err := samplingFingerprint(treatment.Model)
	if err != nil {
		return false, "cannot fingerprint treatment sampling configuration"
	}
	if leftSampling != rightSampling {
		return false, "sampling configuration is not matched"
	}
	if control.Prompt.Fingerprint != treatment.Prompt.Fingerprint {
		return false, "prompt fingerprint is not matched"
	}
	if control.Prompt.Text != treatment.Prompt.Text {
		return false, "prompt text is not matched"
	}
	if control.Prompt.ArtifactHash != treatment.Prompt.ArtifactHash {
		return false, "prompt artifact identity is not matched"
	}
	if control.Prompt.SourcePath != treatment.Prompt.SourcePath {
		return false, "prompt source path is not matched"
	}
	leftEnv, err := environmentFingerprint(control.Environment)
	if err != nil {
		return false, "cannot fingerprint control environment"
	}
	rightEnv, err := environmentFingerprint(treatment.Environment)
	if err != nil {
		return false, "cannot fingerprint treatment environment"
	}
	if leftEnv != rightEnv {
		return false, "environment fingerprint is not matched"
	}
	return true, ""
}

func pairIdentity(e *Experiment, repetition int) (string, string, error) {
	seedPart := ""
	if e.Randomization.Seed != nil {
		seedPart = *e.Randomization.Seed
	}
	pairID, err := StableID("pair", e.ID, fmt.Sprintf("%04d", repetition), e.Benchmark.FixtureManifestHash, seedPart)
	if err != nil {
		return "", "", err
	}
	parts := make([]string, 0, len(e.Pairing.Key)+1)
	for _, factor := range e.Pairing.Key {
		value, ok := pairingKeyFactorValue(e, factor)
		if !ok {
			return "", "", fmt.Errorf("unsupported pairing key factor %q", factor)
		}
		parts = append(parts, factor+"="+value)
	}
	parts = append(parts, fmt.Sprintf("repetition=%04d", repetition))
	return pairID, strings.Join(parts, "|"), nil
}

func pairingKeyFactorValue(e *Experiment, factor string) (string, bool) {
	switch factor {
	case "random.seed":
		if e.Randomization.Seed == nil {
			return "", true
		}
		return *e.Randomization.Seed, true
	case "randomization.algorithm":
		return e.Randomization.Algorithm, true
	case "randomization.algorithm_version":
		return fmt.Sprintf("%d", e.Randomization.AlgorithmVersion), true
	case "randomization.block_size":
		return fmt.Sprintf("%d", e.Randomization.BlockSize), true
	}
	return pairingFactorValue(e, &Condition{}, factor)
}

func BuildPairs(e *Experiment, set *TrialPlanSet) ([]PlannedPair, error) {
	if e == nil || set == nil {
		return nil, fmt.Errorf("experiment and trial plan set are required")
	}
	canonicalSet, err := expandTrialPlans(e)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(set, canonicalSet) {
		return nil, fmt.Errorf("trial plan set does not match canonical experiment expansion")
	}
	if e.Design.Type == DesignUnpaired {
		return []PlannedPair{}, nil
	}
	return buildPairsFromCanonicalSet(e, canonicalSet)
}

func buildPairsFromCanonicalSet(e *Experiment, set *TrialPlanSet) ([]PlannedPair, error) {
	if e == nil || set == nil {
		return nil, fmt.Errorf("experiment and trial plan set are required")
	}
	if e.Design.Type == DesignUnpaired {
		return []PlannedPair{}, nil
	}
	if set.ExperimentID != e.ID || set.ExperimentHash != e.ManifestHash {
		return nil, fmt.Errorf("trial plan set does not belong to experiment")
	}
	control := findCondition(e, e.Design.ControlID)
	if control == nil || control.Role != RoleControl {
		return nil, fmt.Errorf("paired control condition is invalid")
	}
	var treatment *Condition
	for i := range e.Conditions {
		if e.Conditions[i].Role == RoleTreatment {
			if treatment != nil {
				return nil, fmt.Errorf("paired designs require exactly one treatment condition")
			}
			treatment = &e.Conditions[i]
		}
	}
	if treatment == nil {
		return nil, fmt.Errorf("paired treatment condition is missing")
	}
	if ok, reason := pairConditionsCompatibility(e, control, treatment); !ok {
		return nil, fmt.Errorf("paired conditions are incompatible: %s", reason)
	}

	pairs := make([]PlannedPair, 0, e.Design.Repetitions)
	seenPairIDs := make(map[string]bool, e.Design.Repetitions)
	for repetition := 1; repetition <= e.Design.Repetitions; repetition++ {
		pairID, pairKey, err := pairIdentity(e, repetition)
		if err != nil {
			return nil, err
		}
		if seenPairIDs[pairID] {
			return nil, fmt.Errorf("duplicate derived pair ID %q", pairID)
		}
		seenPairIDs[pairID] = true
		leftTrialID, rightTrialID := "", ""
		for i := range set.Trials {
			trial := &set.Trials[i]
			if trial.Repetition != repetition {
				continue
			}
			switch trial.ConditionID {
			case control.ID:
				if leftTrialID != "" {
					return nil, fmt.Errorf("multiple control trials for pair repetition %d", repetition)
				}
				leftTrialID = trial.TrialID
			case treatment.ID:
				if rightTrialID != "" {
					return nil, fmt.Errorf("multiple treatment trials for pair repetition %d", repetition)
				}
				rightTrialID = trial.TrialID
			default:
				return nil, fmt.Errorf("unexpected condition %q in paired trial plan", trial.ConditionID)
			}
			if trial.PairID != pairID || trial.PairKey != pairKey {
				return nil, fmt.Errorf("trial %q pair identity does not match repetition %d", trial.TrialID, repetition)
			}
		}
		if leftTrialID == "" || rightTrialID == "" {
			return nil, fmt.Errorf("incomplete pair for repetition %d", repetition)
		}
		if leftTrialID == rightTrialID {
			return nil, fmt.Errorf("pair references the same trial twice")
		}
		pair := PlannedPair{
			SchemaVersion:      PairSchemaVersion,
			PairID:             pairID,
			ExperimentID:       e.ID,
			ExperimentHash:     e.ManifestHash,
			PairKey:            pairKey,
			LeftTrialID:        leftTrialID,
			RightTrialID:       rightTrialID,
			MatchedFactors:     append([]string(nil), e.Pairing.Match...),
			AllowedDifferences: append([]string(nil), e.Pairing.AllowedDiff...),
			State:              PairValidated,
			Valid:              true,
		}
		fingerprint, err := pairCompatibilityFingerprint(pair)
		if err != nil {
			return nil, err
		}
		pair.CompatibilityFingerprint = fingerprint
		pairs = append(pairs, pair)
	}
	if len(pairs) != e.Design.Repetitions {
		return nil, fmt.Errorf("pair count mismatch")
	}
	return pairs, nil
}

func pairCompatibilityFingerprint(pair PlannedPair) (string, error) {
	return SHA256Canonical(struct {
		SchemaVersion      int       `json:"schema_version"`
		ExperimentID       string    `json:"experiment_id"`
		ExperimentHash     string    `json:"experiment_hash"`
		PairID             string    `json:"pair_id"`
		PairKey            string    `json:"pair_key"`
		LeftTrialID        string    `json:"left_trial_id"`
		RightTrialID       string    `json:"right_trial_id"`
		MatchedFactors     []string  `json:"matched_factors"`
		AllowedDifferences []string  `json:"allowed_differences"`
		State              PairState `json:"state"`
		Valid              bool      `json:"valid"`
	}{
		pair.SchemaVersion, pair.ExperimentID, pair.ExperimentHash, pair.PairID, pair.PairKey,
		pair.LeftTrialID, pair.RightTrialID, pair.MatchedFactors, pair.AllowedDifferences, pair.State, pair.Valid,
	})
}

func PairCompatibility(e *Experiment, leftTrialID, rightTrialID string, set *TrialPlanSet) (bool, string) {
	if e == nil || set == nil {
		return false, "paired experiment or trial plan set is missing"
	}
	if leftTrialID == "" || rightTrialID == "" || leftTrialID == rightTrialID {
		return false, "paired trial identities are invalid"
	}
	if e.Design.Type != DesignPaired {
		return false, "experiment is not a paired design"
	}
	canonicalSet, err := expandTrialPlans(e)
	if err != nil {
		return false, "experiment cannot be expanded canonically"
	}
	if !reflect.DeepEqual(set, canonicalSet) {
		return false, "trial plan set does not match canonical experiment expansion"
	}
	pairs, err := buildPairsFromCanonicalSet(e, canonicalSet)
	if err != nil {
		return false, err.Error()
	}
	for i := range pairs {
		if pairs[i].LeftTrialID == leftTrialID && pairs[i].RightTrialID == rightTrialID {
			return true, ""
		}
	}
	for i := range pairs {
		if pairs[i].LeftTrialID == rightTrialID && pairs[i].RightTrialID == leftTrialID {
			return false, "pair orientation is not control-to-treatment"
		}
	}
	return false, "trial plans are not a canonical control-to-treatment pair"
}

func pairByTrial(pairs []PlannedPair, trialID string) (PlannedPair, bool) {
	for _, pair := range pairs {
		if pair.LeftTrialID == trialID || pair.RightTrialID == trialID {
			return pair, true
		}
	}
	return PlannedPair{}, false
}
