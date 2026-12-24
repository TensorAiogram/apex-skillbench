package strict

import (
	"errors"
	"fmt"
)

// Mode is the execution-mode surface selected by installation policy.
type Mode string

const (
	ModeStrict      Mode = "strict"
	ModeDevelopment Mode = "development"
)

// Surface names a direct execution or mutation path in the existing system.
// These are policy labels only; this package does not intercept real CLI calls.
type Surface string

const (
	SurfaceOrchestratorAgentRunIPC Surface = "orchestrator.ipc.benchmark.agent-run"
	SurfaceOrchestratorEvaluateIPC Surface = "orchestrator.ipc.benchmark.evaluate"
	SurfaceCLIAgentRunDirect       Surface = "cli.benchmark.agent-run.direct"
	SurfaceRunnerRunAgent          Surface = "runner.RunAgent"
	SurfaceRunnerEvaluate          Surface = "runner.Evaluate"
	SurfaceEvaluateAllowCommands   Surface = "cli.evaluate.allow-commands"
	SurfaceExecutionStoreMutate    Surface = "experiment.execution.store.mutate"
	SurfaceApexRunsLaunch          Surface = "apex.runs.launch"
)

// InstallationPolicy represents future root-owned signed installation policy.
// It is not implemented or installed by this package.
type InstallationPolicy struct {
	PolicyID         string
	RootOwned        bool
	Signed           bool
	TrustAnchorID    string
	UserApexOverride bool
}

// ValidateStrictInstallationPolicy requires root ownership, a signature and a
// named trust anchor, and rejects any user-apex override attempt.
func (p InstallationPolicy) ValidateStrictInstallationPolicy() error {
	if !p.RootOwned {
		return errors.New("strict: installation policy must be root-owned")
	}
	if !p.Signed {
		return errors.New("strict: installation policy must be signed")
	}
	if !isSafeID(p.PolicyID, 1, 128) {
		return errors.New("strict: installation policy id is invalid")
	}
	if !isSafeID(p.TrustAnchorID, 1, 128) {
		return errors.New("strict: installation trust anchor id is invalid")
	}
	if p.UserApexOverride {
		return errors.New("strict: user ~/.apex override cannot disable strict mode")
	}
	return nil
}

// RequireVerifiedInstallationPolicy refuses strict mode activation after
// structural validation because no root-owned signed policy loader, signature
// verifier or protected trust anchor exists in this package. RootOwned and
// Signed are structural declarations, not verified evidence.
func (p InstallationPolicy) RequireVerifiedInstallationPolicy() error {
	if err := p.ValidateStrictInstallationPolicy(); err != nil {
		return err
	}
	return errors.New("strict: installation policy structure is valid, but root ownership and signature authenticity are not established; a root-owned signed policy loader and trust-anchor verifier are required")
}

// ModeRequest describes the resolved request. A user override may request a
// different mode, but it can never downgrade strict mode.
type ModeRequest struct {
	Requested        Mode
	Installation     InstallationPolicy
	UserApexOverride *Mode
}

