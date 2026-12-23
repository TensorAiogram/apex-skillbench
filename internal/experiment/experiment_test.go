package experiment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func validExperiment() *Experiment {
	seed := "fixed-seed"
	prompt := "Fix the greeting function."
	promptFingerprint := sha256TestString(prompt)
	return &Experiment{
		SchemaVersion: SchemaVersion,
		ID:            "greeting-skill-v1",
		Name:          "Greeting skill comparison",
		Description:   "Test control versus one Skill",
		Benchmark: BenchmarkRef{
			SuiteID:             "agent-fix",
			SuiteVersion:        "1.0.0",
			SuiteHash:           strings.Repeat("1", 64),
			TaskID:              "fix-greeting",
			TaskDefinitionHash:  strings.Repeat("2", 64),
			FixtureManifestHash: strings.Repeat("3", 64),
		},
		Design: Design{Type: DesignPaired, Repetitions: 4, ControlID: "control"},
		Pairing: PairingPolicy{
			Mode:        DesignPaired,
			Key:         []string{"benchmark.task_id", "benchmark.fixture_manifest_hash", "random.seed"},
			Match:       []string{"benchmark.task_id", "benchmark.fixture_manifest_hash", "model.requested_model", "agent.adapter", "environment.fingerprint"},
			AllowedDiff: []string{"condition.skill"},
		},
		Randomization: RandomizationPolicy{Algorithm: RandomizationAlgorithm, AlgorithmVersion: RandomizationAlgorithmVersion, Seed: &seed, BlockSize: 2},
		Conditions: []Condition{
			{ID: "control", Role: RoleControl, Label: "No Skill", Agent: AgentConfiguration{Adapter: "opencode", AdapterVersion: "2.6.7", Profile: "apex-benchmark", ToolPermissions: []PermissionRule{{Action: "shell", Effect: "deny", Resource: "*"}}}, Model: ModelConfiguration{Provider: "example-provider", RequestedModel: "example/model-a", SamplingAvailable: true, Sampling: map[string]any{"temperature": 0, "top_p": 1, "seed": 1234}}, Skill: SkillConfiguration{Mode: SkillDisabled}, Prompt: PromptConfiguration{Text: prompt, Fingerprint: promptFingerprint}, Environment: EnvironmentConfiguration{Metadata: map[string]string{"os": "linux", "arch": "amd64"}}},
			{ID: "treatment-full", Role: RoleTreatment, Label: "Full Skill", Agent: AgentConfiguration{Adapter: "opencode", AdapterVersion: "2.6.7", Profile: "apex-benchmark", ToolPermissions: []PermissionRule{{Action: "shell", Effect: "deny", Resource: "*"}}}, Model: ModelConfiguration{Provider: "example-provider", RequestedModel: "example/model-a", SamplingAvailable: true, Sampling: map[string]any{"temperature": 0, "top_p": 1, "seed": 1234}}, Skill: SkillConfiguration{Mode: SkillFull, SourcePath: "skills/greeting", SourceHash: strings.Repeat("4", 64), ArtifactHash: strings.Repeat("5", 64)}, Prompt: PromptConfiguration{Text: prompt, Fingerprint: promptFingerprint}, Environment: EnvironmentConfiguration{Metadata: map[string]string{"os": "linux", "arch": "amd64"}}},
		},
		Execution: ExecutionPolicy{PerTrialTimeoutSeconds: 120, ExperimentTimeoutSeconds: 3600, MaxConcurrency: 2, ContinueOnFailure: true},
		Analysis:  AnalysisMetadata{PrimaryMetric: "task_success", Notes: "Planning metadata only"},
	}
}

func sha256TestString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func stringPointer(s string) *string { return &s }

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sidecarPath(path string) string {
	return strings.TrimSuffix(path, ".json") + ".sha256"
}

func writeSidecarForFile(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeHashAtomic(sidecarPath(path), data); err != nil {
		t.Fatal(err)
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	data, err := MarshalJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func rewriteJSONMap(t *testing.T, path string, mutate func(map[string]any)) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatal(err)
	}
	mutate(obj)
	out, err := MarshalJSON(obj)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
	writeSidecarForFile(t, path)
}

func persistManifest(t *testing.T, apex string, e *Experiment) (*TrialPlanSet, []PlannedPair, string) {
	t.Helper()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	root, err := ExperimentRoot(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	return set, pairs, root
}

func persistPlanning(t *testing.T, apex string, e *Experiment) (*TrialPlanSet, []PlannedPair, string) {
	t.Helper()
	set, pairs, root := persistManifest(t, apex, e)
	if err := WritePlanningSet(apex, e.ID, set, pairs); err != nil {
		t.Fatal(err)
	}
	return set, pairs, root
}

func TestParseStrictYAMLAndUnknownField(t *testing.T) {
	yaml := `schema_version: 1
id: greeting-skill-v1
name: Greeting skill comparison
benchmark:
  suite_id: agent-fix
  suite_hash: ` + strings.Repeat("1", 64) + `
  task_id: fix-greeting
  task_definition_hash: ` + strings.Repeat("2", 64) + `
  fixture_manifest_hash: ` + strings.Repeat("3", 64) + `
design:
  type: unpaired
  repetitions: 2
  control_id: control
pairing:
  mode: unpaired
randomization:
  algorithm: block_shuffle_v1
  algorithm_version: 1
  seed: abc
  block_size: 2
conditions:
  - id: control
    role: control
    agent:
      adapter: opencode
    model:
      provider: example-provider
      requested_model: example/model-a
      sampling_available: true
      sampling:
        temperature: 0
    skill:
      mode: disabled
    prompt:
      text: Fix the greeting function.
      fingerprint: ` + sha256TestString("Fix the greeting function.") + `
    environment:
      metadata:
        os: linux
  - id: treatment-full
    role: treatment
    agent:
      adapter: opencode
    model:
      provider: example-provider
      requested_model: example/model-a
      sampling_available: true
      sampling:
        temperature: 0
    skill:
      mode: full
      source_hash: ` + strings.Repeat("4", 64) + `
      artifact_hash: ` + strings.Repeat("5", 64) + `
    prompt:
      text: Fix the greeting function.
      fingerprint: ` + sha256TestString("Fix the greeting function.") + `
    environment:
      metadata:
        os: linux
execution:
  per_trial_timeout_seconds: 120
  experiment_timeout_seconds: 3600
  max_concurrency: 2
  continue_on_failure: true
`
	e, err := ParseYAML([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(e); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Expand(e); err != nil {
		t.Fatal(err)
	}
	unknown := strings.Replace(yaml, "name: Greeting skill comparison", "name: Greeting skill comparison\nunexpected: true", 1)
	if _, err := ParseYAML([]byte(unknown)); err == nil {
		t.Fatal("unknown YAML field accepted")
	}
}

func TestDuplicateYAMLKeyRejected(t *testing.T) {
	yaml := "schema_version: 1\nid: duplicate\nid: duplicate-two\nname: Duplicate\n"
	if _, err := ParseYAML([]byte(yaml)); err == nil {
		t.Fatal("duplicate YAML key accepted")
	}
}

func TestMultipleDocumentAliasCustomTagAndOversizedYAMLRejected(t *testing.T) {
	multi := "schema_version: 1\n---\nschema_version: 2\n"
	if _, err := ParseYAML([]byte(multi)); err == nil {
		t.Fatal("multiple YAML documents accepted")
	}
	alias := "schema_version: 1\nname: &name Example\ndescription: *name\n"
	if _, err := ParseYAML([]byte(alias)); err == nil {
		t.Fatal("YAML alias/anchor accepted")
	}
	customTag := "schema_version: 1\nname: !custom Example\n"
	if _, err := ParseYAML([]byte(customTag)); err == nil {
		t.Fatal("custom YAML tag accepted")
	}
	deep := "name: " + strings.Repeat("[", 70) + strings.Repeat("]", 70)
	if _, err := ParseYAML([]byte(deep)); err == nil {
		t.Fatal("deeply nested YAML accepted")
	}
	content := make([]byte, MaxExperimentYAMLBytes+1)
	for i := range content {
		content[i] = ' '
	}
	if _, err := ParseYAML(content); err == nil {
		t.Fatal("oversized YAML accepted")
	}
}

func TestStableFingerprintAndExpansion(t *testing.T) {
	e := validExperiment()
	setA, pairsA, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	setB, pairsB, err := Expand(validExperiment())
	if err != nil {
		t.Fatal(err)
	}
	if setA.PlanHash != setB.PlanHash {
		t.Fatalf("plan hash changed: %s != %s", setA.PlanHash, setB.PlanHash)
	}
	if len(setA.Trials) != 8 {
		t.Fatalf("trial count = %d", len(setA.Trials))
	}
	if len(pairsA) != 4 || len(pairsB) != 4 {
		t.Fatalf("pair counts = %d, %d", len(pairsA), len(pairsB))
	}
	for i := range pairsA {
		if !pairsA[i].Valid || pairsA[i].State != PairValidated {
			t.Fatalf("pair not validated: %+v", pairsA[i])
		}
		if pairsA[i].CompatibilityFingerprint == "" {
			t.Fatalf("pair compatibility fingerprint missing: %+v", pairsA[i])
		}
		if pairsA[i].PairID != pairsB[i].PairID {
			t.Fatalf("pair mismatch: %+v vs %+v", pairsA[i], pairsB[i])
		}
	}
	for i := range setA.Trials {
		trial := setA.Trials[i]
		if trial.OriginalOrder != i {
			t.Fatalf("original order = %d at %d", trial.OriginalOrder, i)
		}
		entry, ok := setA.Trials[i], true
		_ = entry
		copyTrial := trial
		copyTrial.PlanFingerprint = ""
		fp, err := SHA256Canonical(copyTrial)
		if err != nil {
			t.Fatal(err)
		}
		if fp != trial.PlanFingerprint {
			t.Fatalf("plan fingerprint does not cover final planned order for %s", trial.TrialID)
		}
		if !ok {
			t.Fatal("unreachable")
		}
	}
	if setA.Randomization.UnitType != "pair" {
		t.Fatalf("unit type = %q", setA.Randomization.UnitType)
	}
	if len(setA.Randomization.Blocks) != 2 {
		t.Fatalf("blocks = %+v", setA.Randomization.Blocks)
	}
}

func TestUnpairedDesignCreatesNoPairs(t *testing.T) {
	e := validExperiment()
	e.Design.Type = DesignUnpaired
	e.Pairing.Mode = DesignUnpaired
	e.Pairing.Match = nil
	e.Pairing.AllowedDiff = nil
	e.Pairing.Key = nil
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 0 {
		t.Fatalf("unpaired experiment manufactured pairs: %+v", pairs)
	}
	if len(set.Trials) != 8 {
		t.Fatalf("trial count = %d", len(set.Trials))
	}
}

func TestPairedBlockSizeAndDesignValidation(t *testing.T) {
	e := validExperiment()
	e.Randomization.BlockSize = 2
	if err := Validate(e); err != nil {
		t.Fatalf("paired block_size 2 rejected: %v", err)
	}
	e.Randomization.BlockSize = 0
	if err := Validate(e); err == nil {
		t.Fatal("block_size 0 accepted")
	}
	e = validExperiment()
	e.Conditions = append(e.Conditions, Condition{ID: "treatment-alt", Role: RoleTreatment, Agent: e.Conditions[1].Agent, Model: e.Conditions[1].Model, Skill: e.Conditions[1].Skill, Prompt: e.Conditions[1].Prompt, Environment: e.Conditions[1].Environment})
	if err := Validate(e); err == nil {
		t.Fatal("multiple-treatment paired design accepted")
	}
	e = validExperiment()
	e.Randomization.Seed = nil
	if err := Validate(e); err == nil {
		t.Fatal("seedless paired experiment accepted")
	}
	if _, _, err := Expand(e); err == nil {
		t.Fatal("seedless paired experiment expanded")
	}
	e = validExperiment()
	e.Randomization.AlgorithmVersion = 2
	if err := Validate(e); err == nil {
		t.Fatal("unsupported algorithm version accepted")
	}
	e = validExperiment()
	e.Randomization.Algorithm = "other"
	if err := Validate(e); err == nil {
		t.Fatal("unsupported algorithm accepted")
	}
}

func TestPairCompatibilityAdversarialDimensions(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Experiment)
	}{
		{"prompt identity", func(e *Experiment) {
			e.Conditions[1].Prompt.Text = "Different prompt."
			e.Conditions[1].Prompt.Fingerprint = sha256TestString("Different prompt.")
		}},
		{"prompt source path", func(e *Experiment) {
			for i, path := range []string{"prompts/a.md", "prompts/b.md"} {
				e.Conditions[i].Prompt.SourcePath = path
				e.Conditions[i].Prompt.ArtifactHash = strings.Repeat("a", 64)
			}
		}},
		{"prompt artifact hash", func(e *Experiment) {
			for i, hash := range []string{strings.Repeat("a", 64), strings.Repeat("b", 64)} {
				e.Conditions[i].Prompt.SourcePath = "prompts/task.md"
				e.Conditions[i].Prompt.ArtifactHash = hash
			}
		}},
		{"provider", func(e *Experiment) { e.Conditions[1].Model.Provider = "other-provider" }},
		{"requested model", func(e *Experiment) { e.Conditions[1].Model.RequestedModel = "example/model-b" }},
		{"resolved model", func(e *Experiment) {
			resolvedA, resolvedB := "example/model-a", "example/model-b"
			e.Conditions[0].Model.ResolvedAvailability = "available"
			e.Conditions[1].Model.ResolvedAvailability = "available"
			e.Conditions[0].Model.ResolvedModel = &resolvedA
			e.Conditions[1].Model.ResolvedModel = &resolvedB
		}},
		{"sampling", func(e *Experiment) {
			e.Conditions[1].Model.Sampling = map[string]any{"temperature": 1, "top_p": 1, "seed": 1234}
		}},
		{"sampling availability", func(e *Experiment) {
			e.Conditions[1].Model.SamplingAvailable = false
			e.Conditions[1].Model.Sampling = nil
		}},
		{"sampling availability metadata", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Model.SamplingAvailable = false
				e.Conditions[i].Model.Sampling = nil
			}
			e.Conditions[0].Model.SamplingAvailability = "unknown"
			e.Conditions[1].Model.SamplingAvailability = "unavailable"
		}},
		{"resolved model availability", func(e *Experiment) {
			resolved := "example/model-a"
			e.Conditions[0].Model.ResolvedAvailability = "unknown"
			e.Conditions[1].Model.ResolvedAvailability = "available"
			e.Conditions[1].Model.ResolvedModel = &resolved
		}},
		{"environment", func(e *Experiment) {
			e.Conditions[1].Environment.Metadata = map[string]string{"os": "windows", "arch": "amd64"}
		}},
		{"tool permissions", func(e *Experiment) {
			e.Conditions[1].Agent.ToolPermissions = []PermissionRule{{Action: "shell", Effect: "allow", Resource: "*"}}
		}},
		{"adapter", func(e *Experiment) { e.Conditions[1].Agent.Adapter = "other-adapter" }},
		{"adapter version", func(e *Experiment) { e.Conditions[1].Agent.AdapterVersion = "9.9.9" }},
		{"agent profile", func(e *Experiment) { e.Conditions[1].Agent.Profile = "other-profile" }},
		{"control skill policy", func(e *Experiment) {
			e.Conditions[0].Skill = SkillConfiguration{Mode: SkillFull, SourceHash: strings.Repeat("6", 64), ArtifactHash: strings.Repeat("7", 64)}
		}},
		{"treatment skill policy", func(e *Experiment) {
			e.Conditions[1].Skill = SkillConfiguration{Mode: SkillDisabled}
		}},
		{"declared match factor differs", func(e *Experiment) {
			e.Pairing.Match = append(e.Pairing.Match, "model.provider")
			e.Conditions[1].Model.Provider = "other-provider"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := validExperiment()
			tc.mutate(e)
			if err := Validate(e); err == nil {
				t.Fatal("incompatible paired experiment passed validation")
			}
			if _, _, err := Expand(e); err == nil {
				t.Fatal("incompatible paired experiment expanded")
			}
		})
	}
}

func TestPairingPolicyFactorValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Experiment)
	}{
		{"missing key", func(e *Experiment) { e.Pairing.Key = nil }},
		{"missing match", func(e *Experiment) { e.Pairing.Match = nil }},
		{"missing allowed differences", func(e *Experiment) { e.Pairing.AllowedDiff = nil }},
		{"unknown key factor", func(e *Experiment) { e.Pairing.Key = append(e.Pairing.Key, "unknown.factor") }},
		{"unknown match factor", func(e *Experiment) { e.Pairing.Match = append(e.Pairing.Match, "unknown.factor") }},
		{"unknown allowed difference", func(e *Experiment) { e.Pairing.AllowedDiff = append(e.Pairing.AllowedDiff, "unknown.factor") }},
		{"duplicate match factor", func(e *Experiment) { e.Pairing.Match = append(e.Pairing.Match, "agent.adapter") }},
		{"overlap match and allowed difference", func(e *Experiment) {
			e.Pairing.AllowedDiff = append(e.Pairing.AllowedDiff, "model.requested_model")
		}},
		{"unpaired with pairing fields", func(e *Experiment) {
			e.Design.Type = DesignUnpaired
			e.Pairing.Mode = DesignUnpaired
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := validExperiment()
			tc.mutate(e)
			if err := Validate(e); err == nil {
				t.Fatal("invalid pairing policy accepted")
			}
		})
	}
}

func TestPromptSkillSamplingAndPermissionValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Experiment)
	}{
		{"source prompt without artifact hash", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Prompt = PromptConfiguration{SourcePath: "prompts/task.md", Fingerprint: strings.Repeat("a", 64)}
			}
		}},
		{"source prompt with mismatched artifact hash", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Prompt = PromptConfiguration{SourcePath: "prompts/task.md", Fingerprint: strings.Repeat("a", 64), ArtifactHash: strings.Repeat("b", 64)}
			}
		}},
		{"prompt path traversal", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Prompt.SourcePath = "../escape"
			}
		}},
		{"prompt absolute path", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Prompt.SourcePath = "/tmp/prompt"
			}
		}},
		{"prompt control character", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Prompt.SourcePath = "prompts/\nfile"
			}
		}},
		{"prompt text too large", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Prompt.Text = strings.Repeat("a", MaxPromptTextBytes+1)
			}
		}},
		{"adapter whitespace only", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Agent.Adapter = "   "
			}
		}},
		{"environment control key", func(e *Experiment) {
			e.Conditions[0].Environment.Metadata["bad\nkey"] = "value"
		}},
		{"environment control value", func(e *Experiment) {
			e.Conditions[0].Environment.Metadata["os"] = "linux\nbad"
		}},
		{"skill source path traversal", func(e *Experiment) { e.Conditions[1].Skill.SourcePath = "../skill" }},
		{"skill absolute source path", func(e *Experiment) { e.Conditions[1].Skill.SourcePath = "/tmp/skill" }},
		{"disabled skill with hashes", func(e *Experiment) {
			e.Conditions[0].Skill.SourceHash = strings.Repeat("1", 64)
		}},
		{"sampling available with empty map", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Model.SamplingAvailable = true
				e.Conditions[i].Model.Sampling = map[string]any{}
			}
		}},
		{"sampling unavailable with values", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Model.SamplingAvailable = false
			}
		}},
		{"sampling availability contradiction", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Model.SamplingAvailability = "unknown"
			}
		}},
		{"sampling NaN", func(e *Experiment) {
			e.Conditions[0].Model.Sampling["temperature"] = math.NaN()
			e.Conditions[1].Model.Sampling["temperature"] = math.NaN()
		}},
		{"permission unknown action", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Agent.ToolPermissions = []PermissionRule{{Action: "unknown", Effect: "deny", Resource: "*"}}
			}
		}},
		{"permission empty resource", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Agent.ToolPermissions = []PermissionRule{{Action: "shell", Effect: "deny", Resource: ""}}
			}
		}},
		{"permission wildcard resource", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Agent.ToolPermissions = []PermissionRule{{Action: "*", Effect: "deny", Resource: "shell"}}
			}
		}},
		{"permission duplicate", func(e *Experiment) {
			rule := PermissionRule{Action: "shell", Effect: "deny", Resource: "*"}
			for i := range e.Conditions {
				e.Conditions[i].Agent.ToolPermissions = []PermissionRule{rule, rule}
			}
		}},
		{"permission unsorted", func(e *Experiment) {
			for i := range e.Conditions {
				e.Conditions[i].Agent.ToolPermissions = []PermissionRule{
					{Action: "shell", Effect: "deny", Resource: "*"},
					{Action: "read", Effect: "allow", Resource: "*"},
				}
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := validExperiment()
			tc.mutate(e)
			if err := Validate(e); err == nil {
				t.Fatal("invalid condition configuration accepted")
			}
		})
	}

	e := validExperiment()
	for i := range e.Conditions {
		e.Conditions[i].Prompt = PromptConfiguration{SourcePath: "prompts/task.md", Fingerprint: strings.Repeat("a", 64), ArtifactHash: strings.Repeat("a", 64)}
	}
	if err := Validate(e); err != nil {
		t.Fatalf("valid source-only prompt identity rejected: %v", err)
	}
}

func TestRandomizationKnownVectorReproducibilityAndPairIntegrity(t *testing.T) {
	units := []RandomizationUnit{
		{UnitID: "pair-1", Type: "pair", TrialIDs: []string{"control-1", "treatment-1"}},
		{UnitID: "pair-2", Type: "pair", TrialIDs: []string{"control-2", "treatment-2"}},
		{UnitID: "pair-3", Type: "pair", TrialIDs: []string{"control-3", "treatment-3"}},
		{UnitID: "pair-4", Type: "pair", TrialIDs: []string{"control-4", "treatment-4"}},
	}
	policy := RandomizationPolicy{Algorithm: RandomizationAlgorithm, AlgorithmVersion: RandomizationAlgorithmVersion, Seed: stringPointer("known-vector"), BlockSize: 2}
	first, firstRecord, err := ApplyRandomizationUnits(policy, units)
	if err != nil {
		t.Fatal(err)
	}
	again, againRecord, err := ApplyRandomizationUnits(policy, units)
	if err != nil {
		t.Fatal(err)
	}
	wantUnits := []string{"pair-2", "pair-1", "pair-4", "pair-3"}
	if !equalStrings(firstRecord.RandomizedUnitOrder, wantUnits) {
		t.Fatalf("known-vector unit order = %v, want %v", firstRecord.RandomizedUnitOrder, wantUnits)
	}
	wantTrials := []string{"control-2", "treatment-2", "control-1", "treatment-1", "control-4", "treatment-4", "control-3", "treatment-3"}
	if !equalStrings(first, wantTrials) {
		t.Fatalf("known-vector trial order = %v, want %v", first, wantTrials)
	}
	if !equalStrings(first, again) || !reflect.DeepEqual(firstRecord, againRecord) {
		t.Fatal("same seed randomization is not reproducible")
	}
	if !equalStrings(firstRecord.OriginalTrialOrder, []string{"control-1", "treatment-1", "control-2", "treatment-2", "control-3", "treatment-3", "control-4", "treatment-4"}) {
		t.Fatalf("original trial order = %v", firstRecord.OriginalTrialOrder)
	}
	if len(firstRecord.Blocks) != 2 || !equalStrings(firstRecord.Blocks[0].OriginalUnitOrder, []string{"pair-1", "pair-2"}) || !equalStrings(firstRecord.Blocks[0].RandomizedUnitOrder, []string{"pair-2", "pair-1"}) {
		t.Fatalf("blocks = %+v", firstRecord.Blocks)
	}
	for i := 0; i+1 < len(first); i += 2 {
		if !strings.HasPrefix(first[i], "control-") || !strings.HasPrefix(first[i+1], "treatment-") || strings.TrimPrefix(first[i], "control-") != strings.TrimPrefix(first[i+1], "treatment-") {
			t.Fatalf("pair members were split or reordered: %v", first)
		}
	}
	otherPolicy := policy
	otherPolicy.Seed = stringPointer("seed-a")
	other, _, err := ApplyRandomizationUnits(otherPolicy, units)
	if err != nil {
		t.Fatal(err)
	}
	if equalStrings(first, other) {
		t.Fatal("different seeds produced identical order for known vector")
	}
}

func TestRandomizationRejectsInvalidPoliciesAndUnits(t *testing.T) {
	base := RandomizationPolicy{Algorithm: RandomizationAlgorithm, AlgorithmVersion: RandomizationAlgorithmVersion, Seed: stringPointer("seed"), BlockSize: 2}
	validUnits := []RandomizationUnit{
		{UnitID: "u1", Type: "pair", TrialIDs: []string{"t1", "t2"}},
		{UnitID: "u2", Type: "pair", TrialIDs: []string{"t3", "t4"}},
	}
	if _, _, err := ApplyRandomizationUnits(base, validUnits); err != nil {
		t.Fatalf("valid baseline units rejected: %v", err)
	}
	policyCases := []RandomizationPolicy{
		{Algorithm: RandomizationAlgorithm, AlgorithmVersion: 2, Seed: base.Seed, BlockSize: 2},
		{Algorithm: "other", AlgorithmVersion: 1, Seed: base.Seed, BlockSize: 2},
		{Algorithm: RandomizationAlgorithm, AlgorithmVersion: 1, Seed: nil, BlockSize: 2},
		{Algorithm: RandomizationAlgorithm, AlgorithmVersion: 1, Seed: base.Seed, BlockSize: 0},
	}
	for i, policy := range policyCases {
		if _, _, err := ApplyRandomizationUnits(policy, validUnits); err == nil {
			t.Fatalf("invalid policy %d accepted", i)
		}
	}
	unitCases := []struct {
		units []RandomizationUnit
		want  string
	}{
		{nil, "randomization units are required"},
		{[]RandomizationUnit{{UnitID: "", Type: "pair", TrialIDs: []string{"t1", "t2"}}}, "has no ID"},
		{[]RandomizationUnit{{UnitID: "u1", Type: "pair", TrialIDs: nil}}, "has no trials"},
		{[]RandomizationUnit{{UnitID: "u1", Type: "pair", TrialIDs: []string{"t1", "t2"}}, {UnitID: "u1", Type: "pair", TrialIDs: []string{"t3", "t4"}}}, "duplicate randomization unit ID"},
		{[]RandomizationUnit{{UnitID: "u1", Type: "pair", TrialIDs: []string{"t1", "t2"}}, {UnitID: "u2", Type: "pair", TrialIDs: []string{"t2", "t3"}}}, "appears in more than one randomization unit"},
		{[]RandomizationUnit{{UnitID: "u1", Type: "pair", TrialIDs: []string{"t1", "t1"}}}, "appears in more than one randomization unit"},
		{[]RandomizationUnit{{UnitID: "u1", Type: "pair", TrialIDs: []string{"t1", "t2"}}, {UnitID: "u2", Type: "trial", TrialIDs: []string{"t3"}}}, "mix unit types"},
	}
	for i, tc := range unitCases {
		_, _, err := ApplyRandomizationUnits(base, tc.units)
		if err == nil {
			t.Fatalf("invalid unit set %d accepted", i)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("invalid unit set %d error = %q, want substring %q", i, err, tc.want)
		}
	}
}

func TestPairedRandomizationShufflesCompletePairUnits(t *testing.T) {
	e := validExperiment()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if equalStrings(set.Randomization.OriginalUnitOrder, set.Randomization.RandomizedUnitOrder) {
		t.Fatalf("paired randomization did not change pair order: %v", set.Randomization.RandomizedUnitOrder)
	}
	if len(pairs) != 4 || len(set.Randomization.Blocks) != 2 {
		t.Fatalf("pairs=%d blocks=%+v", len(pairs), set.Randomization.Blocks)
	}
	positions := make(map[string]int, len(set.Randomization.RandomizedExecutionOrder))
	for i, trialID := range set.Randomization.RandomizedExecutionOrder {
		positions[trialID] = i
	}
	for _, pair := range pairs {
		leftPos, okLeft := positions[pair.LeftTrialID]
		rightPos, okRight := positions[pair.RightTrialID]
		if !okLeft || !okRight || rightPos != leftPos+1 || leftPos%2 != 0 {
			t.Fatalf("pair %s split in execution order: left=%d right=%d order=%v", pair.PairID, leftPos, rightPos, set.Randomization.RandomizedExecutionOrder)
		}
	}
	for _, trial := range set.Trials {
		if positions[trial.TrialID] != trial.PlannedOrder {
			t.Fatalf("planned order mismatch for %s", trial.TrialID)
		}
	}
}

func TestUnpairedMultiConditionBlockAssignment(t *testing.T) {
	e := validExperiment()
	e.Design.Type = DesignUnpaired
	e.Pairing.Mode = DesignUnpaired
	e.Pairing.Key = nil
	e.Pairing.Match = nil
	e.Pairing.AllowedDiff = nil
	e.Randomization.BlockSize = 4
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 0 {
		t.Fatal("unpaired experiment created pairs")
	}
	if len(set.Trials) != 8 {
		t.Fatalf("trials = %d", len(set.Trials))
	}
	for i, trial := range set.Trials {
		wantBlock := i / 4
		if trial.Block != wantBlock {
			t.Fatalf("trial %d block = %d, want %d", i, trial.Block, wantBlock)
		}
		if trial.OriginalOrder != i {
			t.Fatalf("trial %d original order = %d", i, trial.OriginalOrder)
		}
		if trial.Seed == "" {
			t.Fatalf("trial %d has no seed metadata", i)
		}
	}
	if len(set.Randomization.Blocks) != 2 {
		t.Fatalf("blocks = %+v", set.Randomization.Blocks)
	}
	originalIDs := make([]string, len(set.Trials))
	for i := range set.Trials {
		originalIDs[i] = set.Trials[i].TrialID
	}
	for blockIndex, block := range set.Randomization.Blocks {
		wantOriginal := originalIDs[blockIndex*4 : blockIndex*4+4]
		if !equalStrings(block.OriginalUnitOrder, wantOriginal) {
			t.Fatalf("block %d original = %v, want %v", blockIndex, block.OriginalUnitOrder, wantOriginal)
		}
		if len(block.RandomizedUnitOrder) != 4 {
			t.Fatalf("block %d randomized = %v", blockIndex, block.RandomizedUnitOrder)
		}
		seen := make(map[string]bool)
		for _, id := range block.RandomizedUnitOrder {
			seen[id] = true
		}
		for _, id := range wantOriginal {
			if !seen[id] {
				t.Fatalf("block %d mutated membership: %v", blockIndex, block.RandomizedUnitOrder)
			}
		}
	}
	positions := make(map[string]int, len(set.Randomization.RandomizedExecutionOrder))
	for i, id := range set.Randomization.RandomizedExecutionOrder {
		positions[id] = i
	}
	for i, trial := range set.Trials {
		pos := positions[trial.TrialID]
		if trial.PlannedOrder != pos {
			t.Fatalf("trial %d planned order mismatch", i)
		}
		if trial.Block == 0 && pos >= 4 || trial.Block == 1 && pos < 4 {
			t.Fatalf("trial %v crossed randomization block boundary", trial)
		}
	}
}

