package evaluation

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"time"
)

// ComparisonFinding is a factual compatibility or missing-data explanation.
type ComparisonFinding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// ComparisonMetric is a measured difference when denominator and source data are valid.
type ComparisonMetric struct {
	Available       bool     `json:"available"`
	Baseline        *float64 `json:"baseline,omitempty"`
	Skill           *float64 `json:"skill_enabled,omitempty"`
	Difference      *float64 `json:"difference,omitempty"`
	RelativePercent *float64 `json:"relative_percent,omitempty"`
	Unit            string   `json:"unit,omitempty"`
}

// ComparisonResult compares baseline and Skill-enabled evidence.
type ComparisonResult struct {
	SchemaVersion       int                         `json:"schema_version"`
	ComparisonID        string                      `json:"comparison_id"`
	BenchmarkID         string                      `json:"benchmark_id"`
	BenchmarkVersion    string                      `json:"benchmark_version,omitempty"`
	TaskID              string                      `json:"task_id"`
	DefinitionHash      string                      `json:"definition_hash"`
	BaselineRunIDs      []string                    `json:"baseline_run_ids"`
	SkillRunIDs         []string                    `json:"skill_enabled_run_ids"`
	Agent               Identity                    `json:"agent"`
	Model               string                      `json:"model,omitempty"`
	SkillID             string                      `json:"skill_id,omitempty"`
	SkillHash           string                      `json:"skill_hash,omitempty"`
	FixtureManifestHash string                      `json:"fixture_manifest_hash,omitempty"`
	BenchmarkHash       string                      `json:"benchmark_hash,omitempty"`
	ComparedAt          time.Time                   `json:"compared_at"`
	Valid               bool                        `json:"valid"`
	SampleCount         int                         `json:"sample_count"`
	Findings            []ComparisonFinding         `json:"findings"`
	BaselineCoverage    EvidenceCoverage            `json:"baseline_coverage"`
	SkillCoverage       EvidenceCoverage            `json:"skill_coverage"`
	AnalysisEligibility AnalysisEligibility         `json:"analysis_eligibility"`
	Metrics             map[string]ComparisonMetric `json:"metrics"`
}

// Compatible compares the fields that make a controlled Skill experiment valid.
func Compatible(baseline, skill *Result) (bool, []ComparisonFinding) {
	if baseline == nil || skill == nil {
		out := make([]ComparisonFinding, 0)
		if baseline == nil {
			out = append(out, ComparisonFinding{Code: "missing_baseline", Severity: SeverityHigh, Message: "baseline evaluation is missing"})
		}
		if skill == nil {
			out = append(out, ComparisonFinding{Code: "missing_skill_result", Severity: SeverityHigh, Message: "Skill-enabled evaluation is missing"})
		}
		return false, out
	}
	findings := make([]ComparisonFinding, 0)
	if baseline.BenchmarkID != skill.BenchmarkID {
		findings = append(findings, incompatibleFinding("different_benchmark", "benchmark IDs differ"))
	}
	if baseline.BenchmarkVersion != skill.BenchmarkVersion {
		findings = append(findings, incompatibleFinding("different_benchmark_version", "benchmark versions differ"))
	}
	if baseline.TaskID != skill.TaskID {
		findings = append(findings, incompatibleFinding("different_task", "task IDs differ"))
	}
	if baseline.DefinitionHash == "" || skill.DefinitionHash == "" {
		findings = append(findings, incompatibleFinding("missing_definition_hash", "benchmark definition hash is missing"))
	} else if baseline.DefinitionHash != skill.DefinitionHash {
		findings = append(findings, incompatibleFinding("different_definition_hash", "benchmark definition hashes differ"))
	}
	if baseline.FixtureManifestHash != skill.FixtureManifestHash {
		findings = append(findings, incompatibleFinding("different_fixture_hash", "fixture manifest hashes differ"))
	}
	if baseline.RunID == skill.RunID {
		findings = append(findings, incompatibleFinding("same_run", "baseline and Skill-enabled runs must be separate runs"))
	}
	if baseline.Agent.ID != skill.Agent.ID {
		findings = append(findings, incompatibleFinding("different_agent", "Agent identities differ"))
	}
	if baseline.Agent.Version != skill.Agent.Version {
		findings = append(findings, incompatibleFinding("different_agent_version", "Agent versions differ"))
	}
	if baseline.Model != skill.Model {
		findings = append(findings, incompatibleFinding("different_model", "resolved/requested model identities differ"))
	}
	if baseline.Status == StatusError || baseline.Status == StatusUnavailable || skill.Status == StatusError || skill.Status == StatusUnavailable {
		findings = append(findings, incompatibleFinding("incomplete_evaluation", "one or both evaluations are incomplete"))
	}
	if len(skill.Skills) == 0 {
		findings = append(findings, incompatibleFinding("missing_skill_evidence", "treatment run has no mounted Skill evidence"))
	} else {
		targets := skillSet(skill.Skills)
		if len(targets) != 1 {
			findings = append(findings, incompatibleFinding("unexpected_additional_skills", "treatment must contain exactly one target Skill unless an experiment explicitly supports extras"))
		}
		for id, hash := range targets {
			if hash == "" {
				findings = append(findings, incompatibleFinding("missing_skill_hash", fmt.Sprintf("treatment Skill %q has no content hash", id)))
			}
			if bh, ok := skillSet(baseline.Skills)[id]; ok {
				if bh != hash {
					findings = append(findings, incompatibleFinding("different_skill_hash", fmt.Sprintf("target Skill %q has a different hash", id)))
				}
				findings = append(findings, incompatibleFinding("baseline_has_target_skill", fmt.Sprintf("baseline unexpectedly mounts target Skill %q", id)))
			}
		}
	}
	for _, s := range baseline.Skills {
		if _, treatmentHas := skillSet(skill.Skills)[s.ID]; !treatmentHas {
			findings = append(findings, incompatibleFinding("unexpected_baseline_skill", fmt.Sprintf("baseline mounts unexpected Skill %q", s.ID)))
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].Code < findings[j].Code })
	return len(findings) == 0, findings
}

