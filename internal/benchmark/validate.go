package benchmark

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/findings"
)

var identifierPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// categoryNames lists the supported categories for remediation messages.
const categoryNames = "bug_fix, test_implementation, code_generation, code_quality, tool_use, reasoning"

// ValidateSuite checks the semantic rules of a parsed suite: required fields,
// identifier format, uniqueness, ranges, counts, sizes, and path safety. It
// performs no file system access and executes nothing.
func ValidateSuite(s Suite) []findings.Finding {
	v := &validator{}
	v.suite(s)
	return v.issues
}

// ValidateCheck checks the semantic rules of one evaluation check using the
// same rules as ValidateSuite. Runtime code uses it to validate task snapshots
// loaded from run storage without duplicating check validation.
func ValidateCheck(c Check) []findings.Finding {
	v := &validator{}
	v.check(c, "check")
	return v.issues
}

type validator struct {
	issues []findings.Finding
}

func (v *validator) error(ruleID, field, message, remediation string) {
	v.issues = append(v.issues, suiteFinding(ruleID, findings.SeverityError, 0, field, message, remediation))
}

func (v *validator) warn(ruleID, field, message, remediation string) {
	v.issues = append(v.issues, suiteFinding(ruleID, findings.SeverityWarning, 0, field, message, remediation))
}

func (v *validator) suite(s Suite) {
	switch {
	case s.SchemaVersion == 0:
		v.error(RuleSchemaMissing, "schema_version", "schema_version is required",
			fmt.Sprintf("Add schema_version: %d at the top of suite.yaml.", SchemaVersion))
	case s.SchemaVersion != SchemaVersion:
		v.error(RuleSchemaUnsupported, "schema_version",
			fmt.Sprintf("unsupported schema_version %d; this build supports only %d", s.SchemaVersion, SchemaVersion),
			"Use schema_version 1, or upgrade APEX-SkillBench to a version that supports this schema.")
	}

	v.identifier("id", s.ID, "suite id")
	v.requiredText("name", s.Name, "suite name", MaxNameLength)
	v.optionalText("description", s.Description, MaxDescriptionLength)
	if s.Version != "" && !versionPattern.MatchString(s.Version) {
		v.error(RuleVersionFormat, "version",
			fmt.Sprintf("version %q must have the form MAJOR.MINOR.PATCH", s.Version),
			"Use a version such as 1.0.0.")
	}
	v.metadata("metadata", s.Metadata)

	switch {
	case len(s.Tasks) == 0:
		v.error(RuleRequiredMissing, "tasks", "tasks must contain at least one task",
			"Add at least one task to the suite.")
	case len(s.Tasks) > MaxTasks:
		v.error(RuleTooMany, "tasks",
			fmt.Sprintf("suite has %d tasks; the maximum is %d", len(s.Tasks), MaxTasks),
			"Split the suite into smaller suites.")
	}

	firstIndex := make(map[string]int)
	for i, t := range s.Tasks {
		field := fmt.Sprintf("tasks[%d]", i)
		if t.ID != "" {
			if first, dup := firstIndex[t.ID]; dup {
				v.error(RuleDuplicateTaskID, joinField(field, "id"),
					fmt.Sprintf("task id %q is already used by tasks[%d]", t.ID, first),
					"Give each task a unique id.")
			} else {
				firstIndex[t.ID] = i
			}
		}
		v.task(t, field)
	}
}

func (v *validator) task(t Task, field string) {
	v.identifier(joinField(field, "id"), t.ID, "task id")
	v.requiredText(joinField(field, "name"), t.Name, "task name", MaxNameLength)
	v.optionalText(joinField(field, "description"), t.Description, MaxDescriptionLength)
	v.category(joinField(field, "category"), t.Category)
	v.difficulty(joinField(field, "difficulty"), t.Difficulty)
	v.instructions(joinField(field, "input.instructions"), t.Input.Instructions)
	if t.Workspace != nil {
		v.fixture(joinField(field, "workspace.fixture"), t.Workspace.Fixture)
	}
	if t.Agent != nil {
		v.agentPrompt(joinField(field, "agent.prompt"), t.Agent.Prompt)
	}
	v.outcomes(joinField(field, "expected.outcomes"), t.Expected.Outcomes)
	v.checks(joinField(field, "evaluation.checks"), t.Evaluation.Checks)
	v.timeout(joinField(field, "timeout_seconds"), t.TimeoutSeconds)
	v.tags(joinField(field, "tags"), t.Tags)
	v.metadata(joinField(field, "metadata"), t.Metadata)
}