func TestPersistenceRoundTripPlanningCompleteAndActivation(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	if err := WritePlanningSet(apex, e.ID, set, pairs); err != nil {
		t.Fatal(err)
	}
	gotE, state, gotSet, err := Inspect(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotE.ID != e.ID || !state.PlanningComplete || state.Status != StatusDraft || gotSet.PlanHash != set.PlanHash {
		t.Fatalf("round trip mismatch: %+v %+v %+v", gotE, state, gotSet)
	}
	if _, err := Activate(apex, e.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	state, err = ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != StatusActivated || !state.PlanningComplete {
		t.Fatalf("activated state = %+v", state)
	}
	root, _ := ExperimentRoot(apex, e.ID)
	events, err := ReadEventList(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 ||
		events[0].Event != EventExperimentCreated || events[0].Sequence != 1 || events[0].To != StatusDraft ||
		events[1].Event != EventExperimentValidated || events[1].Sequence != 2 || events[1].From != StatusDraft || events[1].To != StatusValidated ||
		events[2].Event != EventExperimentActivated || events[2].Sequence != 3 || events[2].From != StatusValidated || events[2].To != StatusActivated {
		t.Fatalf("event history = %+v", events)
	}
	if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC(), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err == nil {
		t.Fatal("illegal post-activation event accepted")
	}
	if _, err := Activate(apex, e.ID, time.Now()); err == nil {
		t.Fatal("second activation accepted")
	}
}

func TestPlanningCompletionImmutabilityAndMarkerSemantics(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	if err := WriteTrialPlans(apex, e.ID, set); err != nil {
		t.Fatal(err)
	}
	if err := WritePairs(apex, e.ID, pairs); err != nil {
		t.Fatal(err)
	}
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.PlanningComplete {
		t.Fatal("state marked complete before completion marker")
	}
	if _, err := ReadTrialPlansStrict(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("incomplete plan error = %v", err)
	}
	gotE, gotState, gotSet, err := Inspect(apex, e.ID)
	if err != nil || gotE == nil || gotState == nil || gotSet != nil {
		t.Fatalf("incomplete inspect = %+v %+v %+v %v", gotE, gotState, gotSet, err)
	}
	if err := WritePlanningComplete(apex, e.ID, set.PlanHash); err != nil {
		t.Fatal(err)
	}
	state, err = ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !state.PlanningComplete {
		t.Fatal("state not marked complete after marker")
	}
	if err := WritePlanningComplete(apex, e.ID, set.PlanHash); !errors.Is(err, ErrImmutable) {
		t.Fatalf("repeat marker error = %v", err)
	}
	if err := WriteTrialPlans(apex, e.ID, set); !errors.Is(err, ErrImmutable) {
		t.Fatalf("overwrite trial plans error = %v", err)
	}
	if err := WritePairs(apex, e.ID, pairs); !errors.Is(err, ErrImmutable) {
		t.Fatalf("overwrite pairs error = %v", err)
	}
}

func TestPlanningCompleteMissingArtifactsAreCorruption(t *testing.T) {
	targets := []struct {
		name string
		rel  func(set *TrialPlanSet, pairs []PlannedPair) string
	}{
		{"trials.json", func(set *TrialPlanSet, pairs []PlannedPair) string {
			return filepath.Join(PlansDirName, TrialsPlanFileName)
		}},
		{"trial file", func(set *TrialPlanSet, pairs []PlannedPair) string {
			return filepath.Join(TrialsDirName, set.Trials[0].TrialID+".json")
		}},
		{"trial sidecar", func(set *TrialPlanSet, pairs []PlannedPair) string {
			return filepath.Join(TrialsDirName, set.Trials[0].TrialID+".sha256")
		}},
		{"pair file", func(set *TrialPlanSet, pairs []PlannedPair) string {
			return filepath.Join(PairsDirName, pairs[0].PairID+".json")
		}},
		{"pair sidecar", func(set *TrialPlanSet, pairs []PlannedPair) string {
			return filepath.Join(PairsDirName, pairs[0].PairID+".sha256")
		}},
		{"marker sidecar", func(set *TrialPlanSet, pairs []PlannedPair) string {
			return filepath.Join(PlansDirName, "planning-complete.sha256")
		}},
	}
	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, pairs, root := persistPlanning(t, apex, e)
			if err := os.Remove(filepath.Join(root, tc.rel(set, pairs))); err != nil {
				t.Fatal(err)
			}
			_, err := ReadTrialPlansStrict(apex, e.ID)
			if err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrIncomplete) {
				t.Fatalf("missing %s error = %v, want ErrCorrupt", tc.name, err)
			}
			if _, _, _, err := Inspect(apex, e.ID); err == nil {
				t.Fatalf("inspect masked missing %s as complete/incomplete success", tc.name)
			}
		})
	}
}

func TestManifestSemanticTamperWithRecomputedSidecarRejected(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistManifest(t, apex, e)
	manifestPath := filepath.Join(root, ManifestFileName)
	rewriteJSONMap(t, manifestPath, func(obj map[string]any) {
		obj["name"] = "Tampered semantic name"
	})
	if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("semantic manifest tamper error = %v", err)
	}
}

func TestTrialPlanSemanticTamperWithRecomputedSidecarsRejected(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	set, _, root := persistPlanning(t, apex, e)
	planPath := filepath.Join(root, PlansDirName, TrialsPlanFileName)
	data, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	var tamperedSet TrialPlanSet
	if err := json.Unmarshal(data, &tamperedSet); err != nil {
		t.Fatal(err)
	}
	tamperedSet.Trials[0].Block++
	tamperedSet.Trials[0].ExperimentHash = strings.Repeat("0", 64)
	writeJSONFile(t, planPath, tamperedSet)
	writeSidecarForFile(t, planPath)
	if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("semantic trial-plan tamper error = %v", err)
	}
	_ = set

	trialPath := filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".json")
	trialData, err := os.ReadFile(trialPath)
	if err != nil {
		t.Fatal(err)
	}
	var tamperedTrial TrialPlan
	if err := json.Unmarshal(trialData, &tamperedTrial); err != nil {
		t.Fatal(err)
	}
	tamperedTrial.Benchmark.TaskID = "other-task"
	tamperedTrial.PlanFingerprint = ""
	fp, err := SHA256Canonical(tamperedTrial)
	if err != nil {
		t.Fatal(err)
	}
	tamperedTrial.PlanFingerprint = fp
	writeJSONFile(t, trialPath, tamperedTrial)
	writeSidecarForFile(t, trialPath)
	// Restore the aggregate plan file so only the per-trial semantic layer is wrong.
	writeJSONFile(t, planPath, set)
	writeSidecarForFile(t, planPath)
	if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("semantic per-trial tamper error = %v", err)
	}
	if _, err := ReadTrialStrict(apex, e.ID, set.Trials[0].TrialID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("strict trial reader semantic tamper error = %v", err)
	}
}

func TestPairSemanticTamperWithRecomputedSidecarRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*PlannedPair)
	}{
		{"cross-wired trial reference", func(pair *PlannedPair) {
			pair.LeftTrialID, pair.RightTrialID = pair.RightTrialID, pair.LeftTrialID
		}},
		{"wrong experiment hash", func(pair *PlannedPair) {
			pair.ExperimentHash = strings.Repeat("0", 64)
		}},
		{"wrong schema", func(pair *PlannedPair) {
			pair.SchemaVersion = 99
		}},
		{"unvalidated state", func(pair *PlannedPair) {
			pair.State = PairInvalid
			pair.Valid = false
			pair.Reason = "tampered"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, pairs, root := persistPlanning(t, apex, e)
			pairPath := filepath.Join(root, PairsDirName, pairs[0].PairID+".json")
			data, err := os.ReadFile(pairPath)
			if err != nil {
				t.Fatal(err)
			}
			var pair PlannedPair
			if err := json.Unmarshal(data, &pair); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&pair)
			fp, err := pairCompatibilityFingerprint(pair)
			if err != nil {
				t.Fatal(err)
			}
			pair.CompatibilityFingerprint = fp
			writeJSONFile(t, pairPath, pair)
			writeSidecarForFile(t, pairPath)
			if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("semantic pair tamper error = %v", err)
			}
			if _, err := ReadPairStrict(apex, e.ID, pair.PairID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("strict pair reader semantic tamper error = %v", err)
			}
			_ = set
		})
	}
}

func TestMarkerTamperWithRecomputedSidecarRejected(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistPlanning(t, apex, e)
	markerPath := filepath.Join(root, PlansDirName, PlanningCompleteFileName)
	rewriteJSONMap(t, markerPath, func(obj map[string]any) {
		obj["plan_hash"] = strings.Repeat("0", 64)
	})
	if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("semantic marker tamper error = %v", err)
	}
	apex2 := t.TempDir()
	e2 := validExperiment()
	_, _, root2 := persistPlanning(t, apex2, e2)
	markerPath2 := filepath.Join(root2, PlansDirName, PlanningCompleteFileName)
	rewriteJSONMap(t, markerPath2, func(obj map[string]any) {
		obj["unexpected"] = true
	})
	if _, err := ReadTrialPlansStrict(apex2, e2.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("marker unknown-field error = %v", err)
	}
}

func TestStateEventConsistencySemanticTampering(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistPlanning(t, apex, e)
	if _, err := Activate(apex, e.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(root, StateDirName, StateFileName)
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state ExperimentState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	original := state
	state.Status = StatusValidated
	state.UpdatedAt = state.UpdatedAt.Add(time.Second)
	if err := writeStateForTest(t, statePath, state); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("state/event disagreement error = %v", err)
	}
	state = original
	state.Status = Status("paused")
	if err := writeStateForTest(t, statePath, state); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unknown state status error = %v", err)
	}
	state = original
	state.PlanningComplete = false
	if err := writeStateForTest(t, statePath, state); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("planning marker/state inconsistency error = %v", err)
	}
	if err := writeStateForTest(t, statePath, original); err != nil {
		t.Fatal(err)
	}

	eventsPath := filepath.Join(root, StateDirName, EventsFileName)
	eventsData, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(eventsData)), "\n")
	if len(lines) != 3 {
		t.Fatalf("event lines = %d", len(lines))
	}
	if err := os.WriteFile(eventsPath, []byte(lines[0]+"\n"+lines[2]+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEventList(root); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("skipped validation event error = %v", err)
	}
	if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("state reader accepted skipped event = %v", err)
	}
	if err := os.WriteFile(eventsPath, eventsData, 0o644); err != nil {
		t.Fatal(err)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	first["unexpected"] = true
	badFirst, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, []byte(string(badFirst)+"\n"+lines[1]+"\n"+lines[2]+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEventList(root); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unknown event field error = %v", err)
	}
}

