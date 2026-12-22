package skills

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Fields holds the typed values read from frontmatter. Fields that were missing
// or invalid keep their zero values.
type Fields struct {
	Name          string
	Description   string
	License       string
	Compatibility string
	AllowedTools  string
	Metadata      map[string]string
	UnknownFields []string
}

// namePattern is the Agent Skills name format. APEX restricts names to ASCII
// lowercase letters, digits and single hyphens, which is stricter than the
// format allows for Unicode, to keep Skill names portable across file systems.
var namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidateFrontmatter checks frontmatter fields against the Agent Skills format.
// dirName is the name of the Skill directory, which the name field must match.
// Unknown fields produce warnings, not errors, so forward-compatible Skills still load.
func ValidateFrontmatter(doc Document, dirName string) (Fields, []Finding) {
	var fields Fields
	if !doc.HasFrontmatter {
		return fields, nil
	}

	var findings []Finding
	values := make(map[string]*yaml.Node)
	lines := make(map[string]int)

	if doc.Frontmatter != nil {
		for i := 0; i+1 < len(doc.Frontmatter.Content); i += 2 {
			keyNode := doc.Frontmatter.Content[i]
			valueNode := doc.Frontmatter.Content[i+1]
			line := absLine(keyNode.Line)

			if keyNode.Kind != yaml.ScalarNode {
				findings = append(findings, docFinding(RuleFrontmatterNotMap, SeverityError, line,
					"frontmatter keys must be plain strings",
					"Use simple string keys in the frontmatter."))
				continue
			}

			key := keyNode.Value
			if _, seen := values[key]; seen {
				findings = append(findings, docFinding(RuleYAMLInvalid, SeverityError, line,
					"duplicate frontmatter key "+strconv.Quote(key),
					"Remove the duplicate key."))
				continue
			}
			values[key] = valueNode
			lines[key] = line

			if !isKnownField(key) {
				fields.UnknownFields = append(fields.UnknownFields, key)
				findings = append(findings, docFinding(RuleUnknownField, SeverityWarning, line,
					"unknown frontmatter field "+strconv.Quote(key)+" is not part of the Agent Skills format and is not used by APEX",
					"Remove the field, or check its spelling against the Agent Skills format."))
			}
		}
	}
	sort.Strings(fields.UnknownFields)

	if node, ok := values["name"]; !ok {
		findings = append(findings, docFinding(RuleNameMissing, SeverityError, 0,
			"required field name is missing",
			"Add name: <skill-name> to the frontmatter."))
	} else if name, ok := scalarString(node); !ok {
		findings = append(findings, docFinding(RuleNameType, SeverityError, lines["name"],
			"name must be a string",
			"Quote the value if YAML parses it as a number or boolean."))
	} else {
		fields.Name = name
		findings = append(findings, validateName(name, dirName, lines["name"])...)
	}

	if node, ok := values["description"]; !ok {
		findings = append(findings, docFinding(RuleDescriptionMissing, SeverityError, 0,
			"required field description is missing",
			"Add a description that says what the Skill does and when to use it."))
	} else if description, ok := scalarString(node); !ok {
		findings = append(findings, docFinding(RuleDescriptionType, SeverityError, lines["description"],
			"description must be a string",
			"Quote the value if YAML parses it as something other than text."))
	} else {
		fields.Description = description
		findings = append(findings, validateDescription(description, lines["description"])...)
	}

	findings = append(findings, readOptionalString(values, lines, "license", RuleLicenseType, &fields.License)...)
	findings = append(findings, readOptionalString(values, lines, "compatibility", RuleCompatibilityType, &fields.Compatibility)...)
	if utf8.RuneCountInString(fields.Compatibility) > MaxCompatibilityLength {
		findings = append(findings, docFinding(RuleCompatibilityLength, SeverityError, lines["compatibility"],
			fmt.Sprintf("compatibility is %d characters; the maximum is %d",
				utf8.RuneCountInString(fields.Compatibility), MaxCompatibilityLength),
			"Shorten the compatibility description."))
	}
	findings = append(findings, readOptionalString(values, lines, "allowed-tools", RuleAllowedToolsType, &fields.AllowedTools)...)

	if node, ok := values["metadata"]; ok {
		fields.Metadata = make(map[string]string)
		findings = append(findings, readMetadata(node, lines["metadata"], fields.Metadata)...)
	}

	return fields, findings
}

