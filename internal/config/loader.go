package config

import (
	"errors"
	"io"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

// Load reads the configuration at path. Missing keys take their default values,
// unknown keys are rejected so typos are not silently ignored, and the result is
// validated before it is returned.
func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, &core.Error{
			Code:    core.CodeConfig,
			Message: "cannot open configuration " + path,
			Err:     err,
		}
	}
	defer func() { _ = f.Close() }()

	cfg := Default()
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, &core.Error{
			Code:    core.CodeConfig,
			Message: "cannot parse configuration " + path,
			Err:     err,
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