func writeStateForTest(t *testing.T, path string, state ExperimentState) error {
	t.Helper()
	hash, err := stateHash(state)
	if err != nil {
		return err
	}
	state.StateHash = hash
	data, err := MarshalJSON(state)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func TestWriteSideValidationRejectsMismatchedSetsAndPairs(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	badSet := *set
	badSet.Trials = append([]TrialPlan(nil), set.Trials...)
	badSet.Trials[0].Block++
	if err := WritePlanningSet(apex, e.ID, &badSet, pairs); err == nil {
		t.Fatal("mismatched trial plan set accepted")
	}
	badPairs := append([]PlannedPair(nil), pairs...)
	badPairs[0].Valid = false
	badPairs[0].State = PairInvalid
	badPairs[0].Reason = "tampered"
	if err := WritePlanningSet(apex, e.ID, set, badPairs); err == nil {
		t.Fatal("mismatched planned pairs accepted")
	}
	if err := WriteTrialPlans(apex, e.ID, &badSet); err == nil {
		t.Fatal("WriteTrialPlans accepted mismatched set")
	}
	if err := WritePairs(apex, e.ID, badPairs); err == nil {
		t.Fatal("WritePairs accepted mismatched pairs")
	}
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.PlanningComplete {
		t.Fatal("failed writes marked planning complete")
	}
	if _, err := ReadTrialPlansStrict(apex, e.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("fresh invalid write left trial plans: %v", err)
	}
}

func TestFaultInjectionPlanningAndActivationWrites(t *testing.T) {
	t.Run("planning before marker leaves incomplete not complete", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		set, pairs, err := Expand(e)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := WriteManifest(apex, e); err != nil {
			t.Fatal(err)
		}
		persistenceFaultHook = func(operation string) error {
			if operation == "planning:before_marker" {
				return errors.New("injected planning fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if err := WritePlanningSet(apex, e.ID, set, pairs); err == nil {
			t.Fatal("fault injection did not fail planning write")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.PlanningComplete {
			t.Fatal("interrupted planning marked complete")
		}
		if _, err := ReadTrialPlansStrict(apex, e.ID); !errors.Is(err, ErrIncomplete) {
			t.Fatalf("interrupted planning error = %v", err)
		}
		if _, gotState, plans, err := Inspect(apex, e.ID); err != nil || gotState == nil || plans != nil {
			t.Fatalf("incomplete inspect = %+v %+v %v", gotState, plans, err)
		}
	})

	t.Run("planning after marker before state is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		set, pairs, err := Expand(e)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := WriteManifest(apex, e); err != nil {
			t.Fatal(err)
		}
		persistenceFaultHook = func(operation string) error {
			if operation == "planning:after_marker_before_state" {
				return errors.New("injected planning fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if err := WritePlanningSet(apex, e.ID, set, pairs); err == nil {
			t.Fatal("fault injection did not fail planning write")
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("marker/state partial failure error = %v", err)
		}
	})

	t.Run("activation error after validated transition preserves consistency", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		persistPlanning(t, apex, e)
		persistenceFaultHook = func(operation string) error {
			if operation == "activate:after_validated_state_write" {
				return errors.New("injected activation fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if _, err := Activate(apex, e.ID, time.Now()); err == nil {
			t.Fatal("fault injection did not fail activation")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil || state.Status != StatusValidated {
			t.Fatalf("validated transition after returned error = %+v, %v", state, err)
		}
		if _, _, plans, err := Inspect(apex, e.ID); err != nil || plans == nil {
			t.Fatalf("inspect rejected consistent validated transition: plans=%+v err=%v", plans, err)
		}
		persistenceFaultHook = nil
		if _, err := Activate(apex, e.ID, state.UpdatedAt.Add(time.Second)); err != nil {
			t.Fatalf("activation retry after validated transition failed: %v", err)
		}
	})

	t.Run("activation error after activated transition preserves consistency", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		persistPlanning(t, apex, e)
		persistenceFaultHook = func(operation string) error {
			if operation == "activate:after_activated_state_write" {
				return errors.New("injected activation fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if _, err := Activate(apex, e.ID, time.Now()); err == nil {
			t.Fatal("fault injection did not fail activation")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil || state.Status != StatusActivated {
			t.Fatalf("activated transition after returned error = %+v, %v", state, err)
		}
		if _, _, plans, err := Inspect(apex, e.ID); err != nil || plans == nil {
			t.Fatalf("inspect rejected consistent activated transition: plans=%+v err=%v", plans, err)
		}
	})

	t.Run("activation after validated event leaves resumable validated state", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		persistPlanning(t, apex, e)
		persistenceFaultHook = func(operation string) error {
			if operation == "activate:after_validated_event" {
				return errors.New("injected activation fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if _, err := Activate(apex, e.ID, time.Now().UTC()); err == nil {
			t.Fatal("fault injection did not fail activation")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil {
			t.Fatalf("validated intermediate state rejected: %v", err)
		}
		if state.Status != StatusValidated || !state.PlanningComplete {
			t.Fatalf("validated intermediate state = %+v", state)
		}
		if _, _, plans, err := Inspect(apex, e.ID); err != nil || plans == nil {
			t.Fatalf("validated intermediate inspect = %+v err=%v", plans, err)
		}
		persistenceFaultHook = nil
		resumed, err := Activate(apex, e.ID, state.UpdatedAt.Add(time.Second))
		if err != nil {
			t.Fatalf("resuming activation failed: %v", err)
		}
		if resumed.Status != StatusActivated {
			t.Fatalf("resumed state = %+v", resumed)
		}
	})

	t.Run("event before write leaves corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		persistenceFaultHook = func(operation string) error {
			if operation == "event:before_write" {
				return errors.New("injected event fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if _, err := Activate(apex, e.ID, time.Now().UTC().Add(time.Second)); err == nil {
			t.Fatal("fault injection did not fail event append")
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("interrupted event error = %v", err)
		}
		_ = root
	})

	t.Run("activated event write failure leaves corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		validationTime := state.UpdatedAt.Add(time.Second)
		if err := AppendEvent(root, ExperimentEvent{Time: validationTime, Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err != nil {
			t.Fatal(err)
		}
		persistenceFaultHook = func(operation string) error {
			if operation == "event:before_write" {
				return errors.New("injected activated event fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if _, err := Activate(apex, e.ID, validationTime.Add(time.Second)); err == nil {
			t.Fatal("fault injection did not fail activated event append")
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("interrupted activated event error = %v", err)
		}
	})
}

func assertLifecycleStateEventAligned(t *testing.T, apex, experimentID, root string, wantStatus Status, wantEventCount int) []ExperimentEvent {
	t.Helper()
	state, err := ReadStateStrict(apex, experimentID)
	if err != nil {
		t.Fatalf("ReadStateStrict: %v", err)
	}
	events, err := ReadEventList(root)
	if err != nil {
		t.Fatalf("ReadEventList: %v", err)
	}
	if state.Status != wantStatus || len(events) != wantEventCount || events[len(events)-1].To != state.Status || state.UpdatedAt.Before(events[len(events)-1].Time) {
		t.Fatalf("state/events are inconsistent: state=%+v events=%+v", state, events)
	}
	return events
}

func TestTransitionJournalRecoversEveryAppendBoundary(t *testing.T) {
	faults := []string{
		"transition:before_intent",
		"transition:after_intent",
		"transition:before_event_append",
		"event:before_write",
		"event:after_partial_write",
		"event:after_write",
		"transition:after_event_append",
		"transition:before_state_write",
		"transition:during_state_write",
		"state:after_temp_write",
		"state:before_rename",
		"state:after_rename",
		"transition:after_state_write",
		"transition:before_complete",
		"transition:after_complete",
	}
	for _, fault := range faults {
		t.Run(fault, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			_, _, root := persistPlanning(t, apex, e)
			beforeEvents, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
			if err != nil {
				t.Fatal(err)
			}
			persistenceFaultHook = func(operation string) error {
				if operation == fault {
					return errors.New("injected transition interruption")
				}
				return nil
			}
			if err := AppendEvent(root, ExperimentEvent{
				Time:  time.Now().UTC().Add(time.Second),
				Event: EventExperimentValidated,
				From:  StatusDraft,
				To:    StatusValidated,
			}); err == nil {
				persistenceFaultHook = nil
				t.Fatalf("fault %q did not make AppendEvent return an error", fault)
			}
			persistenceFaultHook = nil

			if fault == "transition:before_intent" {
				afterEvents := assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusDraft, 1)
				if !bytes.Equal(beforeEvents, mustReadEventsBytes(t, root)) || len(afterEvents) != 1 {
					t.Fatal("pre-intent failure changed event history")
				}
				return
			}
			if fault == "transition:after_complete" {
				assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
				if err := RecoverPendingTransition(apex, e.ID); err != nil {
					t.Fatalf("idempotent recovery after committed transition: %v", err)
				}
				assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
				if !bytes.Equal(beforeEvents, mustReadEventsBytes(t, root)[:len(beforeEvents)]) {
					t.Fatal("committed transition rewrote historical events")
				}
				return
			}

			if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("strict state read accepted pending transition: %v", err)
			}
			if _, err := ReadEventList(root); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("public event read accepted pending transition: %v", err)
			}
			if err := RecoverPendingTransition(apex, e.ID); err != nil {
				t.Fatalf("RecoverPendingTransition: %v", err)
			}
			firstRecovery := mustReadEventsBytes(t, root)
			if !bytes.Equal(beforeEvents, firstRecovery[:len(beforeEvents)]) {
				t.Fatal("recovery changed valid historical event bytes")
			}
			assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
			if err := RecoverPendingTransition(apex, e.ID); err != nil {
				t.Fatalf("second recovery was not idempotent: %v", err)
			}
			if !bytes.Equal(firstRecovery, mustReadEventsBytes(t, root)) {
				t.Fatal("second recovery duplicated or rewrote events")
			}
			assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
		})
	}
}

func TestActivateUsesRecoverableTransitionProtocol(t *testing.T) {
	t.Run("draft to validated interrupted during append", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		before := mustReadEventsBytes(t, root)
		persistenceFaultHook = func(operation string) error {
			if operation == "event:after_partial_write" {
				return errors.New("injected partial append")
			}
			return nil
		}
		if _, err := Activate(apex, e.ID, time.Now().UTC().Add(time.Second)); err == nil {
			persistenceFaultHook = nil
			t.Fatal("faulted Activate returned success")
		}
		persistenceFaultHook = nil
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("Inspect accepted pending Activate transition: %v", err)
		}
		if err := RecoverPendingTransition(apex, e.ID); err != nil {
			t.Fatalf("recovering validated transition: %v", err)
		}
		if !bytes.Equal(before, mustReadEventsBytes(t, root)[:len(before)]) {
			t.Fatal("recovery rewrote creation event")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil || state.Status != StatusValidated {
			t.Fatalf("state after recovered first activation step = %+v err=%v", state, err)
		}
		if _, err := Activate(apex, e.ID, state.UpdatedAt.Add(time.Second)); err != nil {
			t.Fatalf("activation retry failed: %v", err)
		}
		assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusActivated, 3)
	})

	t.Run("validated to activated interrupted after event append", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := AppendEvent(root, ExperimentEvent{Time: state.UpdatedAt.Add(time.Second), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err != nil {
			t.Fatal(err)
		}
		state, err = ReadStateStrict(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		before := mustReadEventsBytes(t, root)
		persistenceFaultHook = func(operation string) error {
			if operation == "transition:after_event_append" {
				return errors.New("injected after-event fault")
			}
			return nil
		}
		if _, err := Activate(apex, e.ID, state.UpdatedAt.Add(time.Second)); err == nil {
			persistenceFaultHook = nil
			t.Fatal("faulted Activate returned success")
		}
		persistenceFaultHook = nil
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("strict state read accepted pending activated transition: %v", err)
		}
		if err := RecoverPendingTransition(apex, e.ID); err != nil {
			t.Fatalf("recovering activated transition: %v", err)
		}
		if !bytes.Equal(before, mustReadEventsBytes(t, root)[:len(before)]) {
			t.Fatal("recovery rewrote prior lifecycle events")
		}
		assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusActivated, 3)
	})
}

func TestTransitionRecoveryFailsClosedOnAmbiguousSuffix(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistPlanning(t, apex, e)
	before := mustReadEventsBytes(t, root)
	persistenceFaultHook = func(operation string) error {
		if operation == "transition:after_intent" {
			return errors.New("leave durable intent")
		}
		return nil
	}
	if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC().Add(time.Second), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err == nil {
		persistenceFaultHook = nil
		t.Fatal("faulted AppendEvent returned success")
	}
	persistenceFaultHook = nil
	path := filepath.Join(root, StateDirName, EventsFileName)
	if err := os.WriteFile(path, append(append([]byte(nil), before...), []byte(`{"ambiguous":true}`)...), 0o644); err != nil {
		t.Fatal(err)
	}
	ambiguous := mustReadEventsBytes(t, root)
	if err := RecoverPendingTransition(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("ambiguous transition recovery error = %v, want ErrCorrupt", err)
	}
	if !bytes.Equal(ambiguous, mustReadEventsBytes(t, root)) {
		t.Fatal("failed ambiguous recovery modified event evidence")
	}
	if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("strict reader accepted ambiguous pending transition: %v", err)
	}
}

func TestConcurrentAppendEventCommitsOneTransition(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistManifest(t, apex, e)
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			results <- AppendEvent(root, ExperimentEvent{Time: state.UpdatedAt.Add(time.Second), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated})
		}()
	}
	close(start)
	successes := 0
	for i := 0; i < 2; i++ {
		if err := <-results; err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successful transitions = %d, want exactly one", successes)
	}
	assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
}

func mustReadEventsBytes(t *testing.T, root string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, StateDirName, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func createPendingAppendTransition(t *testing.T) (apex string, e *Experiment, root string, beforeEvents, stateBytes []byte) {
	t.Helper()
	apex = t.TempDir()
	e = validExperiment()
	_, _, root = persistPlanning(t, apex, e)
	beforeEvents = mustReadEventsBytes(t, root)
	stateBytes = snapshotFilesForTest(t, root)[filepath.Join(StateDirName, StateFileName)]
	persistenceFaultHook = func(operation string) error {
		if operation == "transition:after_intent" {
			return errors.New("leave transition journal pending")
		}
		return nil
	}
	t.Cleanup(func() { persistenceFaultHook = nil })
	nextTime := time.Now().UTC().Add(time.Second)
	if err := AppendEvent(root, ExperimentEvent{
		Time: nextTime, Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated,
	}); err == nil {
		t.Fatal("pending transition injection did not fail AppendEvent")
	}
	persistenceFaultHook = nil
	return apex, e, root, beforeEvents, stateBytes
}

func journalBytesForTest(t *testing.T, root string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, StateDirName, TransitionJournalFileName))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCorruptedTransitionJournalFailClosed(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, root string, data []byte) []byte
	}{
		{"malformed JSON", func(t *testing.T, root string, data []byte) []byte { return []byte("{corrupt") }},
		{"invalid journal hash", func(t *testing.T, root string, data []byte) []byte {
			mutated := map[string]any{}
			if err := json.Unmarshal(data, &mutated); err != nil {
				t.Fatal(err)
			}
			mutated["journal_hash"] = strings.Repeat("0", 64)
			out, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}},
		{"incorrect experiment identity", func(t *testing.T, root string, data []byte) []byte {
			mutated := map[string]any{}
			if err := json.Unmarshal(data, &mutated); err != nil {
				t.Fatal(err)
			}
			mutated["experiment_id"] = "other-experiment"
			out, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}},
		{"incorrect manifest identity", func(t *testing.T, root string, data []byte) []byte {
			mutated := map[string]any{}
			if err := json.Unmarshal(data, &mutated); err != nil {
				t.Fatal(err)
			}
			mutated["manifest_hash"] = strings.Repeat("0", 64)
			out, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}},
		{"invalid prior state hash", func(t *testing.T, root string, data []byte) []byte {
			mutated := map[string]any{}
			if err := json.Unmarshal(data, &mutated); err != nil {
				t.Fatal(err)
			}
			prior, ok := mutated["prior_state"].(map[string]any)
			if !ok {
				t.Fatal("journal has no prior_state")
			}
			prior["state_hash"] = strings.Repeat("0", 64)
			out, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}},
		{"invalid event prefix metadata", func(t *testing.T, root string, data []byte) []byte {
			mutated := map[string]any{}
			if err := json.Unmarshal(data, &mutated); err != nil {
				t.Fatal(err)
			}
			mutated["prior_event_count"] = float64(99)
			out, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apex, e, root, beforeEvents, beforeStateBytes := createPendingAppendTransition(t)
			journalPath := filepath.Join(root, StateDirName, TransitionJournalFileName)
			originalJournal := journalBytesForTest(t, root)
			mutatedJournal := tc.mutate(t, root, originalJournal)
			if err := os.WriteFile(journalPath, mutatedJournal, 0o644); err != nil {
				t.Fatal(err)
			}
			beforeSnapshot := snapshotFilesForTest(t, root)
			if err := RecoverPendingTransition(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("corrupted journal recovery error = %v, want ErrCorrupt", err)
			}
			afterSnapshot := snapshotFilesForTest(t, root)
			if !bytes.Equal(beforeEvents, mustReadEventsBytes(t, root)) {
				t.Fatal("corrupted journal recovery changed historical events")
			}
			if !bytes.Equal(beforeStateBytes, afterSnapshot[filepath.Join(StateDirName, StateFileName)]) {
				t.Fatal("corrupted journal recovery changed state")
			}
			if !bytes.Equal(mutatedJournal, afterSnapshot[filepath.Join(StateDirName, TransitionJournalFileName)]) {
				t.Fatal("corrupted journal recovery rewrote or removed evidence")
			}
			if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) {
				t.Fatal("corrupted journal recovery modified persisted evidence")
			}
		})
	}
}

func TestTransitionRecoveryFailureRetryAndIdempotency(t *testing.T) {
	apex, e, root, beforeEvents, _ := createPendingAppendTransition(t)
	journalBefore := journalBytesForTest(t, root)
	persistenceFaultHook = func(operation string) error {
		if operation == "transition:before_recovery" {
			return errors.New("injected recovery failure")
		}
		return nil
	}
	if err := RecoverPendingTransition(apex, e.ID); err == nil {
		t.Fatal("faulted recovery returned success")
	}
	persistenceFaultHook = nil
	if !bytes.Equal(journalBefore, journalBytesForTest(t, root)) {
		t.Fatal("recovery failure changed the journal")
	}
	if !bytes.Equal(beforeEvents, mustReadEventsBytes(t, root)) {
		t.Fatal("failed recovery changed historical events")
	}
	if err := RecoverPendingTransition(apex, e.ID); err != nil {
		t.Fatalf("retry recovery failed: %v", err)
	}
	assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
	firstEvents := mustReadEventsBytes(t, root)
	if !bytes.Equal(beforeEvents, firstEvents[:len(beforeEvents)]) {
		t.Fatal("retry recovery rewrote historical events")
	}
	if err := RecoverPendingTransition(apex, e.ID); err != nil {
		t.Fatalf("second recovery was not no-op: %v", err)
	}
	if !bytes.Equal(firstEvents, mustReadEventsBytes(t, root)) {
		t.Fatal("second recovery duplicated or changed events")
	}
	if _, err := os.Lstat(filepath.Join(root, StateDirName, TransitionJournalFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("completed journal was not removed: %v", err)
	}
}

func TestTransitionJournalRemovalBoundary(t *testing.T) {
	for _, fault := range []string{"transition:before_complete", "transition:after_complete"} {
		t.Run(fault, func(t *testing.T) {
			apex, e, root, beforeEvents, _ := createPendingAppendTransition(t)
			journalBefore := journalBytesForTest(t, root)
			persistenceFaultHook = func(operation string) error {
				if operation == fault {
					return errors.New("injected journal removal boundary fault")
				}
				return nil
			}
			if err := RecoverPendingTransition(apex, e.ID); err == nil {
				t.Fatal("faulted journal-removal recovery returned success")
			}
			persistenceFaultHook = nil
			if fault == "transition:before_complete" {
				if !bytes.Equal(journalBefore, journalBytesForTest(t, root)) {
					t.Fatal("before-removal fault changed or removed journal evidence")
				}
				state, present, err := readOptionalState(root, e.ID)
				if err != nil || !present {
					if err == nil {
						t.Fatal("next state absent before journal removal")
					}
					t.Fatalf("state read at removal boundary: %v", err)
				}
				events, err := readEventListRaw(root)
				if err != nil || len(events) != 2 || events[len(events)-1].To != state.Status {
					t.Fatalf("state/events at removal boundary: state=%+v events=%+v err=%v", state, events, err)
				}
			} else {
				if _, err := os.Lstat(filepath.Join(root, StateDirName, TransitionJournalFileName)); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("post-removal journal should be absent after removal: %v", err)
				}
				assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
			}
			if err := RecoverPendingTransition(apex, e.ID); err != nil {
				t.Fatalf("retry after journal-removal fault failed: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(root, StateDirName, TransitionJournalFileName)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("journal remained after successful retry: %v", err)
			}
			finalEvents := mustReadEventsBytes(t, root)
			if !bytes.Equal(beforeEvents, finalEvents[:len(beforeEvents)]) {
				t.Fatal("journal-removal retry rewrote historical events")
			}
			if err := RecoverPendingTransition(apex, e.ID); err != nil {
				t.Fatalf("post-removal repeated recovery failed: %v", err)
			}
		})
	}
}

func TestTransitionJournalStateCombinations(t *testing.T) {
	t.Run("creation state absent", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		persistenceFaultHook = func(operation string) error {
			if operation == "transition:before_recovery" {
				return errors.New("leave creation transition pending")
			}
			return nil
		}
		if _, err := WriteManifest(apex, e); err == nil {
			persistenceFaultHook = nil
			t.Fatal("creation pending fault unexpectedly succeeded")
		}
		persistenceFaultHook = nil
		root, err := ExperimentRoot(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		journalBefore := journalBytesForTest(t, root)
		statePath := filepath.Join(root, StateDirName, StateFileName)
		if _, err := os.Lstat(statePath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("creation state unexpectedly present before recovery: %v", err)
		}
		if err := RecoverPendingTransition(apex, e.ID); err != nil {
			t.Fatalf("creation recovery with absent prior state failed: %v", err)
		}
		assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusDraft, 1)
		if _, err := os.Lstat(filepath.Join(root, StateDirName, TransitionJournalFileName)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("creation journal remained after recovery: %v", err)
		}
		if len(journalBefore) == 0 {
			t.Fatal("creation journal evidence was empty")
		}
	})

	t.Run("exact prior state", func(t *testing.T) {
		apex, e, root, beforeEvents, _ := createPendingAppendTransition(t)
		if err := RecoverPendingTransition(apex, e.ID); err != nil {
			t.Fatalf("exact prior state recovery failed: %v", err)
		}
		assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
		if !bytes.Equal(beforeEvents, mustReadEventsBytes(t, root)[:len(beforeEvents)]) {
			t.Fatal("prior-state recovery rewrote historical events")
		}
	})

	t.Run("exact intended next state", func(t *testing.T) {
		apex, e, root, beforeEvents, _ := createPendingAppendTransition(t)
		journalData := journalBytesForTest(t, root)
		var journal transitionJournal
		if err := json.Unmarshal(journalData, &journal); err != nil {
			t.Fatal(err)
		}
		if err := writeStateAtomic(root, &journal.NextState); err != nil {
			t.Fatal(err)
		}
		if err := RecoverPendingTransition(apex, e.ID); err != nil {
			t.Fatalf("exact next state recovery failed: %v", err)
		}
		assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
		if !bytes.Equal(beforeEvents, mustReadEventsBytes(t, root)[:len(beforeEvents)]) {
			t.Fatal("next-state recovery rewrote historical events")
		}
	})

	t.Run("unrelated or corrupted state", func(t *testing.T) {
		apex, e, root, _, _ := createPendingAppendTransition(t)
		journalBefore := journalBytesForTest(t, root)
		statePath := filepath.Join(root, StateDirName, StateFileName)
		data, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var state ExperimentState
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatal(err)
		}
		state.Status = StatusActivated
		state.StateHash = ""
		hash, err := stateHash(state)
		if err != nil {
			t.Fatal(err)
		}
		state.StateHash = hash
		state.UpdatedAt = state.UpdatedAt.Add(time.Second)
		state.StateHash = ""
		hash, err = stateHash(state)
		if err != nil {
			t.Fatal(err)
		}
		state.StateHash = hash
		if err := writeStateAtomic(root, &state); err != nil {
			t.Fatal(err)
		}
		if err := RecoverPendingTransition(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("unrelated state recovery error = %v, want ErrCorrupt", err)
		}
		if !bytes.Equal(journalBefore, journalBytesForTest(t, root)) {
			t.Fatal("unrelated state recovery changed the journal")
		}
	})
}

