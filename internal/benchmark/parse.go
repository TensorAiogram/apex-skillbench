package benchmark

import (
	"fmt"
	"regexp"
	"strconv"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

// Field names accepted at each level of the document. Any other key is an error.
// Strictness is deliberate: a misspelled evaluation key would otherwise change
// what is measured without anyone noticing.
var (
	suiteKeys      = []string{"schema_version", "id", "name", "description", "version", "metadata", "tasks"}
	taskKeys       = []string{"id", "name", "description", "category", "difficulty", "input", "workspace", "agent", "expected", "evaluation", "timeout_seconds", "tags", "metadata"}
	inputKeys      = []string{"instructions"}
	workspaceKeys  = []string{"fixture"}
	agentKeys      = []string{"prompt"}
	expectedKeys   = []string{"outcomes"}
	evaluationKeys = []string{"checks"}
	commonCheckKey = []string{"type", "name", "weight"}
	allCheckKeys   = []string{"type", "name", "weight", "argv", "expect_exit_code", "expect_stdout_contains", "path", "text", "pointer", "value"}
)

var yamlLinePattern = regexp.MustCompile(`line (\d+)`)

// fieldMap maps the names present in a mapping to their value nodes.
type fieldMap map[string]*yaml.Node

// ParseSuite decodes a suite document. It checks YAML syntax, the shape of the
// document, field names, and value types. It does not check semantic rules such
// as identifier format or ranges; those belong to ValidateSuite. ParseSuite
// never executes anything.
func ParseSuite(content []byte) (Suite, []findings.Finding) {
	if !utf8.Valid(content) {
		return Suite{}, []findings.Finding{suiteFinding(RuleNotUTF8, findings.SeverityError, 0, "",
			"suite.yaml is not valid UTF-8", "Re-save the file as UTF-8 text.")}
	}

	var root yaml.Node
	if err := yaml.Unmarshal(content, &root); err != nil {
		return Suite{}, []findings.Finding{suiteFinding(RuleYAMLSyntax, findings.SeverityError,
			yamlErrorLine(err), "", "suite.yaml is not valid YAML: "+err.Error(),
			"Fix the YAML syntax.")}
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return Suite{}, []findings.Finding{suiteFinding(RuleNotMapping, findings.SeverityError, 0, "",
			"suite.yaml must contain a YAML mapping",
			"Start the file with keys such as schema_version, id and tasks.")}
	}

	p := &parser{}
	suite := p.suite(root.Content[0])
	return suite, p.issues
}

type parser struct {
	issues []findings.Finding
}

func (p *parser) report(ruleID string, line int, field, message, remediation string) {
	p.issues = append(p.issues, suiteFinding(ruleID, findings.SeverityError, line, field, message, remediation))
}

func (p *parser) suite(node *yaml.Node) Suite {
	fields := p.mappingFields(node, "", suiteKeys)
	var s Suite
	if v, ok := fields["schema_version"]; ok {
		if n, ok := p.intValue(v, "schema_version"); ok {
			s.SchemaVersion = n
		}
	}
	s.ID = p.optionalString(fields, "", "id")
	s.Name = p.optionalString(fields, "", "name")
	s.Description = p.optionalString(fields, "", "description")
	s.Version = p.optionalString(fields, "", "version")
	if v, ok := fields["metadata"]; ok {
		s.Metadata = p.metadata(v, "metadata")
	}
	if v, ok := fields["tasks"]; ok {
		s.Tasks = p.tasks(v)
	}
	return s
}

func (p *parser) tasks(node *yaml.Node) []Task {
	if node.Kind != yaml.SequenceNode {
		p.report(RuleWrongType, node.Line, "tasks", "tasks must be a list of task mappings",
			"Write each task as an item in a YAML list.")
		return nil
	}
	tasks := make([]Task, 0, len(node.Content))
	for i, item := range node.Content {
		field := fmt.Sprintf("tasks[%d]", i)
		if item.Kind != yaml.MappingNode {
			p.report(RuleWrongType, item.Line, field, "each task must be a mapping",
				"Write the task as key: value pairs.")
			continue
		}
		tasks = append(tasks, p.task(item, field))
	}
	return tasks
}

func (p *parser) task(node *yaml.Node, field string) Task {
	fields := p.mappingFields(node, field, taskKeys)
	var t Task
	t.ID = p.optionalString(fields, field, "id")
	t.Name = p.optionalString(fields, field, "name")
	t.Description = p.optionalString(fields, field, "description")
	t.Category = Category(p.optionalString(fields, field, "category"))
	t.Difficulty = Difficulty(p.optionalString(fields, field, "difficulty"))
	if v, ok := fields["input"]; ok {
		t.Input = p.input(v, joinField(field, "input"))
	}
	if v, ok := fields["workspace"]; ok {
		ws := p.workspace(v, joinField(field, "workspace"))
		t.Workspace = &ws
	}
	if v, ok := fields["agent"]; ok {
		a := p.agent(v, joinField(field, "agent"))
		t.Agent = &a
	}
	if v, ok := fields["expected"]; ok {
		t.Expected = p.expected(v, joinField(field, "expected"))
	}
	if v, ok := fields["evaluation"]; ok {
		t.Evaluation = p.evaluation(v, joinField(field, "evaluation"))
	}
	if v, ok := fields["timeout_seconds"]; ok {
		if n, ok := p.intValue(v, joinField(field, "timeout_seconds")); ok {
			if n == 0 {
				p.report(RuleOutOfRange, v.Line, joinField(field, "timeout_seconds"),
					"timeout_seconds must be at least 1 when set",
					"Set a positive number of seconds, or remove the field to use the default.")
			} else {
				t.TimeoutSeconds = n
			}
		}
	}
	if v, ok := fields["tags"]; ok {
		t.Tags = p.stringList(v, joinField(field, "tags"))
	}
	if v, ok := fields["metadata"]; ok {
		t.Metadata = p.metadata(v, joinField(field, "metadata"))
	}
	return t
}

func (p *parser) input(node *yaml.Node, field string) Input {
	fields := p.mappingFields(node, field, inputKeys)
	return Input{Instructions: p.optionalString(fields, field, "instructions")}
}

func (p *parser) workspace(node *yaml.Node, field string) Workspace {
	fields := p.mappingFields(node, field, workspaceKeys)
	return Workspace{Fixture: p.optionalString(fields, field, "fixture")}
}

func (p *parser) agent(node *yaml.Node, field string) AgentTask {
	fields := p.mappingFields(node, field, agentKeys)
	return AgentTask{Prompt: p.optionalString(fields, field, "prompt")}
}

func (p *parser) expected(node *yaml.Node, field string) Expected {
	fields := p.mappingFields(node, field, expectedKeys)
	var e Expected
	if v, ok := fields["outcomes"]; ok {
		e.Outcomes = p.stringList(v, joinField(field, "outcomes"))
	}
	return e
}

func (p *parser) evaluation(node *yaml.Node, field string) Evaluation {
	fields := p.mappingFields(node, field, evaluationKeys)
	var e Evaluation
	if v, ok := fields["checks"]; ok {
		e.Checks = p.checks(v, joinField(field, "checks"))
	}
	return e
}

func (p *parser) checks(node *yaml.Node, field string) []Check {
	if node.Kind != yaml.SequenceNode {
		p.report(RuleWrongType, node.Line, field, "checks must be a list of check mappings",
			"Write each check as an item in a YAML list.")
		return nil
	}
	checks := make([]Check, 0, len(node.Content))
	for i, item := range node.Content {
		itemField := fmt.Sprintf("%s[%d]", field, i)
		if item.Kind != yaml.MappingNode {
			p.report(RuleWrongType, item.Line, itemField, "each check must be a mapping",
				"Write the check as key: value pairs with a type field.")
			continue
		}
		checks = append(checks, p.check(item, itemField))
	}
	return checks
}

// check parses one evaluation check. The allowed keys depend on the check's
// type, so the type is read first. Unknown types accept every known key here;
// ValidateSuite reports the unknown type itself.
func (p *parser) check(node *yaml.Node, field string) Check {
	typ := CheckType(scalarField(node, "type"))
	fields := p.mappingFields(node, field, checkKeys(typ))

	var c Check
	c.Type = typ
	c.Name = p.optionalString(fields, field, "name")
	if v, ok := fields["weight"]; ok {
		if n, ok := p.intValue(v, joinField(field, "weight")); ok {
			c.Weight = n
		}
	}
	if v, ok := fields["argv"]; ok {
		c.Argv = p.stringList(v, joinField(field, "argv"))
	}
	if v, ok := fields["expect_exit_code"]; ok {
		if n, ok := p.intValue(v, joinField(field, "expect_exit_code")); ok {
			c.ExpectExitCode = n
		}
	}
	c.ExpectStdoutContains = p.optionalString(fields, field, "expect_stdout_contains")
	c.Path = p.optionalString(fields, field, "path")
	c.Text = p.optionalString(fields, field, "text")
	c.Pointer = p.optionalString(fields, field, "pointer")
	c.Value = p.optionalString(fields, field, "value")
	return c
}

func (p *parser) metadata(node *yaml.Node, field string) map[string]string {
	if node.Kind != yaml.MappingNode {
		p.report(RuleWrongType, node.Line, field, "metadata must be a mapping of string keys to string values",
			"Write metadata as key: value pairs with quoted string values.")
		return nil
	}
	out := make(map[string]string)
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode || keyNode.Tag != "!!str" {
			p.report(RuleWrongType, keyNode.Line, field, "metadata keys must be strings",
				"Quote metadata keys.")
			continue
		}
		key := keyNode.Value
		if _, dup := out[key]; dup {
			p.report(RuleDuplicateKey, keyNode.Line, joinField(field, key),
				"duplicate metadata key "+strconv.Quote(key), "Remove the duplicate key.")
			continue
		}
		if value, ok := p.stringValueOK(valueNode, joinField(field, key)); ok {
			out[key] = value
		}
	}
	return out
}

