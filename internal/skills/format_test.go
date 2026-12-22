package skills

import (
	"strings"
	"testing"
)

// validateContent runs the pure pipeline (parse, frontmatter, policy) on content
// for a Skill directory named dirName.
func validateContent(t *testing.T, content, dirName string) (Fields, []Finding) {
	t.Helper()
	doc, findings := ParseDocument([]byte(content))
	fields, fmFindings := ValidateFrontmatter(doc, dirName)
	findings = append(findings, fmFindings...)
	findings = append(findings, ValidatePolicy(doc)...)
	return fields, findings
}

func frontmatter(fields string) string {
	return "---\n" + fields + "---\n\nInstructions.\n"
}

func TestFormatValidMinimal(t *testing.T) {
	fields, findings := validateContent(t, validSkillMD, "my-skill")
	if len(findings) != 0 {
		t.Fatalf("unexpected findings: %+v", findings)
	}
	if fields.Name != "my-skill" || fields.Description != "Summarizes PDF files." {
		t.Fatalf("fields = %+v", fields)
	}
}

func TestFormatNameRules(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		wantRule string
	}{
		{"missing name", "description: x\n", RuleNameMissing},
		{"numeric name", "name: 123\ndescription: x\n", RuleNameType},
		{"uppercase", "name: My-Skill\ndescription: x\n", RuleNameFormat},
		{"leading hyphen", "name: -skill\ndescription: x\n", RuleNameFormat},
		{"trailing hyphen", "name: skill-\ndescription: x\n", RuleNameFormat},
		{"double hyphen", "name: my--skill\ndescription: x\n", RuleNameFormat},
		{"underscore", "name: my_skill\ndescription: x\n", RuleNameFormat},
		{"space", "name: \"my skill\"\ndescription: x\n", RuleNameFormat},
		{"non-ascii", "name: \"skillé\"\ndescription: x\n", RuleNameFormat},
		{"too long", "name: " + strings.Repeat("a", MaxNameLength+1) + "\ndescription: x\n", RuleNameLength},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, findings := validateContent(t, frontmatter(tc.value), "my-skill")
			assertFindingRule(t, findings, tc.wantRule)
		})
	}
}

func TestFormatNameMustMatchDirectory(t *testing.T) {
	_, findings := validateContent(t, validSkillMD, "other-dir")
	assertFindingRule(t, findings, RuleNameDirMismatch)
}

func TestFormatNameAtMaximumLengthIsAccepted(t *testing.T) {
	name := strings.Repeat("a", MaxNameLength)
	_, findings := validateContent(t, frontmatter("name: "+name+"\ndescription: x\n"), name)
	if len(findings) != 0 {
		t.Fatalf("name of %d characters should be accepted: %+v", MaxNameLength, findings)
	}
}

func TestFormatDescriptionRules(t *testing.T) {
	cases := []struct {
		name     string
		value    string
		wantRule string
	}{
		{"missing description", "name: my-skill\n", RuleDescriptionMissing},
		{"numeric description", "name: my-skill\ndescription: 42\n", RuleDescriptionType},
		{"empty description", "name: my-skill\ndescription: \"   \"\n", RuleDescriptionEmpty},
		{"too long description", "name: my-skill\ndescription: \"" + strings.Repeat("d", MaxDescriptionLength+1) + "\"\n", RuleDescriptionLength},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, findings := validateContent(t, frontmatter(tc.value), "my-skill")
			assertFindingRule(t, findings, tc.wantRule)
		})
	}
}

func TestFormatDescriptionAtMaximumLengthIsAccepted(t *testing.T) {
	desc := strings.Repeat("d", MaxDescriptionLength)
	_, findings := validateContent(t, frontmatter("name: my-skill\ndescription: \""+desc+"\"\n"), "my-skill")
	if len(findings) != 0 {
		t.Fatalf("description of %d characters should be accepted: %+v", MaxDescriptionLength, findings)
	}
}

