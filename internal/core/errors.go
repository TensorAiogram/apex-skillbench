// Package core contains types shared across APEX-SkillBench subsystems.
package core

import (
	"errors"
	"fmt"
)

// Process exit codes returned by the apex command.
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// Code classifies an Error for user-facing messages and exit status.
type Code string

// Error codes used across the application.
const (
	CodeUsage    Code = "usage"
	CodeIO       Code = "io"
	CodeConfig   Code = "config"
	CodeExists   Code = "already_exists"
	CodeInternal Code = "internal"
)

// Error is the structured error type returned by APEX-SkillBench components.
type Error struct {
	Code    Code
	Message string
	Err     error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

// Unwrap returns the underlying cause, if any.
func (e *Error) Unwrap() error {
	return e.Err
}

// ExitCode maps an error returned by a command to a process exit status.
// Usage errors map to ExitUsage; every other non-nil error maps to ExitFailure.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var coreErr *Error
	if errors.As(err, &coreErr) && coreErr.Code == CodeUsage {
		return ExitUsage
	}
	return ExitFailure
}