// mappingFields returns the value nodes of a mapping. Keys outside allowed and
// repeated keys are reported. A non-mapping node is reported and yields no fields.
func (p *parser) mappingFields(node *yaml.Node, field string, allowed []string) fieldMap {
	fields := make(fieldMap)
	if node.Kind != yaml.MappingNode {
		p.report(RuleWrongType, node.Line, field, "expected a mapping of key: value pairs",
			"Write this section as key: value pairs indented under its name.")
		return fields
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		if keyNode.Kind != yaml.ScalarNode {
			p.report(RuleWrongType, keyNode.Line, field, "keys must be plain strings", "Use simple string keys.")
			continue
		}
		key := keyNode.Value
		location := joinField(field, key)
		if !containsString(allowed, key) {
			p.report(RuleUnknownField, keyNode.Line, location,
				fmt.Sprintf("unknown field %q", key),
				"Remove the field or correct its spelling. Unknown fields are errors so that typos cannot silently change what is measured.")
			continue
		}
		if _, dup := fields[key]; dup {
			p.report(RuleDuplicateKey, keyNode.Line, location, "duplicate key "+strconv.Quote(key),
				"Remove the duplicate key.")
			continue
		}
		fields[key] = valueNode
	}
	return fields
}

// optionalString returns the string at key, or "" when the key is absent or invalid.
func (p *parser) optionalString(fields fieldMap, base, key string) string {
	node, ok := fields[key]
	if !ok {
		return ""
	}
	value, _ := p.stringValueOK(node, joinField(base, key))
	return value
}

