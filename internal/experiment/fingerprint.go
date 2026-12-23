package experiment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sha256CanonicalBytes(v any) ([]byte, error) {
	data, err := canonicalJSON(v)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return sum[:], nil
}

func SHA256Canonical(v any) (string, error) {
	sum, err := sha256CanonicalBytes(v)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum), nil
}

func agentConfigFingerprint(agent AgentConfiguration) (string, error) {
	return SHA256Canonical(struct {
		Adapter     string           `json:"adapter"`
		Version     string           `json:"adapter_version,omitempty"`
		Profile     string           `json:"profile,omitempty"`
		Permissions []PermissionRule `json:"tool_permissions,omitempty"`
	}{agent.Adapter, agent.AdapterVersion, agent.Profile, agent.ToolPermissions})
}

func samplingFingerprint(model ModelConfiguration) (string, error) {
	if !model.SamplingAvailable {
		return "", nil
	}
	sum, err := sha256CanonicalBytes(model.Sampling)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum), nil
}

func environmentFingerprint(env EnvironmentConfiguration) (string, error) {
	metadata := env.Metadata
	if metadata == nil {
		metadata = map[string]string{}
	}
	sum, err := sha256CanonicalBytes(metadata)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum), nil
}

// ValidatePersistedManifest validates a decoded persisted manifest and verifies
// that its persisted manifest, structural, and condition fingerprints match
// values recomputed from the manifest content. It does not mutate e.
func ValidatePersistedManifest(e *Experiment) error {
	if err := Validate(e); err != nil {
		return err
	}
	return validatePersistedFingerprints(e)
}

func validatePersistedFingerprints(e *Experiment) error {
	if e.ManifestHash == "" || e.StructuralHash == "" {
		return fmt.Errorf("%w: manifest structural hashes missing", ErrCorrupt)
	}
	if !digestPattern.MatchString(e.ManifestHash) {
		return fmt.Errorf("%w: malformed manifest_hash", ErrCorrupt)
	}
	if !digestPattern.MatchString(e.StructuralHash) {
		return fmt.Errorf("%w: malformed structural_hash", ErrCorrupt)
	}
	expected := *e
	expected.Conditions = append([]Condition(nil), e.Conditions...)
	if err := expected.FillFingerprints(); err != nil {
		return fmt.Errorf("%w: cannot recompute manifest fingerprints: %v", ErrCorrupt, err)
	}
	if e.ManifestHash != expected.ManifestHash {
		return fmt.Errorf("%w: manifest hash mismatch", ErrCorrupt)
	}
	if e.StructuralHash != expected.StructuralHash {
		return fmt.Errorf("%w: structural fingerprint mismatch", ErrCorrupt)
	}
	for i := range e.Conditions {
		persisted := &e.Conditions[i]
		recomputed := &expected.Conditions[i]
		if persisted.Agent.ConfigFingerprint == "" {
			return fmt.Errorf("%w: condition fingerprint missing for %q", ErrCorrupt, persisted.ID)
		}
		if !digestPattern.MatchString(persisted.Agent.ConfigFingerprint) {
			return fmt.Errorf("%w: malformed condition agent fingerprint for %q", ErrCorrupt, persisted.ID)
		}
		if persisted.Environment.Fingerprint == "" {
			return fmt.Errorf("%w: condition fingerprint missing for %q", ErrCorrupt, persisted.ID)
		}
		if !digestPattern.MatchString(persisted.Environment.Fingerprint) {
			return fmt.Errorf("%w: malformed condition environment fingerprint for %q", ErrCorrupt, persisted.ID)
		}
		if recomputed.Model.SamplingFingerprint != "" {
			if persisted.Model.SamplingFingerprint == "" {
				return fmt.Errorf("%w: condition fingerprint missing for %q", ErrCorrupt, persisted.ID)
			}
			if !digestPattern.MatchString(persisted.Model.SamplingFingerprint) {
				return fmt.Errorf("%w: malformed condition sampling fingerprint for %q", ErrCorrupt, persisted.ID)
			}
		} else if persisted.Model.SamplingFingerprint != "" && !digestPattern.MatchString(persisted.Model.SamplingFingerprint) {
			return fmt.Errorf("%w: malformed condition sampling fingerprint for %q", ErrCorrupt, persisted.ID)
		}
		if persisted.Agent.ConfigFingerprint != recomputed.Agent.ConfigFingerprint ||
			persisted.Model.SamplingFingerprint != recomputed.Model.SamplingFingerprint ||
			persisted.Environment.Fingerprint != recomputed.Environment.Fingerprint {
			return fmt.Errorf("%w: condition fingerprint mismatch for %q", ErrCorrupt, persisted.ID)
		}
	}
	return nil
}

func (e *Experiment) FillFingerprints() error {
	for i := range e.Conditions {
		c := &e.Conditions[i]
		if c.Prompt.Text != "" {
			sum := sha256.Sum256([]byte(c.Prompt.Text))
			textHash := hex.EncodeToString(sum[:])
			if c.Prompt.Fingerprint != textHash {
				return fmt.Errorf("prompt fingerprint mismatch for condition %q", c.ID)
			}
		}
		config, err := agentConfigFingerprint(c.Agent)
		if err != nil {
			return err
		}
		c.Agent.ConfigFingerprint = config

		sampling, err := samplingFingerprint(c.Model)
		if err != nil {
			return err
		}
		c.Model.SamplingFingerprint = sampling

		env, err := environmentFingerprint(c.Environment)
		if err != nil {
			return err
		}
		c.Environment.Fingerprint = env
	}

	copyExperiment := *e
	copyExperiment.CreatedAt = time.Time{}
	copyExperiment.ManifestHash = ""
	copyExperiment.StructuralHash = ""
	hash, err := SHA256Canonical(copyExperiment)
	if err != nil {
		return err
	}
	e.ManifestHash = hash

	structural, err := SHA256Canonical(struct {
		Benchmark     BenchmarkRef        `json:"benchmark"`
		Design        Design              `json:"design"`
		Pairing       PairingPolicy       `json:"pairing"`
		Randomization RandomizationPolicy `json:"randomization"`
		Conditions    []Condition         `json:"conditions"`
		Execution     ExecutionPolicy     `json:"execution"`
		Analysis      AnalysisMetadata    `json:"analysis"`
	}{e.Benchmark, e.Design, e.Pairing, e.Randomization, e.Conditions, e.Execution, e.Analysis})
	if err != nil {
		return err
	}
	e.StructuralHash = structural
	return nil
}

func ConditionFingerprint(c Condition) (string, error) {
	copyC := c
	copyC.Agent.ConfigFingerprint = ""
	copyC.Model.SamplingFingerprint = ""
	copyC.Environment.Fingerprint = ""
	return SHA256Canonical(copyC)
}

func StableID(prefix string, parts ...string) (string, error) {
	if prefix == "" {
		return "", fmt.Errorf("stable ID prefix is required")
	}
	var buf bytes.Buffer
	for i, part := range parts {
		fmt.Fprintf(&buf, "%d:%d:%s\n", i, len(part), part)
	}
	sum := sha256.Sum256(buf.Bytes())
	return prefix + "-" + hex.EncodeToString(sum[:8]), nil
}

func SortedStringKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
