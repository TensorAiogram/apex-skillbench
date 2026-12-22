package config

import (
	"errors"
	"io/fs"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
)

const fileHeader = "# APEX-SkillBench project configuration.\n# Created by 'apex init'.\n"

// WriteNew validates c and writes it to path. It never overwrites an existing
// file: the file is created with O_EXCL, so an existing configuration is left intact.
func (c Config) WriteNew(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}

	data, err := yaml.Marshal(c)
	if err != nil {
		return &core.Error{Code: core.CodeInternal, Message: "cannot encode configuration", Err: err}
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &core.Error{
				Code:    core.CodeExists,
				Message: "refusing to overwrite existing configuration " + path,
				Err:     err,
			}
		}
		return &core.Error{Code: core.CodeIO, Message: "cannot create configuration " + path, Err: err}
	}

	if _, err := f.Write(append([]byte(fileHeader), data...)); err != nil {
		_ = f.Close()
		return &core.Error{Code: core.CodeIO, Message: "cannot write configuration " + path, Err: err}
	}
	if err := f.Close(); err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot finish writing configuration " + path, Err: err}
	}
	return nil
}
