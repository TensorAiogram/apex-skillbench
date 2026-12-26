# Changelog

## 0.1.0 — Initial source release

### Implemented

- APEX-SkillBench CLI with `version`, `init`, Skill validation and inspection, benchmark validation and preparation, deterministic evaluation, run recovery, and the OpenCode CLI adapter.
- Read-only benchmark run and comparison inventories with ID filtering, limits, timestamp sorting and time-window filtering.
- Read-only run and comparison detail inspection.
- Read-only benchmark summary and metric trend inspection.
- Direct run diff inspection with compatibility-based metric comparison.
- Human-readable and JSON output for supported inspection commands.
- Strict persisted run, result, evaluation, Agent result, trace and comparison validation.
- Explicit unavailable measurement states rather than fabricated zero values.

### Known limitations

- Command and Agent execution are not OS sandboxes; review benchmark tasks and Skills before authorization.
- Native runtime verification is limited to Linux amd64. Windows amd64 binaries and Darwin amd64/arm64 binaries are build targets only until native runtime validation is performed.
- OpenCode support is limited to the probed OpenCode CLI version documented in the README.
- The Python evaluator protocol and adapters other than OpenCode are not implemented.
- Trends and summaries are observational. They do not calculate statistical significance or infer improvement/regression direction.
- G0 approvals remain open. G1, T5a, T5b, and S4 are not implemented or approved.
- Native strict-isolation evidence remains separate from the source-release test suite and is not claimed here.
