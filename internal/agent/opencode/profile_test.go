package opencode

import (
	"encoding/json"
	"strings"
	"testing"
)

// lastRuleEffect is a deliberately simplified helper for narrow test cases; it
// does not reproduce OpenCode's matcher. The opt-in installed-CLI probe checks
// only that v2.6.7 loads and exposes the generated permission list. Neither
// check exercises runtime tool authorization.
func lastRuleEffect(rules []profileRule, action, resource string) string {
	effect := ""
	for _, rule := range rules {
		if rule.Action != "*" && rule.Action != action {
			continue
		}
		if !resourceMatches(rule.Resource, resource) {
			continue
		}
		effect = rule.Effect
	}
	return effect
}

func resourceMatches(pattern, resource string) bool {
	if pattern == "*" || pattern == resource {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(resource, strings.TrimSuffix(pattern, "*"))
	}
	return false
}

func decodeProfile(t *testing.T, data []byte) profileConfig {
	t.Helper()
	var cfg profileConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("profile is not valid JSON: %v\n%s", err, data)
	}
	return cfg
}

func TestBuildProfileDeniesByDefaultAndAllowsOnlyWorkspaceTools(t *testing.T) {
	data, err := buildProfile("apex-benchmark", nil)
	if err != nil {
		t.Fatalf("buildProfile: %v", err)
	}
	cfg := decodeProfile(t, data)
	if cfg.Schema == "" {
		t.Fatal("profile missing $schema")
	}
	if len(cfg.Skills) != 1 || cfg.Skills[0] != ".opencode/skills" {
		t.Fatalf("profile skills paths = %v", cfg.Skills)
	}
	if cfg.Snapshots || cfg.Formatter {
		t.Fatalf("snapshots/formatter should be disabled: %+v", cfg)
	}
	if len(cfg.Permissions) == 0 || cfg.Permissions[0].Action != "*" || cfg.Permissions[0].Resource != "*" || cfg.Permissions[0].Effect != "deny" {
		t.Fatalf("first rule must deny everything: %+v", cfg.Permissions)
	}
	agent, ok := cfg.Agents["apex-benchmark"]
	if !ok || agent.Mode != "primary" {
		t.Fatalf("profile agent = %+v", cfg.Agents)
	}
	if len(agent.Permissions) != len(cfg.Permissions) {
		t.Fatalf("agent permissions differ from top-level permissions")
	}

	rules := cfg.Permissions
	allowed := []struct{ action, resource string }{
		{"read", "src/main.py"},
		{"edit", "src/main.py"},
	}
	for _, tc := range allowed {
		if got := lastRuleEffect(rules, tc.action, tc.resource); got != "allow" {
			t.Errorf("effect(%s, %s) = %q, want allow", tc.action, tc.resource, got)
		}
	}
	denied := []struct{ action, resource string }{
		{"shell", "ls"},
		{"bash", "ls"},
		{"external_directory", "/tmp"},
		{"subagent", "other-agent"},
		{"task", "other-agent"},
		{"webfetch", "https://example.com"},
		{"websearch", "query"},
		{"glob", "src/**/*.go"},
		{"grep", ".*"},
		{"skill", "ambient-skill"},
		{"execute", "anything"},
		{"mcp_custom", "anything"},
		{"read", ".."},
		{"read", "../secret.txt"},
		{"read", "/etc/passwd"},
		{"read", ".git/config"},
		{"read", ".hg/store"},
		{"glob", "**/*"},
		{"grep", "secret.*"},
		{"edit", "../outside"},
		{"edit", ".opencode/skills/ambient/SKILL.md"},
		{"read", ".opencode/skills/ambient/SKILL.md"},
		{"read", ".opencode/skill/legacy/SKILL.md"},
		{"edit", ".opencode/skill/legacy/SKILL.md"},
	}
	for _, tc := range denied {
		if got := lastRuleEffect(rules, tc.action, tc.resource); got != "deny" {
			t.Errorf("effect(%s, %s) = %q, want deny", tc.action, tc.resource, got)
		}
	}
}

func TestBuildProfileAllowsOnlySuppliedSkill(t *testing.T) {
	data, err := buildProfile("custom-agent", []string{"allowed-skill", "second-skill"})
	if err != nil {
		t.Fatalf("buildProfile: %v", err)
	}
	cfg := decodeProfile(t, data)
	rules := cfg.Permissions
	if got := lastRuleEffect(rules, "skill", "allowed-skill"); got != "allow" {
		t.Errorf("allowed skill effect = %q", got)
	}
	if got := lastRuleEffect(rules, "skill", "second-skill"); got != "allow" {
		t.Errorf("second skill effect = %q", got)
	}
	if got := lastRuleEffect(rules, "skill", "ambient-skill"); got != "deny" {
		t.Errorf("ambient skill effect = %q", got)
	}
	if got := lastRuleEffect(rules, "read", ".opencode/skills/allowed-skill/SKILL.md"); got != "allow" {
		t.Errorf("allowed skill read effect = %q", got)
	}
	if got := lastRuleEffect(rules, "read", ".opencode/skills/allowed-skill/references/guide.md"); got != "allow" {
		t.Errorf("allowed skill reference read effect = %q", got)
	}
	if got := lastRuleEffect(rules, "read", ".opencode/skills/ambient-skill/SKILL.md"); got != "deny" {
		t.Errorf("ambient skill read effect = %q", got)
	}
	if _, ok := cfg.Agents["custom-agent"]; !ok {
		t.Fatalf("custom agent profile missing: %+v", cfg.Agents)
	}
}

func TestBuildProfileRejectsInvalidAgentName(t *testing.T) {
	for _, name := range []string{"", "bad agent", "../agent", "-leading", "a/b", strings.Repeat("a", 65)} {
		if _, err := buildProfile(name, nil); err == nil {
			t.Errorf("buildProfile(%q) succeeded, want error", name)
		}
	}
}
