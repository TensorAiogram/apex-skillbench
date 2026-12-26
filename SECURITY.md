# Security Policy

## Supported release

The first source release is v0.1.0. Security fixes and compatibility guarantees should be evaluated separately for each source state and artifact.

## Reporting a vulnerability

Please do not publish a vulnerability or sensitive reproduction details in a public issue.

Use GitHub's **private vulnerability reporting / Security Advisories** feature if it is enabled for this repository. Include:

- A concise affected-component description.
- Exact repository revision or release tag.
- Minimal reproducible steps.
- Expected and observed behavior.
- Any relevant host/platform details.

If private vulnerability reporting is not enabled, do not disclose exploit details publicly. Open a minimal issue requesting a private reporting channel instead.

## Scope and limitations

- APEX-SkillBench command checks and authorized Agent execution run with the current user's permissions.
- Agent execution is not an OS sandbox.
- Command output can contain secrets and is not automatically redacted.
- Native strict-isolation evidence is unavailable for this source release.
- Windows amd64 and Darwin binaries are cross-build verified, not native runtime verified.
- G0 approvals remain open; G1, T5a, T5b, and S4 remain unauthorized.

See [docs/security-model.md](docs/security-model.md) for implemented protections and explicit non-guarantees.
