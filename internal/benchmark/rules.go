package benchmark

import "github.com/apex-skillbench/apex-skillbench/internal/findings"

// Rule identifiers for benchmark findings. They are part of the public output:
// never renumber a rule; retire it and add a new one instead.

// Syntax and document shape (BEN001-BEN006).
const RuleNotUTF8 = "BEN001"
const RuleYAMLSyntax = "BEN002"
const RuleNotMapping = "BEN003"
const RuleUnknownField = "BEN004"
const RuleWrongType = "BEN005"
const RuleDuplicateKey = "BEN006"

// Schema version (BEN010-BEN011).
const RuleSchemaMissing = "BEN010"
const RuleSchemaUnsupported = "BEN011"

// Required fields, identifiers and uniqueness (BEN012-BEN015, BEN040).
const RuleRequiredMissing = "BEN012"
const RuleInvalidIdentifier = "BEN013"
const RuleIdentifierLength = "BEN014"
const RuleDuplicateTaskID = "BEN015"
const RuleDuplicateTag = "BEN040"

// Ranges, sizes and counts (BEN016-BEN018).
const RuleOutOfRange = "BEN016"
const RuleTooMany = "BEN017"
const RuleTooLong = "BEN018"

// Categories, difficulty and versions (BEN019-BEN020, BEN035).
const RuleInvalidCategory = "BEN019"
const RuleInvalidDifficulty = "BEN020"
const RuleVersionFormat = "BEN035"

// Paths (BEN021-BEN023).
const RuleAbsolutePath = "BEN021"
const RuleTraversal = "BEN022"
const RuleInvalidPath = "BEN023"

// Evaluation checks (BEN024, BEN026-BEN027, BEN041).
const RuleUnknownCheckType = "BEN024"
const RuleInvalidPointer = "BEN026"
const RuleShellCommand = "BEN027"
const RuleInvalidArgument = "BEN041"

// Files and fixtures (BEN028-BEN034, BEN042).
const RuleSuiteTooLarge = "BEN028"
const RuleFixtureMissing = "BEN029"
const RuleFixtureSymlink = "BEN030"
const RuleFixtureEscape = "BEN031"
const RuleFixtureLimit = "BEN032"
const RuleSuiteMissing = "BEN033"
const RuleSuiteNotRegular = "BEN034"
const RuleReadError = "BEN042"

// Metadata (BEN036).
const RuleMetadataInvalid = "BEN036"

// suiteFinding builds a finding located in suite.yaml.
func suiteFinding(ruleID string, severity findings.Severity, line int, field, message, remediation string) findings.Finding {
	return findings.Finding{
		RuleID:      ruleID,
		Severity:    severity,
		Path:        SuiteFileName,
		Line:        line,
		Field:       field,
		Message:     message,
		Remediation: remediation,
	}
}

// fsFinding builds a finding about a path relative to the suite directory.
func fsFinding(ruleID string, severity findings.Severity, path, message, remediation string) findings.Finding {
	return findings.Finding{
		RuleID:      ruleID,
		Severity:    severity,
		Path:        path,
		Message:     message,
		Remediation: remediation,
	}
}