// identifier requires a non-empty identifier in the standard format.
func (v *validator) identifier(field, value, what string) {
	if value == "" {
		v.error(RuleRequiredMissing, field, what+" is required",
			"Use a lowercase identifier such as python-bug-fix.")
		return
	}
	v.identifierFormat(field, value, what)
}

// identifierFormat checks length and format of a non-empty identifier.
func (v *validator) identifierFormat(field, value, what string) {
	switch {
	case len(value) > MaxIDLength:
		v.error(RuleIdentifierLength, field,
			fmt.Sprintf("%s is %d characters; the maximum is %d", what, len(value), MaxIDLength),
			"Shorten the identifier.")
	case !identifierPattern.MatchString(value):
		v.error(RuleInvalidIdentifier, field,
			fmt.Sprintf("%s %q must use lowercase ASCII letters, digits and single hyphens", what, value),
			"Rename it, for example to python-bug-fix.")
	}
}

func (v *validator) requiredText(field, value, what string, max int) {
	if strings.TrimSpace(value) == "" {
		v.error(RuleRequiredMissing, field, what+" is required", "Add a non-empty "+what+".")
		return
	}
	if len(value) > max {
		v.error(RuleTooLong, field, fmt.Sprintf("%s is %d bytes; the maximum is %d", what, len(value), max),
			"Shorten the text.")
	}
}

func (v *validator) optionalText(field, value string, max int) {
	if len(value) > max {
		v.error(RuleTooLong, field, fmt.Sprintf("text is %d bytes; the maximum is %d", len(value), max),
			"Shorten the text.")
	}
}

func (v *validator) category(field string, c Category) {
	if c == "" {
		v.error(RuleRequiredMissing, field, "category is required",
			"Use one of: "+categoryNames+".")
		return
	}
	if !isKnownCategory(c) {
		v.error(RuleInvalidCategory, field, fmt.Sprintf("unknown category %q", c),
			"Use one of: "+categoryNames+".")
	}
}

func (v *validator) difficulty(field string, d Difficulty) {
	switch d {
	case "", DifficultyEasy, DifficultyMedium, DifficultyHard:
		return
	default:
		v.error(RuleInvalidDifficulty, field, fmt.Sprintf("unknown difficulty %q", d),
			"Use one of: easy, medium, hard, or omit the field.")
	}
}

func (v *validator) instructions(field, text string) {
	if strings.TrimSpace(text) == "" {
		v.error(RuleRequiredMissing, field, "task input instructions are required",
			"Describe what the agent must do.")
		return
	}
	if len(text) > MaxInstructionBytes {
		v.error(RuleTooLong, field,
			fmt.Sprintf("instructions are %d bytes; the maximum is %d", len(text), MaxInstructionBytes),
			"Move reference material into the fixture directory.")
	}
}

func (v *validator) fixture(field, fixture string) {
	if fixture == "" {
		v.error(RuleRequiredMissing, field, "workspace fixture path is required",
			"Name a fixture directory inside the suite, or remove the workspace block.")
		return
	}
	v.issues = append(v.issues, checkRelativePath(field, fixture)...)
}

func (v *validator) agentPrompt(field, prompt string) {
	if strings.TrimSpace(prompt) == "" {
		v.error(RuleRequiredMissing, field, "agent.prompt is required when the agent block is present",
			"Provide the exact, reproducible prompt for the agent adapter. Do not rely on description or input.instructions.")
		return
	}
	if len(prompt) > MaxAgentPromptBytes {
		v.error(RuleTooLong, field,
			fmt.Sprintf("agent prompt is %d bytes; the maximum is %d", len(prompt), MaxAgentPromptBytes),
			"Keep the reproducible prompt concise and move reference material into the fixture or a Skill.")
	}
}

