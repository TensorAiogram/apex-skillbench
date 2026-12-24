package strict

import "testing"

func validInstallationPolicy() InstallationPolicy {
	return InstallationPolicy{
		PolicyID: "install-policy-1", RootOwned: true, Signed: true,
		TrustAnchorID: "trust-anchor-1",
	}
}

func TestStrictPolicyCannotComeFromUserApex(t *testing.T) {
	p := validInstallationPolicy()
	if err := p.ValidateStrictInstallationPolicy(); err != nil {
		t.Fatal(err)
	}
	// Structural validation alone never activates strict mode.
	if mode, err := ResolveMode(ModeRequest{Requested: ModeStrict, Installation: p}); err == nil || mode != "" {
		t.Fatalf("strict resolution without verified policy = %q, %v; want explicit unavailability error", mode, err)
	}
	dev := ModeDevelopment
	if _, err := ResolveMode(ModeRequest{Requested: ModeStrict, Installation: p, UserApexOverride: &dev}); err == nil {
		t.Fatal("user override disabled strict mode or bypassed unavailability")
	}
	if _, err := ResolveMode(ModeRequest{Requested: ModeStrict, Installation: InstallationPolicy{PolicyID: "p"}}); err == nil {
		t.Fatal("unsigned non-root strict policy accepted")
	}
	p.UserApexOverride = true
	if err := p.ValidateStrictInstallationPolicy(); err == nil {
		t.Fatal("installation policy with user override accepted")
	}
	if _, err := ResolveMode(ModeRequest{Requested: "other"}); err == nil {
		t.Fatal("unknown mode accepted")
	}
	// A user request for strict is honored fail-closed, not downgraded.
	if mode, err := ResolveMode(ModeRequest{Requested: ModeDevelopment, Installation: validInstallationPolicy(), UserApexOverride: func() *Mode { m := ModeStrict; return &m }()}); err == nil || mode != "" {
		t.Fatalf("user strict override did not fail closed: %q %v", mode, err)
	}
	mode, err := ResolveMode(ModeRequest{Requested: ModeDevelopment})
	if err != nil || mode != ModeDevelopment {
		t.Fatalf("development mode resolution = %q, %v", mode, err)
	}
}

func TestStrictInstallationPolicyAuthenticitySeamAlwaysRefuses(t *testing.T) {
	p := validInstallationPolicy()
	if err := p.RequireVerifiedInstallationPolicy(); err == nil {
		t.Fatal("structural root-owned/signed declarations claimed verified policy authenticity")
	}
	p.RootOwned = false
	if err := p.RequireVerifiedInstallationPolicy(); err == nil {
		t.Fatal("non-root policy passed verification seam")
	}
	p = validInstallationPolicy()
	p.Signed = false
	if err := p.RequireVerifiedInstallationPolicy(); err == nil {
		t.Fatal("unsigned policy passed verification seam")
	}
	p = validInstallationPolicy()
	p.UserApexOverride = true
	if err := p.RequireVerifiedInstallationPolicy(); err == nil {
		t.Fatal("user-override policy passed verification seam")
	}
	// ResolveMode/AuthorizeSurface remain fail-closed pure policy functions and
	// never authorize strict runtime activation from structural declarations.
	if mode, err := ResolveMode(ModeRequest{Requested: ModeStrict, Installation: validInstallationPolicy()}); err == nil || mode != "" {
		t.Fatalf("pure structural mode resolution activated strict mode: %q, %v", mode, err)
	}
	if d := AuthorizeSurface(ModeStrict, validInstallationPolicy(), SurfaceOrchestratorAgentRunIPC); d.Allowed {
		t.Fatalf("structural policy authorized strict runtime surface: %+v", d)
	}
}

func TestDevelopmentUserApexOverrideValidation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		override *Mode
		wantErr  bool
		wantMode Mode
	}{
		{name: "no override", override: nil, wantMode: ModeDevelopment},
		{name: "explicit development", override: func() *Mode { m := ModeDevelopment; return &m }(), wantMode: ModeDevelopment},
		{name: "explicit strict", override: func() *Mode { m := ModeStrict; return &m }(), wantErr: true},
		{name: "empty override", override: func() *Mode { m := Mode(""); return &m }(), wantErr: true},
		{name: "unknown override", override: func() *Mode { m := Mode("production"); return &m }(), wantErr: true},
		{name: "invalid capitalization", override: func() *Mode { m := Mode("Development"); return &m }(), wantErr: true},
		{name: "whitespace", override: func() *Mode { m := Mode(" development "); return &m }(), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, err := ResolveMode(ModeRequest{
				Requested:        ModeDevelopment,
				Installation:     validInstallationPolicy(),
				UserApexOverride: tc.override,
			})
			if tc.wantErr {
				if err == nil || mode != "" {
					t.Fatalf("invalid override accepted: mode=%q err=%v", mode, err)
				}
				return
			}
			if err != nil || mode != tc.wantMode {
				t.Fatalf("valid override result = %q, %v", mode, err)
			}
		})
	}
}

func TestStrictSurfaceBypassPolicy(t *testing.T) {
	p := validInstallationPolicy()
	for _, s := range []Surface{SurfaceOrchestratorAgentRunIPC, SurfaceOrchestratorEvaluateIPC} {
		d := AuthorizeSurface(ModeStrict, p, s)
		if d.Allowed || !d.MustUseOrchestratorIPC {
			t.Fatalf("strict surface %s must be unavailable until verified: %+v", s, d)
		}
	}
	direct := []Surface{
		SurfaceCLIAgentRunDirect, SurfaceRunnerRunAgent, SurfaceRunnerEvaluate,
		SurfaceEvaluateAllowCommands, SurfaceExecutionStoreMutate, SurfaceApexRunsLaunch,
	}
	for _, s := range direct {
		d := AuthorizeSurface(ModeStrict, p, s)
		if d.Allowed || !d.MustUseOrchestratorIPC {
			t.Fatalf("strict direct surface %s not rejected: %+v", s, d)
		}
	}
	if d := AuthorizeSurface(ModeStrict, p, Surface("unknown")); d.Allowed {
		t.Fatal("unknown strict surface allowed")
	}
	if d := AuthorizeSurface(ModeStrict, InstallationPolicy{}, SurfaceOrchestratorAgentRunIPC); d.Allowed {
		t.Fatal("strict allowed with invalid installation policy")
	}
	for _, s := range direct {
		d := AuthorizeSurface(ModeDevelopment, InstallationPolicy{}, s)
		if !d.Allowed || !d.DevelopmentOnly {
			t.Fatalf("development surface %s should be allowed explicitly dev-only: %+v", s, d)
		}
	}
	if d := AuthorizeSurface(ModeDevelopment, p, Surface("unknown")); d.Allowed {
		t.Fatal("unknown development surface allowed")
	}
	if d := AuthorizeSurface(Mode("weird"), p, SurfaceOrchestratorAgentRunIPC); d.Allowed {
		t.Fatal("unknown mode allowed")
	}
}
