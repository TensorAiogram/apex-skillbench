package skills

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// SkillFileName is the required entry-point file of a Skill directory.
const SkillFileName = "SKILL.md"

// frontmatterStartLine is the 1-based file line on which frontmatter text begins.
// Line 1 holds the opening "---" delimiter.
const frontmatterStartLine = 2

var yamlLinePattern = regexp.MustCompile(`line (\d+)`)

// Document is a parsed SKILL.md file. It performs no I/O.
type Document struct {
	// HasFrontmatter is true when the frontmatter block was delimited and decoded
	// successfully. An empty frontmatter block counts as present.
	HasFrontmatter bool
	// Frontmatter is the top-level mapping node. It is nil when the frontmatter is empty.
	Frontmatter *yaml.Node
	// Body is the Markdown text after the closing delimiter.
	Body      string
	BodyLines int
}

// ParseDocument parses the raw bytes of a SKILL.md file. A leading UTF-8 byte
// order mark is ignored, and CRLF line endings are accepted.
func ParseDocument(content []byte) (Document, []Finding) {
	if !utf8.Valid(content) {
		return Document{}, []Finding{docFinding(RuleNotUTF8, SeverityError, 0,
			"SKILL.md is not valid UTF-8",
			"Re-save SKILL.md as UTF-8 text.")}
	}

	text := strings.TrimPrefix(string(content), "\ufeff")
	lines := strings.SplitAfter(text, "\n")

	if trimEOL(lines[0]) != "---" {
		return Document{}, []Finding{docFinding(RuleFrontmatterMissing, SeverityError, 1,
			"SKILL.md must begin with a YAML frontmatter block delimited by '---' lines",
			"Add a frontmatter block with name and description at the top of SKILL.md.")}
	}

	closing := -1
	for i := 1; i < len(lines); i++ {
		if trimEOL(lines[i]) == "---" {
			closing = i
			break
		}
	}
	if closing < 0 {
		return Document{}, []Finding{docFinding(RuleFrontmatterUnclosed, SeverityError, 1,
			"the frontmatter block is not closed by a '---' line",
			"Add a '---' line after the frontmatter fields.")}
	}

	frontText := strings.Join(lines[1:closing], "")
	body := strings.Join(lines[closing+1:], "")
	doc := Document{Body: body, BodyLines: countLines(body)}

	if strings.TrimSpace(frontText) == "" {
		doc.HasFrontmatter = true
		return doc, nil
	}

	var root yaml.Node
	if err := yaml.Unmarshal([]byte(frontText), &root); err != nil {
		return Document{Body: body, BodyLines: doc.BodyLines}, []Finding{yamlFinding(err)}
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		doc.HasFrontmatter = true
		return doc, nil
	}

	node := root.Content[0]
	if node.Kind != yaml.MappingNode {
		return Document{Body: body, BodyLines: doc.BodyLines}, []Finding{docFinding(RuleFrontmatterNotMap, SeverityError, frontmatterStartLine,
			"frontmatter must be a YAML mapping of key: value pairs",
			"Write the frontmatter as key: value lines, for example name: my-skill.")}
	}

	doc.HasFrontmatter = true
	doc.Frontmatter = node
	return doc, nil
}

// yamlFinding converts a YAML decoding error into a finding, extracting the
// line number when the YAML library reports one.
func yamlFinding(err error) Finding {
	line := 0
	if m := yamlLinePattern.FindStringSubmatch(err.Error()); m != nil {
		if n, convErr := strconv.Atoi(m[1]); convErr == nil {
			line = absLine(n)
		}
	}
	return docFinding(RuleYAMLInvalid, SeverityError, line,
		"frontmatter is not valid YAML: "+err.Error(),
		"Fix the YAML syntax in the frontmatter block.")
}

// absLine converts a line number relative to the frontmatter text into a line
// number relative to the whole file. It returns 0 for unknown positions.
func absLine(relative int) int {
	if relative < 1 {
		return 0
	}
	return frontmatterStartLine + relative - 1
}

func trimEOL(s string) string {
	return strings.TrimRight(s, "\r\n")
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}
