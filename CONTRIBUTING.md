# Contributing to APEX-SkillBench

Thank you for considering a contribution. Keep changes focused, reproducible, and consistent with the repository's existing strict validation conventions.

## Development prerequisites

- Go 1.22 or later
- Go 1.24.4 for the currently documented development environment
- Standard Unix or Windows shell tools appropriate to the target

## Build and test

```sh
go build -o bin/apex ./cmd/apex
go test -count=1 ./...
go vet ./...
gofmt -l .
go test -race -count=1 ./...
```

Do not use real credentials or external services in tests. Use temporary work directories and existing CLI test helpers for integration coverage.

## Change scope

Before submitting a change:

- Preserve existing JSON and persisted-artifact compatibility unless a change is explicitly authorized.
- Reuse existing strict loaders and domain validation.
- Keep read-only inspection commands read-only.
- Do not silently skip corrupt artifacts or invent unavailable values.
- Do not claim security-sandbox or native strict-isolation guarantees without reproducible evidence.
- Do not implement G1, T5a, T5b, or S4 behavior without explicit authorization.

## Pull requests

Describe:

1. The user-visible behavior or defect.
2. Files changed and the reason for each change.
3. Exact test commands and results.
4. Any platform limitations or compatibility impact.

For security-sensitive changes, review `docs/security-model.md` and `SECURITY.md` before opening a public issue.