func TestTransitionJournalEventSuffixCombinations(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, prefix, expected []byte) []byte
		wantOK  bool
	}{
		{"no suffix", func(t *testing.T, prefix, expected []byte) []byte { return append([]byte(nil), prefix...) }, true},
		{"exact partial intended event", func(t *testing.T, prefix, expected []byte) []byte {
			return append(append([]byte(nil), prefix...), expected[:len(expected)/2]...)
		}, true},
		{"exact complete intended event", func(t *testing.T, prefix, expected []byte) []byte {
			return append(append([]byte(nil), prefix...), expected...)
		}, true},
		{"unexpected suffix", func(t *testing.T, prefix, expected []byte) []byte {
			return append(append([]byte(nil), prefix...), []byte("unexpected")...)
		}, false},
		{"corrupted intended event", func(t *testing.T, prefix, expected []byte) []byte {
			mutated := append([]byte(nil), expected...)
			mutated[len(mutated)/2] ^= 0xff
			return append(append([]byte(nil), prefix...), mutated...)
		}, false},
		{"multiple appended events", func(t *testing.T, prefix, expected []byte) []byte {
			return append(append([]byte(nil), prefix...), append(expected, expected...)...)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apex, e, root, beforeEvents, _ := createPendingAppendTransition(t)
			expectedLine, err := os.ReadFile(filepath.Join(root, StateDirName, TransitionJournalFileName))
			if err != nil {
				t.Fatal(err)
			}
			_ = expectedLine
			var journal transitionJournal
			if err := json.Unmarshal(journalBytesForTest(t, root), &journal); err != nil {
				t.Fatal(err)
			}
			expected, err := eventLine(journal.Event)
			if err != nil {
				t.Fatal(err)
			}
			candidate := tc.prepare(t, beforeEvents, expected)
			if err := os.WriteFile(filepath.Join(root, StateDirName, EventsFileName), candidate, 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.wantOK {
				if err := RecoverPendingTransition(apex, e.ID); err != nil {
					t.Fatalf("valid suffix recovery failed: %v", err)
				}
				assertLifecycleStateEventAligned(t, apex, e.ID, root, StatusValidated, 2)
				finalEvents := mustReadEventsBytes(t, root)
				if !bytes.Equal(beforeEvents, finalEvents[:len(beforeEvents)]) {
					t.Fatal("valid suffix recovery rewrote historical prefix")
				}
				if err := RecoverPendingTransition(apex, e.ID); err != nil {
					t.Fatalf("valid suffix repeated recovery failed: %v", err)
				}
				if !bytes.Equal(finalEvents, mustReadEventsBytes(t, root)) {
					t.Fatal("valid suffix repeated recovery changed events")
				}
			} else {
				beforeBad := mustReadEventsBytes(t, root)
				if err := RecoverPendingTransition(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
					t.Fatalf("invalid suffix recovery error = %v, want ErrCorrupt", err)
				}
				if !bytes.Equal(beforeBad, mustReadEventsBytes(t, root)) {
					t.Fatal("invalid suffix recovery modified event evidence")
				}
			}
		})
	}
}

func TestTraversalAndSymlinkPersistence(t *testing.T) {
	apex := t.TempDir()
	for _, id := range []string{"", "../escape", "/tmp/escape", "bad/id", "Bad_ID"} {
		if _, err := ExperimentRoot(apex, id); err == nil {
			t.Fatalf("unsafe ID accepted: %q", id)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior requires native Windows verification")
	}
	outside := t.TempDir()
	if err := os.MkdirAll(apex, 0o755); err != nil {
		t.Fatal(err)
	}
	experimentLink := filepath.Join(apex, "experiments")
	if err := os.Symlink(outside, experimentLink); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, err := WriteManifest(apex, validExperiment()); err == nil {
		t.Fatal("symlinked experiments root accepted")
	}
}

func TestChildDirectoryAndSidecarSymlinksRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior requires native Windows verification")
	}
	t.Run("plans child symlink on write", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		set, pairs, root := persistManifest(t, apex, e)
		plansPath := filepath.Join(root, PlansDirName)
		if err := os.Remove(plansPath); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		if err := os.Symlink(outside, plansPath); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		if err := WritePlanningSet(apex, e.ID, set, pairs); err == nil {
			t.Fatal("symlinked plans child directory accepted for writing")
		}
	})
	t.Run("state child symlink in create layout", func(t *testing.T) {
		apex := t.TempDir()
		root, err := ExperimentRoot(apex, "symlink-layout")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, StateDirName)); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		if _, err := CreateLayout(apex, "symlink-layout"); err == nil {
			t.Fatal("symlinked state child directory accepted in layout")
		}
	})
	for _, kind := range []string{"trial", "pair"} {
		t.Run(kind+" sidecar symlink on read", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, pairs, root := persistPlanning(t, apex, e)
			var target string
			if kind == "trial" {
				target = filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".sha256")
			} else {
				target = filepath.Join(root, PairsDirName, pairs[0].PairID+".sha256")
			}
			data, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "sidecar.sha256")
			if err := os.WriteFile(outside, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, target); err != nil {
				t.Skipf("cannot create symlink: %v", err)
			}
			if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("symlinked %s sidecar error = %v", kind, err)
			}
		})
	}
}

func TestConcurrentManifestInitialization(t *testing.T) {
	apex := t.TempDir()
	e1 := validExperiment()
	e2 := validExperiment()
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; _, err := WriteManifest(apex, e1); results <- err }()
	go func() { <-start; _, err := WriteManifest(apex, e2); results <- err }()
	close(start)
	successes, failures := 0, 0
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			failures++
			if !errors.Is(err, ErrLocked) && !errors.Is(err, ErrImmutable) {
				t.Fatalf("unexpected concurrent initialization error: %v", err)
			}
		} else {
			successes++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("successes=%d failures=%d", successes, failures)
	}
	if _, err := ReadManifestStrict(apex, e1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateStrict(apex, e1.ID); err != nil {
		t.Fatal(err)
	}
	root, _ := ExperimentRoot(apex, e1.ID)
	events, err := ReadEventList(root)
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%+v err=%v", events, err)
	}
}

func TestConcurrentPlanningSetWrites(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	setA, pairsA, err := Expand(validExperiment())
	if err != nil {
		t.Fatal(err)
	}
	setB, pairsB, err := Expand(validExperiment())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; results <- WritePlanningSet(apex, e.ID, setA, pairsA) }()
	go func() { <-start; results <- WritePlanningSet(apex, e.ID, setB, pairsB) }()
	close(start)
	successes, failures := 0, 0
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			failures++
			if !errors.Is(err, ErrLocked) && !errors.Is(err, ErrImmutable) {
				t.Fatalf("unexpected concurrent planning error: %v", err)
			}
		} else {
			successes++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("successes=%d failures=%d", successes, failures)
	}
	_, state, plans, err := Inspect(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !state.PlanningComplete || plans == nil || plans.PlanHash != setA.PlanHash {
		t.Fatalf("final planning state invalid: state=%+v plans=%+v", state, plans)
	}
}

func TestLockExclusionBlocksWrites(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows locking intentionally fails closed and requires native verification")
	}
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistManifest(t, apex, e)
	lock, err := acquireExperimentParentLock(apex)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteManifest(apex, validExperiment()); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked WriteManifest error = %v", err)
	}
	if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC(), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked AppendEvent error = %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC(), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEventList(root)
	if err != nil || len(events) != 2 {
		t.Fatalf("events=%+v err=%v", events, err)
	}
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil || state.Status != StatusValidated {
		t.Fatalf("state after event append = %+v err=%v", state, err)
	}
	if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC(), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err == nil {
		t.Fatal("mismatched event from-status accepted")
	}
}

func TestNoProviderExecutionOrJSONTrailingData(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	if _, err := WriteManifest(apex, e); err != nil {
		t.Fatal(err)
	}
	root, _ := ExperimentRoot(apex, e.ID)
	path := filepath.Join(root, ManifestFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte(" trailing")...), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSidecarForFile(t, path)
	if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("trailing manifest JSON error = %v", err)
	}
}

func TestJSONArtifactPermissionsHaveNoExecuteBits(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	set, pairs, root := persistPlanning(t, apex, e)
	paths := []string{
		filepath.Join(root, ManifestFileName),
		filepath.Join(root, StateDirName, StateFileName),
		filepath.Join(root, PlansDirName, TrialsPlanFileName),
		filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".json"),
		filepath.Join(root, PairsDirName, pairs[0].PairID+".json"),
		filepath.Join(root, PlansDirName, PlanningCompleteFileName),
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o111 != 0 || info.Mode().Perm()&0o022 != 0 {
			t.Fatalf("artifact %s has unsafe permissions %o", path, info.Mode().Perm())
		}
	}
}

func TestStrictJSONDuplicateKeyRejection(t *testing.T) {
	var value map[string]any
	for _, data := range []string{
		`{"duplicate":1,"duplicate":2}`,
		`{"nested":{"key":1,"key":2}}`,
		`[{"array":1,"array":2}]`,
	} {
		if err := DecodeStrictJSON([]byte(data), &value); err == nil {
			t.Fatalf("duplicate JSON key accepted: %s", data)
		}
	}
	if err := DecodeStrictJSON([]byte(`{"nested":{"key":1},"array":[{"other":2}]}`), &value); err != nil {
		t.Fatalf("valid JSON rejected: %v", err)
	}
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistManifest(t, apex, e)
	manifestPath := filepath.Join(root, ManifestFileName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	mutated := strings.Replace(string(data), `"name": "Greeting skill comparison"`, `"name": "Greeting skill comparison",`+"\n  "+`"name": "Duplicate name"`, 1)
	if mutated == string(data) {
		t.Fatal("failed to construct duplicate manifest key")
	}
	if err := os.WriteFile(manifestPath, []byte(mutated), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSidecarForFile(t, manifestPath)
	if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("duplicate manifest JSON key error = %v", err)
	}
}

func TestStrictPersistedArtifactSizeBounds(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistManifest(t, apex, e)
	manifestPath := filepath.Join(root, ManifestFileName)
	oversized := bytes.Repeat([]byte(" "), MaxExperimentJSONBytes+1)
	if err := os.WriteFile(manifestPath, oversized, 0o644); err != nil {
		t.Fatal(err)
	}
	writeSidecarForFile(t, manifestPath)
	if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("oversized manifest error = %v", err)
	}

	apex2 := t.TempDir()
	e2 := validExperiment()
	_, _, root2 := persistPlanning(t, apex2, e2)
	eventsPath := filepath.Join(root2, StateDirName, EventsFileName)
	if err := os.WriteFile(eventsPath, bytes.Repeat([]byte("a"), MaxEventFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEventList(root2); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("oversized event file error = %v", err)
	}
}

func TestPlanningPreflightPreventsPartialWrites(t *testing.T) {
	t.Run("non-empty root rejects manifest creation", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		root, err := CreateLayout(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, StateDirName, "stale"), []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteManifest(apex, e); err == nil {
			t.Fatal("manifest creation accepted non-empty root")
		}
		if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("manifest partially written into stale root: %v", err)
		}
	})
	t.Run("trial plans preflight all trial paths", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		set, _, root := persistManifest(t, apex, e)
		existing := filepath.Join(root, TrialsDirName, set.Trials[len(set.Trials)-1].TrialID+".json")
		writeJSONFile(t, existing, set.Trials[len(set.Trials)-1])
		if err := WriteTrialPlans(apex, e.ID, set); !errors.Is(err, ErrImmutable) {
			t.Fatalf("trial plans preflight error = %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, PlansDirName, TrialsPlanFileName)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("aggregate trial plan written before full preflight: %v", err)
		}
	})
	t.Run("pairs preflight all pair paths", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, pairs, root := persistManifest(t, apex, e)
		existing := filepath.Join(root, PairsDirName, pairs[len(pairs)-1].PairID+".json")
		writeJSONFile(t, existing, pairs[len(pairs)-1])
		if err := WritePairs(apex, e.ID, pairs); !errors.Is(err, ErrImmutable) {
			t.Fatalf("pairs preflight error = %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, PairsDirName, pairs[0].PairID+".json")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("pair written before full preflight: %v", err)
		}
	})
	t.Run("planning set preflight prevents any planning file", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		set, pairs, root := persistManifest(t, apex, e)
		existing := filepath.Join(root, PairsDirName, pairs[len(pairs)-1].PairID+".json")
		writeJSONFile(t, existing, pairs[len(pairs)-1])
		if err := WritePlanningSet(apex, e.ID, set, pairs); !errors.Is(err, ErrImmutable) {
			t.Fatalf("planning set preflight error = %v", err)
		}
		if _, err := os.Lstat(filepath.Join(root, PlansDirName, TrialsPlanFileName)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("planning set wrote aggregate plan despite preflight failure: %v", err)
		}
	})
}

func TestRandomizationUnitShapesRejected(t *testing.T) {
	policy := RandomizationPolicy{Algorithm: RandomizationAlgorithm, AlgorithmVersion: RandomizationAlgorithmVersion, Seed: stringPointer("seed"), BlockSize: 2}
	valid := []RandomizationUnit{
		{UnitID: "pair-1", Type: "pair", TrialIDs: []string{"t1", "t2"}},
		{UnitID: "pair-2", Type: "pair", TrialIDs: []string{"t3", "t4"}},
	}
	if _, _, err := ApplyRandomizationUnits(policy, valid); err != nil {
		t.Fatalf("valid pair units rejected: %v", err)
	}
	invalid := [][]RandomizationUnit{
		{{UnitID: "pair-1", Type: "pair", TrialIDs: []string{"t1"}}},
		{{UnitID: "pair-1", Type: "pair", TrialIDs: []string{"t1", "t2", "t3"}}},
		{{UnitID: "trial-1", Type: "trial", TrialIDs: []string{"t1", "t2"}}},
		{{UnitID: "unit-1", Type: "unknown", TrialIDs: []string{"t1"}}},
	}
	for i, units := range invalid {
		if _, _, err := ApplyRandomizationUnits(policy, units); err == nil {
			t.Fatalf("invalid randomization unit shape %d accepted", i)
		}
	}
}

