package skills

import (
	"fmt"
	"strings"
)

// ValidatePolicy applies APEX guidance that goes beyond the Agent Skills format.
// Every finding here is a warning, so policy alone never makes a Skill invalid.
func ValidatePolicy(doc Document) []Finding {
	if !doc.HasFrontmatter {
		return nil
	}

	var findings []Finding
	if strings.TrimSpace(doc.Body) == "" {
		findings = append(findings, docFinding(RuleBodyEmpty, SeverityWarning, 0,
			"SKILL.md has no instructions after the frontmatter",
			"Add Markdown instructions that tell the agent what to do."))
	}
	if doc.BodyLines > RecommendedMaxBodyLines {
		findings = append(findings, docFinding(RuleBodyTooLong, SeverityWarning, 0,
			fmt.Sprintf("SKILL.md body has %d lines; the recommended maximum is %d", doc.BodyLines, RecommendedMaxBodyLines),
			"Move detailed reference material into separate files."))
	}
	return findings
}
