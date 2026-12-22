package opencode

import (
	"encoding/json"
	"fmt"
)

type profileRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

type profileAgent struct {
	Description string        `json:"description"`
	Mode        string        `json:"mode"`
	Permissions []profileRule `json:"permissions"`
}

type profileConfig struct {
	Schema      string                  `json:"$schema"`
	Skills      []string                `json:"skills"`
	Snapshots   bool                    `json:"snapshots"`
	Formatter   bool                    `json:"formatter"`
	Permissions []profileRule           `json:"permissions"`
	Agents      map[string]profileAgent `json:"agents"`
}

// permissionRules is intentionally conservative. OpenCode V2's grep resource
// is the requested regex, not its path, and glob's permission resource does
// not prove containment of every returned path. Both discovery tools therefore
// remain denied. Read/edit are the only allowed filesystem actions (OpenCode
// maps write/patch tools to `edit`); path rules and external_directory denial are
// defense in depth, not an OS-level boundary.
func permissionRules(allowedSkills []string) []profileRule {
	rules := []profileRule{
		{Action: "*", Resource: "*", Effect: "deny"},
		{Action: "read", Resource: "*", Effect: "allow"},
		{Action: "edit", Resource: "*", Effect: "allow"},

		// These actions cannot be safely constrained to the submission using
		// their V2 permission resource semantics.
		{Action: "glob", Resource: "*", Effect: "deny"},
		{Action: "grep", Resource: "*", Effect: "deny"},

		// Reject absolute paths, traversal (including embedded ../), Windows
		// drive paths, and OpenCode metadata. The external_directory action
		// below remains the primary path-boundary check in the CLI.
		{Action: "read", Resource: "..", Effect: "deny"},
		{Action: "read", Resource: "../*", Effect: "deny"},
		{Action: "read", Resource: "/*", Effect: "deny"},
		{Action: "read", Resource: "?:/*", Effect: "deny"},
		{Action: "read", Resource: "~/*", Effect: "deny"},
		{Action: "read", Resource: "*..*", Effect: "deny"},
		{Action: "read", Resource: ".git", Effect: "deny"},
		{Action: "read", Resource: ".git/*", Effect: "deny"},
		{Action: "read", Resource: ".hg", Effect: "deny"},
		{Action: "read", Resource: ".hg/*", Effect: "deny"},
		{Action: "edit", Resource: "..", Effect: "deny"},
		{Action: "edit", Resource: "../*", Effect: "deny"},
		{Action: "edit", Resource: "/*", Effect: "deny"},
		{Action: "edit", Resource: "?:/*", Effect: "deny"},
		{Action: "edit", Resource: "~/*", Effect: "deny"},
		{Action: "edit", Resource: "*..*", Effect: "deny"},
		{Action: "edit", Resource: ".git", Effect: "deny"},
		{Action: "edit", Resource: ".git/*", Effect: "deny"},
		{Action: "edit", Resource: ".hg", Effect: "deny"},
		{Action: "edit", Resource: ".hg/*", Effect: "deny"},

		{Action: "read", Resource: ".opencode/skill", Effect: "deny"},
		{Action: "read", Resource: ".opencode/skill/*", Effect: "deny"},
		{Action: "edit", Resource: ".opencode/skill", Effect: "deny"},
		{Action: "edit", Resource: ".opencode/skill/*", Effect: "deny"},
		{Action: "read", Resource: ".opencode/skills", Effect: "deny"},
		{Action: "read", Resource: ".opencode/skills/*", Effect: "deny"},
		{Action: "edit", Resource: ".opencode/skills", Effect: "deny"},
		{Action: "edit", Resource: ".opencode/skills/*", Effect: "deny"},

		{Action: "shell", Resource: "*", Effect: "deny"},
		{Action: "bash", Resource: "*", Effect: "deny"},
		{Action: "external_directory", Resource: "*", Effect: "deny"},
		{Action: "subagent", Resource: "*", Effect: "deny"},
		{Action: "task", Resource: "*", Effect: "deny"},
		{Action: "webfetch", Resource: "*", Effect: "deny"},
		{Action: "websearch", Resource: "*", Effect: "deny"},
		{Action: "question", Resource: "*", Effect: "deny"},
		{Action: "generate_image", Resource: "*", Effect: "deny"},
		{Action: "execute", Resource: "*", Effect: "deny"},
		{Action: "skill", Resource: "*", Effect: "deny"},
	}
	for _, id := range allowedSkills {
		rules = append(rules,
			profileRule{Action: "read", Resource: ".opencode/skills/" + id, Effect: "allow"},
			profileRule{Action: "read", Resource: ".opencode/skills/" + id + "/*", Effect: "allow"},
			profileRule{Action: "skill", Resource: id, Effect: "allow"},
		)
	}
	return rules
}

func buildProfile(agentName string, allowedSkills []string) ([]byte, error) {
	if !validProfileName(agentName) {
		return nil, fmt.Errorf("invalid agent profile name")
	}
	rules := permissionRules(allowedSkills)
	cfg := profileConfig{
		Schema:      "https://opencode.ai/config.json",
		Skills:      []string{".opencode/skills"},
		Snapshots:   false,
		Formatter:   false,
		Permissions: rules,
		Agents: map[string]profileAgent{
			agentName: {
				Description: "APEX-SkillBench isolated benchmark agent",
				Mode:        "primary",
				Permissions: rules,
			},
		},
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