func incompatibleFinding(code, message string) ComparisonFinding {
	return ComparisonFinding{Code: code, Severity: SeverityHigh, Message: message}
}

func skillSet(skills []SkillEvidence) map[string]string {
	out := make(map[string]string)
	for _, skill := range skills {
		out[skill.ID] = skill.ContentHash
	}
	return out
}

// Compare creates a comparison for one pair of completed evaluation reports.
func Compare(baseline, skill *Result, now time.Time) (*ComparisonResult, error) {
	valid, findings := Compatible(baseline, skill)
	base := []string{}
	skillRuns := []string{}
	var benchmarkID, benchmarkVersion, fixtureHash, benchmarkHash, model, taskID, definitionHash string
	agent := Identity{}
	skillID, skillHash := "", ""
	if baseline != nil {
		base = []string{baseline.RunID}
		benchmarkID = baseline.BenchmarkID
		benchmarkVersion = baseline.BenchmarkVersion
		taskID = baseline.TaskID
		definitionHash = baseline.DefinitionHash
		fixtureHash = baseline.FixtureManifestHash
		agent = baseline.Agent
		model = baseline.Model
	}
	if skill != nil {
		skillRuns = []string{skill.RunID}
		if benchmarkID == "" {
			benchmarkID = skill.BenchmarkID
		}
		if taskID == "" {
			taskID = skill.TaskID
		}
		if definitionHash == "" {
			definitionHash = skill.DefinitionHash
		}
		for _, s := range skill.Skills {
			skillID, skillHash = s.ID, s.ContentHash
			break
		}
	}
	if benchmarkID == "" {
		findings = append(findings, ComparisonFinding{Code: "missing_benchmark", Severity: SeverityHigh, Message: "benchmark identity is missing"})
		valid = false
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	baselineCoverage, skillCoverage, eligibility := ComputeComparisonEligibility(baseline, skill)
	out := &ComparisonResult{
		SchemaVersion: ComparisonSchemaVersion, ComparisonID: "comparison-" + hex.EncodeToString(buf),
		BenchmarkID: benchmarkID, BenchmarkVersion: benchmarkVersion,
		TaskID: taskID, DefinitionHash: definitionHash,
		BaselineRunIDs: base, SkillRunIDs: skillRuns,
		Agent: agent, Model: model, SkillID: skillID, SkillHash: skillHash,
		FixtureManifestHash: fixtureHash, BenchmarkHash: benchmarkHash,
		ComparedAt: now.UTC(), Valid: valid, SampleCount: 1, Findings: findings,
		BaselineCoverage: baselineCoverage, SkillCoverage: skillCoverage,
		AnalysisEligibility: eligibility,
		Metrics:             make(map[string]ComparisonMetric),
	}
	if !valid {
		return out, nil
	}
	compareMetric(out.Metrics, "task_score", baseline.Task.Score, skill.Task.Score, "percent")
	compareMetric(out.Metrics, "task_success_rate", baselineSuccessRate(baseline), skillSuccessRate(skill), "percent")
	compareMetric(out.Metrics, "check_pass_rate", baseline.Aggregate.CheckPassRate, skill.Aggregate.CheckPassRate, "percent")
	copyMeasurementDifference(out.Metrics, "agent_duration_ms", baseline, skill, "ms")
	copyMeasurementDifference(out.Metrics, "input_tokens", baseline, skill, "tokens")
	copyMeasurementDifference(out.Metrics, "output_tokens", baseline, skill, "tokens")
	copyMeasurementDifference(out.Metrics, "cost_usd", baseline, skill, "USD")
	return out, nil
}

func compareMetric(metrics map[string]ComparisonMetric, key string, baseline, skill float64, unit string) {
	b, s, d := baseline, skill, skill-baseline
	var relative *float64
	if baseline != 0 && !math.IsInf(d/baseline*100, 0) && !math.IsNaN(d/baseline*100) {
		r := d / baseline * 100
		relative = &r
	}
	metrics[key] = ComparisonMetric{Available: true, Baseline: &b, Skill: &s, Difference: &d, RelativePercent: relative, Unit: unit}
}

func copyMeasurementDifference(metrics map[string]ComparisonMetric, key string, baseline, skill *Result, unit string) {
	bm, bok := baseline.Measurements[key]
	sm, sok := skill.Measurements[key]
	if !bok || !sok || !bm.Available || !sm.Available || bm.Value == nil || sm.Value == nil {
		metrics[key] = ComparisonMetric{Available: false, Unit: unit}
		return
	}
	compareMetric(metrics, key, *bm.Value, *sm.Value, unit)
}

func baselineSuccessRate(r *Result) float64 {
	if r == nil {
		return 0
	}
	return r.Aggregate.TaskSuccessRate
}
func skillSuccessRate(r *Result) float64 {
	if r == nil {
		return 0
	}
	return r.Aggregate.TaskSuccessRate
}
