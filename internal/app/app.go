// Package app holds process-level metadata about the running APEX-SkillBench binary.
package app

import "runtime"

// Version is the APEX-SkillBench release version. It may be overridden at build
// time with -ldflags "-X github.com/apex-skillbench/apex-skillbench/internal/app.Version=...".
var Version = "0.1.0"

// Info describes the running binary and its host platform.
type Info struct {
	Version   string
	GoVersion string
	OS        string
	Arch      string
}

// Current returns the metadata for the running binary.
func Current() Info {
	return Info{
		Version:   Version,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}