func (p *parser) stringValueOK(node *yaml.Node, field string) (string, bool) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		p.report(RuleWrongType, node.Line, field, "must be a string", "Quote the value if YAML reads it as another type.")
		return "", false
	}
	return node.Value, true
}

func (p *parser) intValue(node *yaml.Node, field string) (int, bool) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		p.report(RuleWrongType, node.Line, field, "must be a whole number", "Write the value as a plain integer.")
		return 0, false
	}
	n, err := strconv.Atoi(node.Value)
	if err != nil {
		p.report(RuleWrongType, node.Line, field, "must be a whole number that fits in an int", "Write the value as a plain decimal integer.")
		return 0, false
	}
	return n, true
}

func (p *parser) stringList(node *yaml.Node, field string) []string {
	if node.Kind != yaml.SequenceNode {
		p.report(RuleWrongType, node.Line, field, "must be a list of strings", "Write the value as a YAML list.")
		return nil
	}
	out := make([]string, 0, len(node.Content))
	for i, item := range node.Content {
		if value, ok := p.stringValueOK(item, fmt.Sprintf("%s[%d]", field, i)); ok {
			out = append(out, value)
		}
	}
	return out
}

// checkKeys returns the field names allowed for a check of the given type.
func checkKeys(typ CheckType) []string {
	switch typ {
	case CheckCommand:
		return append(append([]string{}, commonCheckKey...), "argv", "expect_exit_code", "expect_stdout_contains")
	case CheckFileExists:
		return append(append([]string{}, commonCheckKey...), "path")
	case CheckFileContains:
		return append(append([]string{}, commonCheckKey...), "path", "text")
	case CheckJSONEquals:
		return append(append([]string{}, commonCheckKey...), "path", "pointer", "value")
	default:
		return allCheckKeys
	}
}

// scalarField returns the scalar value of key in a mapping, or "" if absent.
func scalarField(node *yaml.Node, key string) string {
	for i := 0; i+1 < len(node.Content); i += 2 {
		k, v := node.Content[i], node.Content[i+1]
		if k.Kind == yaml.ScalarNode && k.Value == key && v.Kind == yaml.ScalarNode {
			return v.Value
		}
	}
	return ""
}

func yamlErrorLine(err error) int {
	if m := yamlLinePattern.FindStringSubmatch(err.Error()); m != nil {
		if n, convErr := strconv.Atoi(m[1]); convErr == nil {
			return n
		}
	}
	return 0
}

func joinField(base, key string) string {
	if base == "" {
		return key
	}
	return base + "." + key
}

func containsString(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}