// isKnownField reports whether key is defined by the Agent Skills format.
func isKnownField(key string) bool {
	switch key {
	case "name", "description", "license", "compatibility", "allowed-tools", "metadata":
		return true
	default:
		return false
	}
}

// scalarString returns the value of a plain or quoted YAML string node.
// Numbers, booleans, nulls and collections are rejected.
func scalarString(node *yaml.Node) (string, bool) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", false
	}
	return node.Value, true
}

func validateName(name, dirName string, line int) []Finding {
	var findings []Finding
	switch {
	case len(name) < 1 || len(name) > MaxNameLength:
		findings = append(findings, docFinding(RuleNameLength, SeverityError, line,
			fmt.Sprintf("name must be 1 to %d characters, got %d", MaxNameLength, len(name)),
			"Choose a shorter name."))
	case !namePattern.MatchString(name):
		findings = append(findings, docFinding(RuleNameFormat, SeverityError, line,
			fmt.Sprintf("name %q must use only lowercase ASCII letters, digits and single hyphens, and must not start or end with a hyphen", name),
			"Rename the Skill, for example to \"pdf-summarizer\"."))
	}

	if name != dirName {
		findings = append(findings, docFinding(RuleNameDirMismatch, SeverityError, line,
			fmt.Sprintf("name %q does not match the Skill directory name %q", name, dirName),
			"Make the name field and the directory name identical."))
	}
	return findings
}

func validateDescription(description string, line int) []Finding {
	length := utf8.RuneCountInString(strings.TrimSpace(description))
	switch {
	case length == 0:
		return []Finding{docFinding(RuleDescriptionEmpty, SeverityError, line,
			"description must not be empty",
			"Describe what the Skill does and when an agent should use it.")}
	case length > MaxDescriptionLength:
		return []Finding{docFinding(RuleDescriptionLength, SeverityError, line,
			fmt.Sprintf("description is %d characters; the maximum is %d", length, MaxDescriptionLength),
			"Shorten the description.")}
	}
	return nil
}

// readOptionalString reads an optional string field into out. It returns a
// finding when the field is present but is not a string.
func readOptionalString(values map[string]*yaml.Node, lines map[string]int, key, ruleID string, out *string) []Finding {
	node, ok := values[key]
	if !ok {
		return nil
	}
	s, ok := scalarString(node)
	if !ok {
		return []Finding{docFinding(ruleID, SeverityError, lines[key],
			key+" must be a string",
			"Quote the value or use plain text.")}
	}
	*out = s
	return nil
}

// readMetadata reads the metadata mapping, which must map string keys to string values.
func readMetadata(node *yaml.Node, line int, out map[string]string) []Finding {
	const message = "metadata must be a mapping of string keys to string values"
	if node.Kind != yaml.MappingNode {
		return []Finding{docFinding(RuleMetadataType, SeverityError, line, message,
			"Write metadata as nested key: value pairs with quoted string values.")}
	}

	var findings []Finding
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		valueNode := node.Content[i+1]
		keyLine := absLine(keyNode.Line)

		key, keyOK := scalarString(keyNode)
		value, valueOK := scalarString(valueNode)
		if !keyOK || !valueOK {
			findings = append(findings, docFinding(RuleMetadataType, SeverityError, keyLine, message,
				"Quote metadata keys and values so they are strings."))
			continue
		}
		if _, dup := out[key]; dup {
			findings = append(findings, docFinding(RuleMetadataType, SeverityError, keyLine,
				"duplicate metadata key "+strconv.Quote(key),
				"Remove the duplicate key."))
			continue
		}
		out[key] = value
	}
	return findings
}