func TestPairCompatibilityRejectsAdversarialPlanReferences(t *testing.T) {
	e := validExperiment()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	pair := pairs[0]
	if ok, reason := PairCompatibility(e, pair.LeftTrialID, pair.RightTrialID, set); !ok {
		t.Fatalf("valid pair compatibility failed: %s", reason)
	}
	if ok, _ := PairCompatibility(e, pair.RightTrialID, pair.LeftTrialID, set); ok {
		t.Fatal("reversed control/treatment compatibility accepted")
	}
	if ok, _ := PairCompatibility(e, pair.LeftTrialID, "unknown-trial", set); ok {
		t.Fatal("unknown trial compatibility accepted")
	}

	duplicate := *set
	duplicate.Trials = append(append([]TrialPlan(nil), set.Trials...), set.Trials[0])
	if ok, _ := PairCompatibility(e, pair.LeftTrialID, pair.RightTrialID, &duplicate); ok {
		t.Fatal("duplicate trial plan compatibility accepted")
	}

	foreign := *set
	foreign.ExperimentHash = strings.Repeat("0", 64)
	if ok, _ := PairCompatibility(e, pair.LeftTrialID, pair.RightTrialID, &foreign); ok {
		t.Fatal("foreign trial plan set compatibility accepted")
	}

	tampered := *set
	tampered.Trials = append([]TrialPlan(nil), set.Trials...)
	for i := range tampered.Trials {
		if tampered.Trials[i].TrialID == pair.RightTrialID {
			tampered.Trials[i].PairID = "pair-tampered"
		}
	}
	if ok, _ := PairCompatibility(e, pair.LeftTrialID, pair.RightTrialID, &tampered); ok {
		t.Fatal("tampered pair identity compatibility accepted")
	}
}

func TestCanonicalPairingAcrossEquivalentMapInsertionOrder(t *testing.T) {
	first := validExperiment()
	second := validExperiment()
	first.Conditions[1].Environment.Metadata = map[string]string{"os": "linux", "arch": "amd64"}
	second.Conditions[1].Environment.Metadata = make(map[string]string, 2)
	second.Conditions[1].Environment.Metadata["arch"] = "amd64"
	second.Conditions[1].Environment.Metadata["os"] = "linux"
	first.Conditions[1].Model.Sampling = map[string]any{"temperature": 0, "top_p": 1, "seed": 1234}
	second.Conditions[1].Model.Sampling = make(map[string]any, 3)
	second.Conditions[1].Model.Sampling["seed"] = 1234
	second.Conditions[1].Model.Sampling["top_p"] = 1
	second.Conditions[1].Model.Sampling["temperature"] = 0
	setA, pairsA, err := Expand(first)
	if err != nil {
		t.Fatal(err)
	}
	setB, pairsB, err := Expand(second)
	if err != nil {
		t.Fatal(err)
	}
	if setA.PlanHash != setB.PlanHash {
		t.Fatalf("equivalent map insertion order changed plan hash: %s != %s", setA.PlanHash, setB.PlanHash)
	}
	if !reflect.DeepEqual(pairsA, pairsB) {
		t.Fatalf("equivalent map insertion order changed pairs:\n%+v\n%+v", pairsA, pairsB)
	}
}

func TestSymlinkedStateAndEventFilesRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior requires native Windows verification")
	}
	for _, kind := range []string{"state", "events"} {
		t.Run(kind, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			_, _, root := persistPlanning(t, apex, e)
			target := filepath.Join(root, StateDirName, StateFileName)
			if kind == "events" {
				target = filepath.Join(root, StateDirName, EventsFileName)
			}
			data, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), kind)
			if err := os.WriteFile(outside, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, target); err != nil {
				t.Skipf("cannot create symlink: %v", err)
			}
			if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("symlinked %s file error = %v", kind, err)
			}
		})
	}
}

func TestLockBlocksCompletedPlanningMutations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows locking intentionally fails closed and requires native verification")
	}
	apex := t.TempDir()
	e := validExperiment()
	set, pairs, root := persistPlanning(t, apex, e)
	lock, err := acquireExperimentParentLock(apex)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Activate(apex, e.ID, time.Now()); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked Activate error = %v", err)
	}
	if err := WritePlanningComplete(apex, e.ID, set.PlanHash); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked WritePlanningComplete error = %v", err)
	}
	if err := WriteTrialPlans(apex, e.ID, set); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked WriteTrialPlans error = %v", err)
	}
	if err := WritePairs(apex, e.ID, pairs); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked WritePairs error = %v", err)
	}
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(root, ExperimentEvent{SchemaVersion: EventSchemaVersion, Time: state.UpdatedAt, Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked AppendEvent error = %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := Activate(apex, e.ID, time.Now()); err != nil {
		t.Fatalf("activation after unlock failed: %v", err)
	}
}

func cloneTrialPlanSetForTest(set *TrialPlanSet) *TrialPlanSet {
	out := *set
	out.Trials = append([]TrialPlan(nil), set.Trials...)
	out.Randomization = set.Randomization
	out.Randomization.OriginalTrialOrder = append([]string(nil), set.Randomization.OriginalTrialOrder...)
	out.Randomization.RandomizedExecutionOrder = append([]string(nil), set.Randomization.RandomizedExecutionOrder...)
	out.Randomization.OriginalUnitOrder = append([]string(nil), set.Randomization.OriginalUnitOrder...)
	out.Randomization.RandomizedUnitOrder = append([]string(nil), set.Randomization.RandomizedUnitOrder...)
	out.Randomization.Blocks = make([]RandomizationBlock, len(set.Randomization.Blocks))
	for i, block := range set.Randomization.Blocks {
		out.Randomization.Blocks[i] = block
		out.Randomization.Blocks[i].OriginalUnitOrder = append([]string(nil), block.OriginalUnitOrder...)
		out.Randomization.Blocks[i].RandomizedUnitOrder = append([]string(nil), block.RandomizedUnitOrder...)
	}
	return &out
}

func snapshotFilesForTest(t *testing.T, root string) map[string][]byte {
	t.Helper()
	snapshot := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		snapshot[rel] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestActivationRequiresCompletedPlanningInvariant(t *testing.T) {
	t.Run("AppendEvent rejects activation before planning complete", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC(), Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err != nil {
			t.Fatal(err)
		}
		if err := AppendEvent(root, ExperimentEvent{Time: time.Now().UTC(), Event: EventExperimentActivated, From: StatusValidated, To: StatusActivated}); err == nil {
			t.Fatal("AppendEvent accepted activation without completed planning")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.Status != StatusValidated || state.PlanningComplete {
			t.Fatalf("state changed after rejected activation: %+v", state)
		}
		events, err := ReadEventList(root)
		if err != nil || len(events) != 2 {
			t.Fatalf("events=%+v err=%v", events, err)
		}
		if _, err := ReadTrialPlansStrict(apex, e.ID); !errors.Is(err, ErrIncomplete) {
			t.Fatalf("incomplete plans error = %v", err)
		}
	})

	t.Run("Activate rejects planning incomplete without modifying state", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		before := snapshotFilesForTest(t, root)
		if _, err := Activate(apex, e.ID, time.Now().UTC()); err == nil {
			t.Fatal("Activate accepted experiment without completed planning")
		}
		after := snapshotFilesForTest(t, root)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("failed Activate modified persisted artifacts")
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil || state.Status != StatusDraft || state.PlanningComplete {
			t.Fatalf("state after failed Activate = %+v err=%v", state, err)
		}
	})

	t.Run("strict reader and inspect reject activated state with planning_complete false", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		now := time.Now().UTC().Add(time.Second)
		events := []ExperimentEvent{
			{SchemaVersion: EventSchemaVersion, Sequence: 1, Time: now, Event: EventExperimentCreated, To: StatusDraft},
			{SchemaVersion: EventSchemaVersion, Sequence: 2, Time: now, Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated},
			{SchemaVersion: EventSchemaVersion, Sequence: 3, Time: now, Event: EventExperimentActivated, From: StatusValidated, To: StatusActivated},
		}
		var lines bytes.Buffer
		for _, event := range events {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			lines.Write(data)
			lines.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(root, StateDirName, EventsFileName), lines.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		state := ExperimentState{
			SchemaVersion:    StateSchemaVersion,
			ExperimentID:     e.ID,
			Status:           StatusActivated,
			ManifestHash:     e.ManifestHash,
			PlanningComplete: false,
			UpdatedAt:        now,
		}
		if err := writeStateForTest(t, filepath.Join(root, StateDirName, StateFileName), state); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("activated incomplete state error = %v", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect activated incomplete state error = %v", err)
		}
	})

	t.Run("activated state with missing plan artifacts is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		set, _, root := persistPlanning(t, apex, e)
		if _, err := Activate(apex, e.ID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		trialPath := filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".json")
		if err := os.Remove(trialPath); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("activated missing plan error = %v", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect activated missing plan error = %v", err)
		}
	})

	t.Run("activated pair artifact tamper is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, pairs, root := persistPlanning(t, apex, e)
		if _, err := Activate(apex, e.ID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		pairPath := filepath.Join(root, PairsDirName, pairs[0].PairID+".json")
		rewriteJSONMap(t, pairPath, func(obj map[string]any) {
			obj["pair_key"] = "tampered-pair-key"
		})
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("activated tampered pair state error = %v", err)
		}
		if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("activated tampered pair plans error = %v", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("inspect activated tampered pair error = %v", err)
		}
	})

	t.Run("AppendEvent activation succeeds after completed planning", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		now := time.Now().UTC().Add(time.Second)
		if err := AppendEvent(root, ExperimentEvent{Time: now, Event: EventExperimentValidated, From: StatusDraft, To: StatusValidated}); err != nil {
			t.Fatal(err)
		}
		if err := AppendEvent(root, ExperimentEvent{Time: now, Event: EventExperimentActivated, From: StatusValidated, To: StatusActivated}); err != nil {
			t.Fatalf("valid AppendEvent activation failed: %v", err)
		}
		state, err := ReadStateStrict(apex, e.ID)
		if err != nil || state.Status != StatusActivated || !state.PlanningComplete {
			t.Fatalf("activated state = %+v err=%v", state, err)
		}
	})
}

func TestValidatePersistedManifestFingerprintContract(t *testing.T) {
	base := validExperiment()
	if _, _, err := Expand(base); err != nil {
		t.Fatal(err)
	}
	clone := func() *Experiment {
		out := *base
		out.Conditions = append([]Condition(nil), base.Conditions...)
		return &out
	}
	if err := ValidatePersistedManifest(clone()); err != nil {
		t.Fatalf("valid persisted manifest rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Experiment)
		want   string
	}{
		{"missing manifest hash", func(e *Experiment) { e.ManifestHash = "" }, "hashes missing"},
		{"malformed manifest hash", func(e *Experiment) { e.ManifestHash = "not-a-digest" }, "malformed manifest_hash"},
		{"missing structural hash", func(e *Experiment) { e.StructuralHash = "" }, "hashes missing"},
		{"stale name with old hashes", func(e *Experiment) { e.Name = "Changed name" }, "manifest hash mismatch"},
		{"tampered structural hash", func(e *Experiment) { e.StructuralHash = strings.Repeat("0", 64) }, "structural fingerprint mismatch"},
		{"missing condition fingerprint", func(e *Experiment) {
			e.Conditions[0].Agent.ConfigFingerprint = ""
		}, "condition fingerprint missing"},
		{"malformed condition fingerprint", func(e *Experiment) {
			e.Conditions[0].Agent.ConfigFingerprint = "bad"
		}, "malformed condition agent fingerprint"},
		{"tampered condition fingerprint", func(e *Experiment) {
			e.Conditions[0].Agent.ConfigFingerprint = strings.Repeat("0", 64)
		}, "condition fingerprint mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := clone()
			tc.mutate(e)
			err := ValidatePersistedManifest(e)
			if err == nil || !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ValidatePersistedManifest error = %v, want ErrCorrupt containing %q", err, tc.want)
			}
		})
	}
}

func TestPublicPairingAPIRejectsFabricatedPlans(t *testing.T) {
	e := validExperiment()
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	gotPairs, err := BuildPairs(e, set)
	if err != nil {
		t.Fatalf("BuildPairs rejected canonical set: %v", err)
	}
	if !reflect.DeepEqual(gotPairs, pairs) {
		t.Fatalf("BuildPairs canonical pairs differ:\n%+v\n%+v", gotPairs, pairs)
	}
	if ok, reason := PairCompatibility(e, pairs[0].LeftTrialID, pairs[0].RightTrialID, set); !ok {
		t.Fatalf("PairCompatibility rejected canonical pair: %s", reason)
	}
	if ok, _ := PairCompatibility(e, "trial-fabricated", pairs[0].RightTrialID, set); ok {
		t.Fatal("PairCompatibility accepted fabricated trial ID")
	}
	cases := []struct {
		name   string
		mutate func(*TrialPlanSet)
	}{
		{"fabricated trial ID", func(s *TrialPlanSet) { s.Trials[0].TrialID = "trial-fabricated" }},
		{"fabricated condition fingerprint", func(s *TrialPlanSet) {
			s.Trials[0].ConditionFingerprint = strings.Repeat("0", 64)
		}},
		{"fabricated trial seed", func(s *TrialPlanSet) { s.Trials[0].Seed = "fabricated-seed" }},
		{"fabricated trial order", func(s *TrialPlanSet) { s.Trials[0], s.Trials[1] = s.Trials[1], s.Trials[0] }},
		{"fabricated planned order", func(s *TrialPlanSet) { s.Trials[0].PlannedOrder++ }},
		{"fabricated randomization metadata", func(s *TrialPlanSet) {
			s.Randomization.RandomizedExecutionOrder[0] = "trial-fabricated"
		}},
		{"fabricated block metadata", func(s *TrialPlanSet) {
			s.Randomization.Blocks[0].RandomizedUnitOrder[0] = "pair-fabricated"
		}},
		{"fabricated plan hash", func(s *TrialPlanSet) { s.PlanHash = strings.Repeat("0", 64) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := cloneTrialPlanSetForTest(set)
			tc.mutate(candidate)
			if _, err := BuildPairs(e, candidate); err == nil {
				t.Fatal("BuildPairs accepted fabricated trial plan set")
			}
			if ok, _ := PairCompatibility(e, pairs[0].LeftTrialID, pairs[0].RightTrialID, candidate); ok {
				t.Fatal("PairCompatibility accepted fabricated trial plan set")
			}
		})
	}
}