// ResolveMode is the pure structural policy resolver. Strict mode is
// unavailable: even a structurally valid root-owned/signed declaration is only
// caller-declared structure, and no signed-policy loader or trust-anchor
// verifier exists. A strict request or strict user override therefore returns
// an explicit unavailability error after structural validation, never a
// development fallback. A caller may inspect ValidateStrictInstallationPolicy
// for structure only, but must not treat it as verified policy authenticity.
func ResolveMode(req ModeRequest) (Mode, error) {
	switch req.Requested {
	case ModeStrict:
		if err := req.Installation.ValidateStrictInstallationPolicy(); err != nil {
			return "", err
		}
		if req.UserApexOverride != nil && *req.UserApexOverride != ModeStrict {
			return "", errors.New("strict: user apex configuration cannot disable strict mode")
		}
		return "", errors.New("strict: structurally valid installation policy does not establish authenticity; a root-owned signed policy loader and trust-anchor verifier are required, so strict mode is unavailable")
	case ModeDevelopment:
		if req.UserApexOverride != nil {
			switch *req.UserApexOverride {
			case ModeDevelopment:
				return ModeDevelopment, nil
			case ModeStrict:
				// An explicit strict user request is honored fail-closed and still
				// requires valid installation policy, then fails unavailable rather
				// than downgrading to development.
				if err := req.Installation.ValidateStrictInstallationPolicy(); err != nil {
					return "", err
				}
				return "", errors.New("strict: user-requested strict mode requires verified root-owned signed policy authenticity, which is not established")
			default:
				return "", fmt.Errorf("strict: unknown UserApexOverride mode %q", *req.UserApexOverride)
			}
		}
		return ModeDevelopment, nil
	default:
		return "", fmt.Errorf("strict: unknown execution mode %q", req.Requested)
	}
}

// SurfaceDecision is the pure policy result for one surface.
type SurfaceDecision struct {
	Allowed                bool
	Mode                   Mode
	Surface                Surface
	Reason                 string
	DevelopmentOnly        bool
	MustUseOrchestratorIPC bool
}

var knownSurfaces = map[Surface]bool{
	SurfaceOrchestratorAgentRunIPC: true,
	SurfaceOrchestratorEvaluateIPC: true,
	SurfaceCLIAgentRunDirect:       true,
	SurfaceRunnerRunAgent:          true,
	SurfaceRunnerEvaluate:          true,
	SurfaceEvaluateAllowCommands:   true,
	SurfaceExecutionStoreMutate:    true,
	SurfaceApexRunsLaunch:          true,
}

// AuthorizeSurface enforces strict bypass rejection at the policy level. It is
// fail-closed: because no signed policy loader, trust-anchor verifier or
// privileged surface enforcement exists, strict mode never returns Allowed.
// Direct surfaces are explicitly rejected with MustUseOrchestratorIPC; the
// typed orchestrator IPC surface is the only future strict surface but is also
// unavailable until authenticity and enforcement are established. This package
// does not integrate with existing CLI/runner call sites.
func AuthorizeSurface(mode Mode, policy InstallationPolicy, surface Surface) SurfaceDecision {
	d := SurfaceDecision{Mode: mode, Surface: surface}
	if !knownSurfaces[surface] {
		d.Reason = "unknown execution surface is denied"
		return d
	}
	switch mode {
	case ModeStrict:
		if err := policy.ValidateStrictInstallationPolicy(); err != nil {
			d.Reason = err.Error()
			return d
		}
		switch surface {
		case SurfaceOrchestratorAgentRunIPC, SurfaceOrchestratorEvaluateIPC:
			d.MustUseOrchestratorIPC = true
			d.Reason = "strict runtime authorization unavailable: installation policy authenticity, signed policy loader and privileged enforcement are not established"
			return d
		default:
			d.Reason = "direct execution, evaluation, mutation and unsandboxed launch surfaces are rejected in strict mode"
			d.MustUseOrchestratorIPC = true
			return d
		}
	case ModeDevelopment:
		switch surface {
		case SurfaceOrchestratorAgentRunIPC, SurfaceOrchestratorEvaluateIPC:
			d.Allowed = true
			d.Reason = "typed orchestrator IPC surface"
			return d
		case SurfaceCLIAgentRunDirect, SurfaceRunnerRunAgent, SurfaceRunnerEvaluate,
			SurfaceEvaluateAllowCommands, SurfaceExecutionStoreMutate, SurfaceApexRunsLaunch:
			d.Allowed = true
			d.DevelopmentOnly = true
			d.Reason = "explicit development-only surface; unsandboxed behavior provides no strict isolation and is never valid for strict execution"
			return d
		}
	}
	d.Reason = "unsupported mode or surface"
	return d
}