func TestFormatOptionalFieldsAccepted(t *testing.T) {
	content := frontmatter(strings.Join([]string{
		"name: my-skill",
		"description: Summarizes PDF files.",
		"license: Apache-2.0",
		"compatibility: Works with any agent that reads SKILL.md.",
		"allowed-tools: Read Grep",
		"metadata:",
		"  author: example-org",
		"  version: \"1.2.0\"",
		"",
	}, "\n"))
	fields, findings := validateContent(t, content, "my-skill")
	if len(findings) != 0 {
		t.Fatalf("optional fields should be accepted: %+v", findings)
	}
	if fields.License != "Apache-2.0" || fields.AllowedTools != "Read Grep" {
		t.Fatalf("fields = %+v", fields)
	}
	if fields.Metadata["author"] != "example-org" || fields.Metadata["version"] != "1.2.0" {
		t.Fatalf("metadata = %+v", fields.Metadata)
	}
}

func TestFormatMetadataMustBeStringMapping(t *testing.T) {
	cases := map[string]string{
		"non-string value": "metadata:\n  count: 3\n",
		"not a mapping":    "metadata: just-text\n",
		"nested mapping":   "metadata:\n  outer:\n    inner: x\n",
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			_, findings := validateContent(t, frontmatter("name: my-skill\ndescription: x\n"+extra), "my-skill")
			assertFindingRule(t, findings, RuleMetadataType)
		})
	}
}

func TestFormatOptionalFieldTypeErrors(t *testing.T) {
	cases := map[string]struct {
		extra    string
		wantRule string
	}{
		"license numeric":        {"license: 42\n", RuleLicenseType},
		"compatibility numeric":  {"compatibility: 7\n", RuleCompatibilityType},
		"allowed-tools numeric":  {"allowed-tools: 9\n", RuleAllowedToolsType},
		"compatibility too long": {"compatibility: \"" + strings.Repeat("c", MaxCompatibilityLength+1) + "\"\n", RuleCompatibilityLength},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, findings := validateContent(t, frontmatter("name: my-skill\ndescription: x\n"+tc.extra), "my-skill")
			assertFindingRule(t, findings, tc.wantRule)
		})
	}
}

func TestFormatUnknownFieldIsWarningNotError(t *testing.T) {
	fields, findings := validateContent(t, frontmatter("name: my-skill\ndescription: x\nfuture-field: yes\n"), "my-skill")
	assertFindingRule(t, findings, RuleUnknownField)
	for _, f := range findings {
		if f.RuleID == RuleUnknownField && f.Severity != SeverityWarning {
			t.Fatalf("unknown field severity = %q, want warning", f.Severity)
		}
		if f.Severity == SeverityError {
			t.Fatalf("unknown field must not produce an error: %+v", f)
		}
	}
	if len(fields.UnknownFields) != 1 || fields.UnknownFields[0] != "future-field" {
		t.Fatalf("UnknownFields = %v", fields.UnknownFields)
	}
}

func TestFormatDuplicateTopLevelKeyIsError(t *testing.T) {
	_, findings := validateContent(t, frontmatter("name: my-skill\nname: other\ndescription: x\n"), "my-skill")
	assertFindingRule(t, findings, RuleYAMLInvalid)
}

func TestPolicyEmptyBodyWarning(t *testing.T) {
	_, findings := validateContent(t, "---\nname: my-skill\ndescription: x\n---\n", "my-skill")
	assertFindingRule(t, findings, RuleBodyEmpty)
	for _, f := range findings {
		if f.Severity == SeverityError {
			t.Fatalf("empty body must be a warning, got %+v", f)
		}
	}
}

func TestPolicyLongBodyWarning(t *testing.T) {
	body := strings.Repeat("line\n", RecommendedMaxBodyLines+1)
	_, findings := validateContent(t, "---\nname: my-skill\ndescription: x\n---\n"+body, "my-skill")
	assertFindingRule(t, findings, RuleBodyTooLong)
}