func TestMissingArtifactsClassification(t *testing.T) {
	t.Run("genuinely absent experiment is not found", func(t *testing.T) {
		apex := t.TempDir()
		if _, err := ReadManifestStrict(apex, "missing-experiment"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadManifestStrict error = %v, want ErrNotFound", err)
		}
		if _, err := ReadStateStrict(apex, "missing-experiment"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadStateStrict error = %v, want ErrNotFound", err)
		}
		if _, _, _, err := Inspect(apex, "missing-experiment"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Inspect error = %v, want ErrNotFound", err)
		}
	})

	t.Run("missing state with manifest is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		if err := os.Remove(filepath.Join(root, StateDirName, StateFileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing state error = %v, want ErrCorrupt", err)
		}
		if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("ReadTrialPlansStrict missing state error = %v", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("Inspect missing state error = %v, want ErrCorrupt", err)
		}
	})

	t.Run("missing state with stray root file is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		if err := os.Remove(filepath.Join(root, StateDirName, StateFileName)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "stale"), []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing state with stray root file error = %v, want ErrCorrupt", err)
		}
	})

	t.Run("missing state with completed marker is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		if err := os.Remove(filepath.Join(root, StateDirName, StateFileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing state with marker error = %v, want ErrCorrupt", err)
		}
		if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("ReadTrialPlansStrict missing state error = %v", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("Inspect missing state with marker error = %v, want ErrCorrupt", err)
		}
	})

	t.Run("missing manifest with state is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		for _, name := range []string{ManifestFileName, ManifestHashFileName} {
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing manifest error = %v, want ErrCorrupt", err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadStateStrict missing manifest error = %v, want ErrCorrupt", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("Inspect missing manifest error = %v, want ErrCorrupt", err)
		}
	})

	t.Run("missing manifest with completed marker is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		for _, name := range []string{ManifestFileName, ManifestHashFileName} {
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing manifest with marker error = %v, want ErrCorrupt", err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("ReadStateStrict missing manifest with marker error = %v", err)
		}
		if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
			t.Fatalf("ReadTrialPlansStrict missing manifest with marker error = %v", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("Inspect missing manifest with marker error = %v", err)
		}
	})

	t.Run("completed marker with missing state and manifest is corruption", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistPlanning(t, apex, e)
		for _, rel := range []string{
			filepath.Join(StateDirName, StateFileName),
			ManifestFileName,
			ManifestHashFileName,
		} {
			if err := os.Remove(filepath.Join(root, rel)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing manifest/state error = %v, want ErrCorrupt", err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("missing state/manifest error = %v, want ErrCorrupt", err)
		}
		if _, _, _, err := Inspect(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
			t.Fatalf("Inspect missing state/manifest error = %v, want ErrCorrupt", err)
		}
	})
}

func TestActivateBackwardTimestampLeavesArtifactsUnchanged(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistPlanning(t, apex, e)
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotFilesForTest(t, root)
	backward := state.UpdatedAt.Add(-time.Second)
	if _, err := Activate(apex, e.ID, backward); err == nil {
		t.Fatal("Activate accepted a backward timestamp")
	}
	after := snapshotFilesForTest(t, root)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("Activate modified persisted artifacts before rejecting backward timestamp")
	}
	got, err := ReadStateStrict(apex, e.ID)
	if err != nil || got.Status != StatusDraft || !got.PlanningComplete {
		t.Fatalf("state after rejected activation = %+v err=%v", got, err)
	}
}

func TestAppendEventBackwardTimestampLeavesArtifactsUnchanged(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistPlanning(t, apex, e)
	state, err := ReadStateStrict(apex, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotFilesForTest(t, root)
	backward := state.UpdatedAt.Add(-time.Second)
	err = AppendEvent(root, ExperimentEvent{
		Time:  backward,
		Event: EventExperimentValidated,
		From:  StatusDraft,
		To:    StatusValidated,
	})
	if err == nil {
		t.Fatal("AppendEvent accepted a timestamp predating state.updated_at")
	}
	after := snapshotFilesForTest(t, root)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("rejected AppendEvent modified persisted artifacts")
	}
	got, err := ReadStateStrict(apex, e.ID)
	if err != nil || got.Status != StatusDraft || !got.PlanningComplete {
		t.Fatalf("state after rejected AppendEvent = %+v err=%v", got, err)
	}
	events, err := ReadEventList(root)
	if err != nil || len(events) != 1 {
		t.Fatalf("events after rejected AppendEvent = %+v err=%v", events, err)
	}
}

func TestManifestCreationFaultInjectionFailClosed(t *testing.T) {
	operations := []string{
		"manifest:after_manifest",
		"manifest:after_manifest_hash",
		"manifest:before_state",
		"manifest:after_state",
		"event:before_write",
	}
	for _, operationName := range operations {
		t.Run(operationName, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			persistenceFaultHook = func(operation string) error {
				if operation == operationName {
					return errors.New("injected manifest creation fault")
				}
				return nil
			}
			t.Cleanup(func() { persistenceFaultHook = nil })
			if _, err := WriteManifest(apex, e); err == nil {
				t.Fatal("fault injection did not fail manifest creation")
			}
			if operationName == "manifest:after_state" {
				state, err := ReadStateStrict(apex, e.ID)
				if err != nil || state.Status != StatusDraft {
					t.Fatalf("post-commit manifest fault left invalid state: %+v err=%v", state, err)
				}
				if _, _, plans, err := Inspect(apex, e.ID); err != nil || plans != nil {
					t.Fatalf("Inspect rejected completed creation after reported hook error: plans=%+v err=%v", plans, err)
				}
				return
			}
			if state, err := ReadStateStrict(apex, e.ID); err == nil {
				t.Fatalf("failed manifest creation left accepted state before recovery: %+v", state)
			} else if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("failed manifest creation state error = %v, want ErrCorrupt", err)
			}
			if _, _, _, err := Inspect(apex, e.ID); err == nil {
				t.Fatal("Inspect accepted failed manifest creation")
			}
			if operationName == "manifest:before_state" || operationName == "event:before_write" {
				persistenceFaultHook = nil
				if err := RecoverPendingTransition(apex, e.ID); err != nil {
					t.Fatalf("RecoverPendingTransition failed: %v", err)
				}
				if _, err := ReadStateStrict(apex, e.ID); err != nil {
					t.Fatalf("recovered manifest creation not readable: %v", err)
				}
			}
		})
	}
}

func TestPersistedRoundTripValidation(t *testing.T) {
	t.Run("invalid UTF-8 rejected in persisted strings", func(t *testing.T) {
		invalid := string([]byte{'b', 0xff})
		cases := []struct {
			name   string
			mutate func(*Experiment)
		}{
			{"description", func(e *Experiment) { e.Description = invalid }},
			{"analysis notes", func(e *Experiment) { e.Analysis.Notes = invalid }},
			{"prompt text", func(e *Experiment) {
				fingerprint := sha256TestString(invalid)
				for i := range e.Conditions {
					e.Conditions[i].Prompt.Text = invalid
					e.Conditions[i].Prompt.Fingerprint = fingerprint
				}
			}},
			{"sampling string", func(e *Experiment) {
				for i := range e.Conditions {
					e.Conditions[i].Model.Sampling["label"] = invalid
				}
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				e := validExperiment()
				tc.mutate(e)
				err := Validate(e)
				if err == nil || !strings.Contains(err.Error(), "UTF-8") {
					t.Fatalf("invalid UTF-8 %s error = %v, want UTF-8 validation error", tc.name, err)
				}
				if _, _, err := Expand(e); err == nil {
					t.Fatalf("invalid UTF-8 %s expanded", tc.name)
				}
			})
		}
	})

	t.Run("invalid UTF-8 raw persisted JSON rejected", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		if _, _, err := Expand(e); err != nil {
			t.Fatal(err)
		}
		_, _, root := persistManifest(t, apex, e)
		manifestPath := filepath.Join(root, ManifestFileName)
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		needle := []byte("Test control versus one Skill")
		replacement := append(append([]byte("Test "), 0xff), []byte(" versus one Skill")...)
		tampered := bytes.Replace(data, needle, replacement, 1)
		if bytes.Equal(tampered, data) {
			t.Fatal("failed to inject invalid UTF-8 into persisted JSON")
		}
		if err := os.WriteFile(manifestPath, tampered, 0o644); err != nil {
			t.Fatal(err)
		}
		writeSidecarForFile(t, manifestPath)
		if _, err := ReadManifestStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "UTF-8") {
			t.Fatalf("raw invalid UTF-8 manifest error = %v", err)
		}
		var value any
		if err := DecodeStrictJSON([]byte("{\"value\":\"\xff\"}"), &value); err == nil || !strings.Contains(err.Error(), "UTF-8") {
			t.Fatalf("raw invalid UTF-8 JSON error = %v", err)
		}
		if _, err := ParseYAML([]byte("name: \xff\n")); err == nil || !strings.Contains(err.Error(), "UTF-8") {
			t.Fatalf("raw invalid UTF-8 YAML error = %v", err)
		}
	})

	t.Run("large sampling numbers survive JSON round trip", func(t *testing.T) {
		e := validExperiment()
		for i := range e.Conditions {
			e.Conditions[i].Model.Sampling = map[string]any{
				"large_int":  int64(9007199254740993),
				"large_uint": uint64(18446744073709551615),
				"ratio":      0.1,
				"label":      "ok",
			}
		}
		apex := t.TempDir()
		if _, err := WriteManifest(apex, e); err != nil {
			t.Fatal(err)
		}
		got, err := ReadManifestStrict(apex, e.ID)
		if err != nil {
			t.Fatalf("strict read of large sampling numbers failed: %v", err)
		}
		if got.ManifestHash != e.ManifestHash || got.StructuralHash != e.StructuralHash {
			t.Fatalf("round-trip hashes changed: got %+v want %+v", got, e)
		}
		for i := range got.Conditions {
			sampling := got.Conditions[i].Model.Sampling
			if sampling["large_int"] != json.Number("9007199254740993") {
				t.Fatalf("large_int round trip = %#v", sampling["large_int"])
			}
			if sampling["large_uint"] != json.Number("18446744073709551615") {
				t.Fatalf("large_uint round trip = %#v", sampling["large_uint"])
			}
		}
		if _, _, err := Expand(got); err != nil {
			t.Fatalf("expansion after round trip failed: %v", err)
		}
	})

	t.Run("malformed json.Number rejected", func(t *testing.T) {
		e := validExperiment()
		for i := range e.Conditions {
			e.Conditions[i].Model.Sampling["bad"] = json.Number("01")
		}
		if err := Validate(e); err == nil || !strings.Contains(err.Error(), "JSON number") {
			t.Fatalf("malformed json.Number error = %v", err)
		}
	})
}

func TestOversizedEventLineClassifiedAsCorruption(t *testing.T) {
	apex := t.TempDir()
	e := validExperiment()
	_, _, root := persistPlanning(t, apex, e)
	eventsPath := filepath.Join(root, StateDirName, EventsFileName)
	data, err := os.ReadFile(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	longLine := bytes.Repeat([]byte{'x'}, (1<<20)+16)
	payload := append(append([]byte(nil), data...), longLine...)
	payload = append(payload, '\n')
	if err := os.WriteFile(eventsPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEventList(root); err == nil || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("oversized event line error = %v, want ErrCorrupt", err)
	}
}

func TestUnexpectedArtifactFilesRejected(t *testing.T) {
	for _, rel := range []string{
		filepath.Join(PlansDirName, "unexpected.txt"),
		filepath.Join(TrialsDirName, "unexpected.txt"),
		filepath.Join(PairsDirName, "unexpected.txt"),
	} {
		t.Run(rel, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			_, _, root := persistPlanning(t, apex, e)
			if err := os.WriteFile(filepath.Join(root, rel), []byte("unexpected"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadTrialPlansStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("unexpected artifact %s error = %v, want ErrCorrupt", rel, err)
			}
		})
	}
}

func TestEnvironmentMetadataNilAndEmptyEquivalent(t *testing.T) {
	first := validExperiment()
	second := validExperiment()
	for i := range first.Conditions {
		first.Conditions[i].Environment.Metadata = nil
	}
	for i := range second.Conditions {
		second.Conditions[i].Environment.Metadata = map[string]string{}
	}
	setA, pairsA, err := Expand(first)
	if err != nil {
		t.Fatal(err)
	}
	setB, pairsB, err := Expand(second)
	if err != nil {
		t.Fatal(err)
	}
	if setA.PlanHash != setB.PlanHash || !reflect.DeepEqual(pairsA, pairsB) {
		t.Fatalf("nil and empty environment metadata differ: %s != %s", setA.PlanHash, setB.PlanHash)
	}
	if first.Conditions[0].Environment.Fingerprint != second.Conditions[0].Environment.Fingerprint {
		t.Fatalf("environment fingerprints differ for nil and empty metadata")
	}
}

func TestPairingSamplingAvailabilityMetadataMismatch(t *testing.T) {
	e := validExperiment()
	for i := range e.Conditions {
		e.Conditions[i].Model.SamplingAvailable = false
		e.Conditions[i].Model.Sampling = nil
	}
	e.Conditions[0].Model.SamplingAvailability = "unknown"
	e.Conditions[1].Model.SamplingAvailability = "unavailable"
	if err := Validate(e); err == nil || !strings.Contains(err.Error(), "sampling availability") {
		t.Fatalf("sampling availability metadata mismatch error = %v", err)
	}
	if ok, _ := pairConditionsCompatibility(e, &e.Conditions[0], &e.Conditions[1]); ok {
		t.Fatal("pair conditions compatibility ignored sampling availability metadata")
	}
}

func requireCorruptError(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrIncomplete) {
		t.Fatalf("%s error = %v, want ErrCorrupt (not ErrNotFound or ErrIncomplete)", label, err)
	}
}

func TestPublicStrictReadersEnforceLifecycleInvariantsOnDamagedActivatedExperiment(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair)
	}{
		{"activate with missing state", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			if err := os.Remove(filepath.Join(root, StateDirName, StateFileName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing planning marker JSON", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			if err := os.Remove(filepath.Join(root, PlansDirName, PlanningCompleteFileName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"corrupt planning marker JSON", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			path := filepath.Join(root, PlansDirName, PlanningCompleteFileName)
			if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeSidecarForFile(t, path)
		}},
		{"missing planning marker sidecar", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			if err := os.Remove(filepath.Join(root, PlansDirName, "planning-complete.sha256")); err != nil {
				t.Fatal(err)
			}
		}},
		{"corrupt planning marker sidecar", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			path := filepath.Join(root, PlansDirName, "planning-complete.sha256")
			if err := os.WriteFile(path, []byte(strings.Repeat("0", 64)+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"corrupt trial plan set", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			path := filepath.Join(root, PlansDirName, TrialsPlanFileName)
			if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeSidecarForFile(t, path)
		}},
		{"missing expected trial JSON", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			if err := os.Remove(filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".json")); err != nil {
				t.Fatal(err)
			}
		}},
		{"missing expected pair JSON", func(t *testing.T, root string, set *TrialPlanSet, pairs []PlannedPair) {
			if err := os.Remove(filepath.Join(root, PairsDirName, pairs[0].PairID+".json")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, pairs, root := persistPlanning(t, apex, e)
			if _, err := Activate(apex, e.ID, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, root, set, pairs)
			before := snapshotFilesForTest(t, root)

			_, err := ReadManifestStrict(apex, e.ID)
			requireCorruptError(t, "ReadManifestStrict", err)
			_, err = ReadStateStrict(apex, e.ID)
			requireCorruptError(t, "ReadStateStrict", err)
			_, err = ReadTrialPlansStrict(apex, e.ID)
			requireCorruptError(t, "ReadTrialPlansStrict", err)
			_, err = ReadTrialStrict(apex, e.ID, set.Trials[0].TrialID)
			requireCorruptError(t, "ReadTrialStrict", err)
			_, err = ReadPairStrict(apex, e.ID, pairs[0].PairID)
			requireCorruptError(t, "ReadPairStrict", err)
			_, _, _, err = Inspect(apex, e.ID)
			requireCorruptError(t, "Inspect", err)

			after := snapshotFilesForTest(t, root)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("failed strict reads modified persisted artifacts")
			}
		})
	}
}

