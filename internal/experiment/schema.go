package experiment

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const MaxExperimentYAMLBytes = 2 << 20

func ParseYAML(content []byte) (*Experiment, error) {
	if len(content) > MaxExperimentYAMLBytes {
		return nil, fmt.Errorf("experiment YAML exceeds %d bytes", MaxExperimentYAMLBytes)
	}
	if !utf8.Valid(content) {
		return nil, fmt.Errorf("experiment YAML is not valid UTF-8")
	}
	var root yaml.Node
	decoderRoot := yaml.NewDecoder(bytes.NewReader(content))
	decoderRoot.KnownFields(true)
	if err := decoderRoot.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("experiment YAML is empty")
		}
		return nil, fmt.Errorf("invalid experiment YAML: %w", err)
	}
	var trailing yaml.Node
	if err := decoderRoot.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("experiment YAML must contain exactly one document")
		}
		return nil, fmt.Errorf("cannot verify single experiment YAML document: %w", err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("experiment YAML must contain one mapping")
	}
	if err := rejectUnsupportedYAMLNodes(root.Content[0], 0); err != nil {
		return nil, err
	}
	if err := rejectDuplicateMappingKeys(root.Content[0]); err != nil {
		return nil, err
	}

	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	var e Experiment
	if err := decoder.Decode(&e); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("experiment YAML is empty")
		}
		return nil, fmt.Errorf("invalid experiment YAML: %w", err)
	}
	return &e, nil
}

var allowedYAMLTags = map[string]bool{
	"":             true,
	"!!str":        true,
	"!!int":        true,
	"!!float":      true,
	"!!bool":       true,
	"!!null":       true,
	"!!map":        true,
	"!!seq":        true,
	"!!timestamp":  true,
	"!!merge":      false,
	"!!binary":     false,
	"!!python/str": false,
}

func rejectUnsupportedYAMLNodes(node *yaml.Node, depth int) error {
	if depth > 64 {
		return fmt.Errorf("experiment YAML nesting exceeds 64 levels")
	}
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return fmt.Errorf("YAML aliases and anchors are not supported")
	}
	if node.Kind == yaml.ScalarNode && node.Tag == "!!merge" {
		return fmt.Errorf("YAML merge keys are not supported")
	}
	if node.Tag != "" {
		allowed, known := allowedYAMLTags[node.Tag]
		if !known || !allowed {
			return fmt.Errorf("unsupported YAML tag %q at line %d", node.Tag, node.Line)
		}
	}
	for _, child := range node.Content {
		if err := rejectUnsupportedYAMLNodes(child, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func rejectDuplicateMappingKeys(node *yaml.Node) error {
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if seen[key] {
				return fmt.Errorf("duplicate YAML key %q at line %d", key, node.Content[i].Line)
			}
			seen[key] = true
		}
	}
	for _, child := range node.Content {
		if err := rejectDuplicateMappingKeys(child); err != nil {
			return err
		}
	}
	return nil
}
