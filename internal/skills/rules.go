package skills

// Rule identifiers appear in CLI and JSON output and are part of the public
// interface. Never renumber a rule; retire it and add a new one instead.

// Directory and filesystem rules (DIR).
const RuleDirNotFound = "DIR001"
const RuleSkillFileMissing = "DIR002"
const RuleSkillFileNotRegular = "DIR003"
const RuleUnsupportedFileType = "DIR004"
const RuleSymlinkOutside = "DIR005"
const RuleSymlinkBroken = "DIR006"
const RuleSymlinkAbsolute = "DIR007"
const RuleSymlinkInside = "DIR008"
const RuleFileTooLarge = "DIR009"
const RuleTooManyFiles = "DIR010"
const RuleTooDeep = "DIR011"
const RuleInvalidFileName = "DIR012"
const RuleReadError = "DIR013"

// Frontmatter syntax rules (FM).
const RuleNotUTF8 = "FM001"
const RuleFrontmatterMissing = "FM002"
const RuleFrontmatterUnclosed = "FM003"
const RuleYAMLInvalid = "FM004"
const RuleFrontmatterNotMap = "FM005"
const RuleUnknownField = "FM006"

// Name rules (NAME).
const RuleNameMissing = "NAME001"
const RuleNameType = "NAME002"
const RuleNameLength = "NAME003"
const RuleNameFormat = "NAME004"
const RuleNameDirMismatch = "NAME005"

// Description rules (DESC).
const RuleDescriptionMissing = "DESC001"
const RuleDescriptionType = "DESC002"
const RuleDescriptionEmpty = "DESC003"
const RuleDescriptionLength = "DESC004"

// Optional field rules.
const RuleCompatibilityType = "COMP001"
const RuleCompatibilityLength = "COMP002"
const RuleMetadataType = "META001"
const RuleLicenseType = "LIC001"
const RuleAllowedToolsType = "TOOLS001"

// APEX policy rules (BODY). These are advisory warnings.
const RuleBodyEmpty = "BODY001"
const RuleBodyTooLong = "BODY002"

// docFinding builds a finding located in SKILL.md.
func docFinding(ruleID string, severity Severity, line int, message, remediation string) Finding {
	return Finding{
		RuleID:      ruleID,
		Severity:    severity,
		Path:        SkillFileName,
		Line:        line,
		Message:     message,
		Remediation: remediation,
	}
}

// pathFinding builds a finding located at a path relative to the Skill root.
func pathFinding(ruleID string, severity Severity, path, message, remediation string) Finding {
	return Finding{
		RuleID:      ruleID,
		Severity:    severity,
		Path:        path,
		Message:     message,
		Remediation: remediation,
	}
}