func TestUnterminatedEventHistoryRejectedBeforeMutation(t *testing.T) {
	cases := []struct {
		name        string
		preValidate bool
		event       string
		from        Status
		to          Status
	}{
		{name: "draft state", event: EventExperimentValidated, from: StatusDraft, to: StatusValidated},
		{name: "validated state", preValidate: true, event: EventExperimentActivated, from: StatusValidated, to: StatusActivated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			_, _, root := persistPlanning(t, apex, e)
			state, err := ReadStateStrict(apex, e.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.preValidate {
				if err := AppendEvent(root, ExperimentEvent{
					Time:  state.UpdatedAt.Add(time.Second),
					Event: EventExperimentValidated,
					From:  StatusDraft,
					To:    StatusValidated,
				}); err != nil {
					t.Fatal(err)
				}
				state, err = ReadStateStrict(apex, e.ID)
				if err != nil {
					t.Fatal(err)
				}
				if state.Status != StatusValidated {
					t.Fatalf("state = %+v, want validated", state)
				}
			}
			eventsPath := filepath.Join(root, StateDirName, EventsFileName)
			data, err := os.ReadFile(eventsPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) == 0 || data[len(data)-1] != '\n' {
				t.Fatalf("valid event history is not newline-terminated: %q", data)
			}
			if err := os.WriteFile(eventsPath, data[:len(data)-1], 0o644); err != nil {
				t.Fatal(err)
			}
			before := snapshotFilesForTest(t, root)

			if _, err := ReadEventList(root); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("ReadEventList unterminated event error = %v, want ErrCorrupt", err)
			}
			if _, err := ReadStateStrict(apex, e.ID); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("ReadStateStrict unterminated event error = %v, want ErrCorrupt", err)
			}
			nextTime := state.UpdatedAt.Add(time.Second)
			if err := AppendEvent(root, ExperimentEvent{Time: nextTime, Event: tc.event, From: tc.from, To: tc.to}); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("AppendEvent unterminated event error = %v, want ErrCorrupt", err)
			}
			if _, err := Activate(apex, e.ID, nextTime); err == nil || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("Activate unterminated event error = %v, want ErrCorrupt", err)
			}
			after := snapshotFilesForTest(t, root)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("unterminated event failures modified persisted artifacts")
			}
		})
	}
}

func assertCorruptTreeAgreement(t *testing.T, apex, experimentID string) {
	t.Helper()
	if _, err := ReadManifestStrict(apex, experimentID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
		t.Fatalf("ReadManifestStrict error = %v, want ErrCorrupt", err)
	}
	if _, err := ReadStateStrict(apex, experimentID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrIncomplete) {
		t.Fatalf("ReadStateStrict error = %v, want ErrCorrupt", err)
	}
	if _, err := ReadTrialPlansStrict(apex, experimentID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrIncomplete) {
		t.Fatalf("ReadTrialPlansStrict error = %v, want ErrCorrupt", err)
	}
	if _, _, _, err := Inspect(apex, experimentID); err == nil || !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrNotFound) {
		t.Fatalf("Inspect error = %v, want ErrCorrupt", err)
	}
}

func assertLegitimateIncompleteTree(t *testing.T, apex, experimentID string) {
	t.Helper()
	if _, err := ReadManifestStrict(apex, experimentID); err != nil {
		t.Fatalf("ReadManifestStrict valid incomplete tree error = %v", err)
	}
	state, err := ReadStateStrict(apex, experimentID)
	if err != nil {
		t.Fatalf("ReadStateStrict valid incomplete tree error = %v", err)
	}
	if state.PlanningComplete {
		t.Fatal("legitimate incomplete tree reported planning complete")
	}
	if _, err := ReadTrialPlansStrict(apex, experimentID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("ReadTrialPlansStrict valid incomplete tree error = %v, want ErrIncomplete", err)
	}
	e, gotState, plans, err := Inspect(apex, experimentID)
	if err != nil || e == nil || gotState == nil || plans != nil {
		t.Fatalf("Inspect valid incomplete tree = %+v %+v %+v %v", e, gotState, plans, err)
	}
}

func TestIncompletePlanningTreeValidation(t *testing.T) {
	t.Run("manifest-only tree with orphan marker sidecar", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		_, _, root := persistManifest(t, apex, e)
		orphan := filepath.Join(root, PlansDirName, "planning-complete.sha256")
		if err := os.WriteFile(orphan, []byte(strings.Repeat("a", 64)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		assertCorruptTreeAgreement(t, apex, e.ID)
	})

	t.Run("unexpected files in incomplete planning trees", func(t *testing.T) {
		for _, rel := range []string{
			filepath.Join(PlansDirName, "unexpected.txt"),
			filepath.Join(TrialsDirName, "unexpected.txt"),
			filepath.Join(PairsDirName, "unexpected.txt"),
		} {
			t.Run(rel, func(t *testing.T) {
				apex := t.TempDir()
				e := validExperiment()
				_, _, root := persistManifest(t, apex, e)
				if err := os.WriteFile(filepath.Join(root, rel), []byte("unexpected"), 0o644); err != nil {
					t.Fatal(err)
				}
				assertCorruptTreeAgreement(t, apex, e.ID)
			})
		}
	})

	t.Run("symlinked child directories in incomplete planning", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink behavior requires native Windows verification")
		}
		for _, dirName := range []string{PlansDirName, TrialsDirName, PairsDirName} {
			t.Run(dirName, func(t *testing.T) {
				apex := t.TempDir()
				e := validExperiment()
				_, _, root := persistManifest(t, apex, e)
				target := filepath.Join(root, dirName)
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				outside := t.TempDir()
				if err := os.Symlink(outside, target); err != nil {
					t.Skipf("cannot create symlink: %v", err)
				}
				assertCorruptTreeAgreement(t, apex, e.ID)
			})
		}
	})

	t.Run("non-directory child paths in incomplete planning", func(t *testing.T) {
		for _, dirName := range []string{PlansDirName, TrialsDirName, PairsDirName} {
			t.Run(dirName, func(t *testing.T) {
				apex := t.TempDir()
				e := validExperiment()
				_, _, root := persistManifest(t, apex, e)
				target := filepath.Join(root, dirName)
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("not a directory"), 0o644); err != nil {
					t.Fatal(err)
				}
				assertCorruptTreeAgreement(t, apex, e.ID)
			})
		}
	})

	t.Run("corrupt or orphaned partial planning artifact", func(t *testing.T) {
		t.Run("corrupt trial JSON without sidecar", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, _, root := persistManifest(t, apex, e)
			path := filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".json")
			if err := os.WriteFile(path, []byte("{corrupt"), 0o644); err != nil {
				t.Fatal(err)
			}
			assertCorruptTreeAgreement(t, apex, e.ID)
		})
		t.Run("orphan trial sidecar without JSON", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, _, root := persistManifest(t, apex, e)
			path := filepath.Join(root, TrialsDirName, set.Trials[0].TrialID+".sha256")
			if err := os.WriteFile(path, []byte(strings.Repeat("a", 64)+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			assertCorruptTreeAgreement(t, apex, e.ID)
		})
	})

	t.Run("legitimate partial planning artifacts", func(t *testing.T) {
		t.Run("manifest only", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, _, _ := persistManifest(t, apex, e)
			assertLegitimateIncompleteTree(t, apex, e.ID)
			if _, err := ReadTrialStrict(apex, e.ID, set.Trials[0].TrialID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("ReadTrialStrict incomplete error = %v, want ErrIncomplete", err)
			}
		})
		t.Run("trial plans before pairs", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, _, _ := persistManifest(t, apex, e)
			if err := WriteTrialPlans(apex, e.ID, set); err != nil {
				t.Fatal(err)
			}
			assertLegitimateIncompleteTree(t, apex, e.ID)
		})
		t.Run("pairs before trial plans", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			_, pairs, _ := persistManifest(t, apex, e)
			if err := WritePairs(apex, e.ID, pairs); err != nil {
				t.Fatal(err)
			}
			assertLegitimateIncompleteTree(t, apex, e.ID)
		})
		t.Run("trial plans and pairs without marker", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, pairs, _ := persistManifest(t, apex, e)
			if err := WriteTrialPlans(apex, e.ID, set); err != nil {
				t.Fatal(err)
			}
			if err := WritePairs(apex, e.ID, pairs); err != nil {
				t.Fatal(err)
			}
			assertLegitimateIncompleteTree(t, apex, e.ID)
			if _, err := ReadPairStrict(apex, e.ID, pairs[0].PairID); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("ReadPairStrict incomplete error = %v, want ErrIncomplete", err)
			}
		})
		t.Run("JSON artifacts before sidecars during interrupted writes", func(t *testing.T) {
			apex := t.TempDir()
			e := validExperiment()
			set, pairs, root := persistManifest(t, apex, e)
			if err := WriteTrialPlans(apex, e.ID, set); err != nil {
				t.Fatal(err)
			}
			if err := WritePairs(apex, e.ID, pairs); err != nil {
				t.Fatal(err)
			}
			for _, rel := range []string{
				filepath.Join(PlansDirName, "trials.sha256"),
				filepath.Join(TrialsDirName, set.Trials[0].TrialID+".sha256"),
				filepath.Join(PairsDirName, pairs[0].PairID+".sha256"),
			} {
				if err := os.Remove(filepath.Join(root, rel)); err != nil {
					t.Fatal(err)
				}
			}
			assertLegitimateIncompleteTree(t, apex, e.ID)
		})
	})
}

func TestUnpairedCompletedPlanningRejectsSymlinkedPairsDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink behavior requires native Windows verification")
	}
	apex := t.TempDir()
	e := validExperiment()
	e.Design.Type = DesignUnpaired
	e.Pairing = PairingPolicy{Mode: DesignUnpaired}
	set, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 0 {
		t.Fatalf("unpaired experiment produced %d pairs", len(pairs))
	}
	_, _, root := persistManifest(t, apex, e)
	if err := WritePlanningSet(apex, e.ID, set, nil); err != nil {
		t.Fatal(err)
	}
	pairsPath := filepath.Join(root, PairsDirName)
	if err := os.Remove(pairsPath); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, pairsPath); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	assertCorruptTreeAgreement(t, apex, e.ID)
}

func TestWriteManifestPreflightIsNonMutating(t *testing.T) {
	t.Run("oversized valid manifest leaves no wedged layout and retry succeeds", func(t *testing.T) {
		apex := t.TempDir()
		oversized := validExperiment()
		text := strings.Repeat("a", MaxPromptTextBytes)
		fingerprint := sha256TestString(text)
		for i := range oversized.Conditions {
			oversized.Conditions[i].Prompt = PromptConfiguration{Text: text, Fingerprint: fingerprint}
		}
		if err := Validate(oversized); err != nil {
			t.Fatalf("oversized test manifest is not semantically valid: %v", err)
		}
		data, err := MarshalJSON(oversized)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) <= MaxExperimentJSONBytes {
			t.Fatalf("oversized test manifest JSON is only %d bytes", len(data))
		}
		root, err := ExperimentRoot(apex, oversized.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := WriteManifest(apex, oversized); err == nil {
			t.Fatal("WriteManifest accepted an oversized manifest")
		}
		if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("oversized manifest failure left experiment root: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(apex, ExperimentsDirName)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("deterministic preflight created parent lock directory: %v", err)
		}
		if _, err := ReadManifestStrict(apex, oversized.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadManifestStrict after oversized failure = %v, want ErrNotFound", err)
		}
		if _, err := ReadStateStrict(apex, oversized.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadStateStrict after oversized failure = %v, want ErrNotFound", err)
		}
		if _, err := WriteManifest(apex, oversized); err == nil {
			t.Fatal("retry of oversized manifest unexpectedly succeeded")
		}
		if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("retry of oversized manifest left experiment root: %v", err)
		}
		retry := validExperiment()
		if _, err := WriteManifest(apex, retry); err != nil {
			t.Fatalf("valid retry after oversized failure was wedged: %v", err)
		}
		if _, err := ReadManifestStrict(apex, retry.ID); err != nil {
			t.Fatalf("ReadManifestStrict after valid retry failed: %v", err)
		}
	})

	t.Run("fault at earliest persistence boundary leaves no artifacts and retry succeeds", func(t *testing.T) {
		apex := t.TempDir()
		e := validExperiment()
		persistenceFaultHook = func(operation string) error {
			if operation == "manifest:before_layout" {
				return errors.New("injected pre-layout fault")
			}
			return nil
		}
		t.Cleanup(func() { persistenceFaultHook = nil })
		if _, err := WriteManifest(apex, e); err == nil {
			t.Fatal("fault injection did not fail WriteManifest before layout")
		}
		root, err := ExperimentRoot(apex, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("pre-layout failure left experiment root: %v", err)
		}
		lockPath := filepath.Join(apex, ExperimentsDirName, LockFileName)
		if info, err := os.Lstat(lockPath); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("filesystem preflight boundary did not retain regular parent lock: info=%v err=%v", info, err)
		}
		if _, err := ReadManifestStrict(apex, e.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadManifestStrict after pre-layout fault = %v, want ErrNotFound", err)
		}
		if _, err := ReadStateStrict(apex, e.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ReadStateStrict after pre-layout fault = %v, want ErrNotFound", err)
		}
		persistenceFaultHook = nil
		if _, err := WriteManifest(apex, e); err != nil {
			t.Fatalf("retry after pre-layout fault failed: %v", err)
		}
		if _, err := ReadStateStrict(apex, e.ID); err != nil {
			t.Fatalf("ReadStateStrict after retry failed: %v", err)
		}
	})

	t.Run("preflight failure does not overwrite or delete existing experiment", func(t *testing.T) {
		apex := t.TempDir()
		original := validExperiment()
		_, _, root := persistManifest(t, apex, original)
		before := snapshotFilesForTest(t, root)
		replacement := validExperiment()
		replacement.Name = "Replacement should be refused"
		if _, err := WriteManifest(apex, replacement); !errors.Is(err, ErrImmutable) {
			t.Fatalf("WriteManifest over existing experiment error = %v, want ErrImmutable", err)
		}
		after := snapshotFilesForTest(t, root)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("refused WriteManifest modified existing experiment artifacts")
		}
		got, err := ReadManifestStrict(apex, original.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != original.Name {
			t.Fatalf("existing manifest name = %q, want %q", got.Name, original.Name)
		}
	})
}

func TestPairIdentityDocumentedDerivationContract(t *testing.T) {
	e := validExperiment()
	_, pairs, err := Expand(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) == 0 {
		t.Fatal("no pairs generated")
	}
	seed := *e.Randomization.Seed
	wantID, err := StableID("pair", e.ID, "0001", e.Benchmark.FixtureManifestHash, seed)
	if err != nil {
		t.Fatal(err)
	}
	wantKey := fmt.Sprintf("benchmark.task_id=%s|benchmark.fixture_manifest_hash=%s|random.seed=%s|repetition=0001",
		e.Benchmark.TaskID, e.Benchmark.FixtureManifestHash, seed)
	if pairs[0].PairID != wantID {
		t.Fatalf("pair_id = %q, want documented derivation %q", pairs[0].PairID, wantID)
	}
	if pairs[0].PairKey != wantKey {
		t.Fatalf("pair_key = %q, want documented derivation %q", pairs[0].PairKey, wantKey)
	}

	changedKey := validExperiment()
	changedKey.Pairing.Key = []string{"benchmark.task_id", "random.seed"}
	_, changedPairs, err := Expand(changedKey)
	if err != nil {
		t.Fatal(err)
	}
	if changedPairs[0].PairID != pairs[0].PairID {
		t.Fatalf("changing declared pairing key changed pair_id: %q != %q", changedPairs[0].PairID, pairs[0].PairID)
	}
	if changedPairs[0].PairKey == pairs[0].PairKey {
		t.Fatalf("changing declared pairing key did not change pair_key: %q", changedPairs[0].PairKey)
	}
}

func FuzzParseYAML(f *testing.F) {
	f.Add([]byte("schema_version: 1\nid: fuzz\nname: Fuzz\n"))
	f.Add([]byte("schema_version: 1\nid: duplicate\nid: other\n"))
	f.Add([]byte("a: &x 1\nb: *x\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseYAML(data)
	})
}

func FuzzValidateIdentifier(f *testing.F) {
	f.Add("experiment-one")
	f.Add("../escape")
	f.Add("")
	f.Fuzz(func(t *testing.T, value string) {
		_ = ValidateIdentifier(value)
		_ = validateSafeRelativePath("path", value)
	})
}

func FuzzDecodeStrictJSON(f *testing.F) {
	f.Add([]byte(`{"trial_id":"trial-1"}`))
	f.Add([]byte(`{"unknown":true}`))
	f.Add([]byte(`{} trailing`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var trial TrialPlan
		_ = decodeStrictJSON(data, &trial)
		var pair PlannedPair
		_ = decodeStrictJSON(data, &pair)
		var event ExperimentEvent
		_ = decodeStrictJSON(data, &event)
	})
}

var (
	_ = bytes.Compare
	_ = fs.ErrNotExist
)