func (v *validator) outcomes(field string, outcomes []string) {
	switch {
	case len(outcomes) == 0:
		v.error(RuleRequiredMissing, field, "at least one expected outcome is required",
			"Describe what a correct result looks like.")
		return
	case len(outcomes) > MaxOutcomes:
		v.error(RuleTooMany, field,
			fmt.Sprintf("task has %d expected outcomes; the maximum is %d", len(outcomes), MaxOutcomes),
			"Keep the list to the outcomes that matter.")
	}
	for i, outcome := range outcomes {
		itemField := fmt.Sprintf("%s[%d]", field, i)
		if strings.TrimSpace(outcome) == "" {
			v.error(RuleRequiredMissing, itemField, "expected outcome must not be empty",
				"Remove the empty item or describe the outcome.")
		} else if len(outcome) > MaxOutcomeBytes {
			v.error(RuleTooLong, itemField,
				fmt.Sprintf("expected outcome is %d bytes; the maximum is %d", len(outcome), MaxOutcomeBytes),
				"Shorten the outcome.")
		}
	}
}

func (v *validator) checks(field string, checks []Check) {
	switch {
	case len(checks) == 0:
		v.error(RuleRequiredMissing, field, "at least one evaluation check is required",
			"Add a deterministic check, such as a command check that runs the tests.")
		return
	case len(checks) > MaxChecks:
		v.error(RuleTooMany, field,
			fmt.Sprintf("task has %d evaluation checks; the maximum is %d", len(checks), MaxChecks),
			"Keep the evaluation focused.")
	}
	for i, c := range checks {
		v.check(c, fmt.Sprintf("%s[%d]", field, i))
	}
}

func (v *validator) check(c Check, field string) {
	v.optionalText(joinField(field, "name"), c.Name, MaxNameLength)
	if c.Weight < 0 {
		v.error(RuleOutOfRange, joinField(field, "weight"), "weight must not be negative", "Use a weight from 0 to 1000000, or omit it.")
	} else if c.Weight > MaxCheckWeight {
		v.error(RuleOutOfRange, joinField(field, "weight"), fmt.Sprintf("weight %d exceeds %d", c.Weight, MaxCheckWeight), "Use a smaller integer weight.")
	}
	switch c.Type {
	case CheckCommand:
		v.commandCheck(c, field)
	case CheckFileExists:
		v.pathField(joinField(field, "path"), c.Path)
	case CheckFileContains:
		v.pathField(joinField(field, "path"), c.Path)
		v.requiredCheckText(joinField(field, "text"), c.Text)
	case CheckJSONEquals:
		v.pathField(joinField(field, "path"), c.Path)
		v.pointer(joinField(field, "pointer"), c.Pointer)
		v.requiredCheckText(joinField(field, "value"), c.Value)
	case "":
		v.error(RuleRequiredMissing, joinField(field, "type"), "check type is required",
			"Set type to one of: command, file_exists, file_contains, json_equals.")
	default:
		v.error(RuleUnknownCheckType, joinField(field, "type"),
			fmt.Sprintf("unknown check type %q", c.Type),
			"Use one of: command, file_exists, file_contains, json_equals.")
	}
}

func (v *validator) commandCheck(c Check, field string) {
	argvField := joinField(field, "argv")
	switch {
	case len(c.Argv) == 0:
		v.error(RuleRequiredMissing, argvField, "command checks require argv",
			"List the program and its arguments, for example [\"python3\", \"-m\", \"pytest\"].")
	case len(c.Argv) > MaxArgv:
		v.error(RuleTooMany, argvField,
			fmt.Sprintf("argv has %d items; the maximum is %d", len(c.Argv), MaxArgv),
			"Move complex setup into a fixture script.")
	default:
		for i, arg := range c.Argv {
			itemField := fmt.Sprintf("%s[%d]", argvField, i)
			switch {
			case i == 0 && arg == "":
				v.error(RuleInvalidArgument, itemField, "the program name must not be empty",
					"Name the program to run.")
			case hasControl(arg):
				v.error(RuleInvalidArgument, itemField, "argument contains a control character",
					"Remove control characters from the argument.")
			case len(arg) > MaxArgBytes:
				v.error(RuleTooLong, itemField,
					fmt.Sprintf("argument is %d bytes; the maximum is %d", len(arg), MaxArgBytes),
					"Shorten the argument.")
			}
		}
		if isShell(c.Argv[0]) {
			v.warn(RuleShellCommand, argvField,
				fmt.Sprintf("argv[0] %q is a shell; shells interpret their arguments and make results harder to reproduce", c.Argv[0]),
				"Invoke the program directly, for example [\"python3\", \"-m\", \"pytest\"].")
		}
	}

	if c.ExpectExitCode < 0 || c.ExpectExitCode > MaxExitCode {
		v.error(RuleOutOfRange, joinField(field, "expect_exit_code"),
			fmt.Sprintf("expect_exit_code %d must be between 0 and %d", c.ExpectExitCode, MaxExitCode),
			"Use the exit status the program returns on success, usually 0.")
	}
	if len(c.ExpectStdoutContains) > MaxTextBytes {
		v.error(RuleTooLong, joinField(field, "expect_stdout_contains"),
			fmt.Sprintf("text is %d bytes; the maximum is %d", len(c.ExpectStdoutContains), MaxTextBytes),
			"Shorten the expected text.")
	}
}

func (v *validator) pathField(field, p string) {
	v.issues = append(v.issues, checkRelativePath(field, p)...)
}

func (v *validator) requiredCheckText(field, text string) {
	if text == "" {
		v.error(RuleRequiredMissing, field, "this check requires a non-empty value",
			"Provide the expected text or value.")
		return
	}
	if len(text) > MaxTextBytes {
		v.error(RuleTooLong, field, fmt.Sprintf("value is %d bytes; the maximum is %d", len(text), MaxTextBytes),
			"Shorten the value.")
	}
}

func (v *validator) pointer(field, p string) {
	if p == "" {
		v.error(RuleRequiredMissing, field, "json_equals checks require a pointer",
			"Use an RFC 6901 JSON Pointer such as /status.")
		return
	}
	if !validPointer(p) {
		v.error(RuleInvalidPointer, field, fmt.Sprintf("pointer %q is not a valid JSON Pointer", p),
			"Start with '/' and escape '~' as '~0' and '/' as '~1'.")
	}
}

func (v *validator) timeout(field string, seconds int) {
	if seconds == 0 {
		return
	}
	if seconds < 0 || seconds > MaxTimeoutSeconds {
		v.error(RuleOutOfRange, field,
			fmt.Sprintf("timeout_seconds %d must be between 1 and %d", seconds, MaxTimeoutSeconds),
			"Choose a realistic timeout, or omit the field to use the default.")
	}
}

func (v *validator) tags(field string, tags []string) {
	if len(tags) > MaxTags {
		v.error(RuleTooMany, field, fmt.Sprintf("task has %d tags; the maximum is %d", len(tags), MaxTags),
			"Keep only the tags that matter.")
	}
	seen := make(map[string]bool)
	for i, tag := range tags {
		itemField := fmt.Sprintf("%s[%d]", field, i)
		if tag == "" {
			v.error(RuleInvalidIdentifier, itemField, "tag must not be empty", "Remove the empty tag.")
			continue
		}
		v.identifierFormat(itemField, tag, "tag")
		if seen[tag] {
			v.error(RuleDuplicateTag, itemField, fmt.Sprintf("tag %q is repeated", tag), "Remove the repeated tag.")
		}
		seen[tag] = true
	}
}

func (v *validator) metadata(field string, m map[string]string) {
	if len(m) > MaxMetadataEntries {
		v.error(RuleTooMany, field, fmt.Sprintf("metadata has %d entries; the maximum is %d", len(m), MaxMetadataEntries),
			"Keep metadata small.")
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		keyField := joinField(field, k)
		if k == "" || len(k) > MaxMetadataKeyBytes {
			v.error(RuleMetadataInvalid, field,
				fmt.Sprintf("metadata key %q must be 1 to %d bytes", k, MaxMetadataKeyBytes),
				"Use a shorter, non-empty key.")
		}
		if len(m[k]) > MaxMetadataValueBytes {
			v.error(RuleTooLong, keyField, fmt.Sprintf("metadata value is %d bytes; the maximum is %d", len(m[k]), MaxMetadataValueBytes),
				"Shorten the value.")
		}
	}
}

func isKnownCategory(c Category) bool {
	switch c {
	case CategoryBugFix, CategoryTestImplementation, CategoryCodeGeneration,
		CategoryCodeQuality, CategoryToolUse, CategoryReasoning:
		return true
	default:
		return false
	}
}

// validPointer reports whether p is a syntactically valid RFC 6901 JSON Pointer.
func validPointer(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] != '~' {
			continue
		}
		if i+1 >= len(p) || (p[i+1] != '0' && p[i+1] != '1') {
			return false
		}
		i++
	}
	return true
}
