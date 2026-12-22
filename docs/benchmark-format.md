# Benchmark suite format

Status: schema version 1, implemented for validation and inspection in Phase 4A
and for local preparation and evaluation in Phase 4B. Execution behavior, run
storage, command authorization, and limitations are documented in
[execution-engine.md](execution-engine.md).

A benchmark suite is a directory containing `suite.yaml` and optional fixture
directories. Fixtures are the starting files an agent works on.

```text
python-maintenance/
├── suite.yaml
└── fixtures/
    ├── fix-mean-bug/
    │   ├── stats.py
    │   └── tests/test_stats.py
    ├── add-median-tests/
    │   └── stats.py
    └── clean-report/
        └── report.py
```

A complete example is in `benchmarks/examples/python-maintenance/`.

## Principles

- **Strict.** Unknown fields are errors, not warnings. A misspelled key could change
  what is measured without anyone noticing.
- **Separated stages.** Parsing checks YAML syntax, document shape, field names, and
  value types. Validation checks semantic rules such as identifiers, ranges, and
  paths. Each stage reports findings with stable rule IDs.
- **Inert.** Validation and inspection read files only. No command in a suite runs.
- **Documentation is not measurement.** `expected` lists the outcomes a correct
  solution has, in plain language. `evaluation` holds the deterministic checks that
  decide pass or fail. Only `evaluation` is ever measured.

## Top level

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `schema_version` | integer | yes | Must be `1`. |
| `id` | string | yes | Lowercase identifier (see below). Up to 64 characters. |
| `name` | string | yes | Human-readable name. Up to 120 bytes. |
| `description` | string | no | Up to 2000 bytes. |
| `version` | string | no | `MAJOR.MINOR.PATCH`, such as `0.1.0`. |
| `metadata` | mapping | no | String keys and string values. Up to 32 entries. |
| `tasks` | list | yes | 1 to 100 tasks. |

The file must be at most 512 KiB.

## Identifiers

`id` values and task IDs must match `^[a-z0-9]+(-[a-z0-9]+)*$`: lowercase ASCII
letters and digits, separated by single hyphens. Each task `id` must be unique in
the suite. Tags use the same format.

## Tasks

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `id` | identifier | yes | Unique within the suite. |
| `name` | string | yes | Up to 120 bytes. |
| `description` | string | no | Up to 2000 bytes. |
| `category` | enum | yes | `bug_fix`, `test_implementation`, `code_generation`, `code_quality`, `tool_use`, `reasoning`. |
| `difficulty` | enum | no | `easy`, `medium`, or `hard`. |
| `input.instructions` | string | yes | What the agent is told. Up to 32 KiB. |
| `workspace.fixture` | relative path | no | Fixture directory copied into the task's workspace. |
| `expected.outcomes` | list of strings | yes | 1 to 20 items, each up to 512 bytes. |
| `evaluation.checks` | list of checks | yes | 1 to 30 checks. |
| `timeout_seconds` | integer | no | 1 to 3600 seconds. Omit to use the configured runner timeout. `0` is rejected. |
| `tags` | list of identifiers | no | Up to 16, with no repeats. |
| `metadata` | mapping | no | Same rules as the top-level `metadata`. |

## Checks

Each check has a `type`. Only the fields listed for that type are allowed. An
optional `name` is shown in reports.

| Type | Fields | Meaning |
|------|--------|---------|
| `command` | `argv` (required), `expect_exit_code` (default 0), `expect_stdout_contains` | Runs `argv` directly, without a shell, and expects the exit code and optional stdout text. |
| `file_exists` | `path` (required) | The path must exist in the workspace after the run. |
| `file_contains` | `path`, `text` (both required) | The file at `path` must contain `text`. |
| `json_equals` | `path`, `pointer`, `value` (all required) | The JSON file at `path` must have a string `value` at the RFC 6901 `pointer`. |

Checks are deterministic. The format has no field for AI-assisted judgment.

A `command` check whose program is a shell (`sh`, `bash`, `cmd`, `powershell`, and
similar) produces a warning. Shells make results harder to reproduce.

## Paths

Every path (`fixture`, `path`) is relative to the suite directory and uses forward
slashes. Paths must not:

- be absolute, start with `/`, or name a drive;
- contain `..` segments;
- contain backslashes or control characters;
- be unnormalized (`./x`, `a//b`, or a trailing slash).

On disk, a fixture must be a real directory. Symlinks are rejected, both at the
fixture root and inside it. A fixture that resolves outside the suite directory is
rejected, even if its own entry is not a symlink. A fixture may hold at most 200
files, each at most 1 MiB. Workspace preparation also enforces a 16 MiB total
limit and a maximum path depth of 8 components.

## Rule IDs

Rule IDs are stable. A rule is never renumbered; a retired rule keeps its ID.

| Range | Area |
|-------|------|
| BEN001–BEN006 | Encoding, YAML syntax, document shape, unknown fields, types, duplicate keys |
| BEN010–BEN011 | `schema_version` |
| BEN012–BEN015, BEN040 | Required fields, identifiers, duplicate task IDs, duplicate tags |
| BEN016–BEN018 | Ranges, counts, lengths |
| BEN019–BEN020, BEN035 | Category, difficulty, version format |
| BEN021–BEN023 | Path rules |
| BEN024, BEN026–BEN027, BEN041 | Check type, JSON pointer, shell warning, check arguments |
| BEN028–BEN034, BEN042 | Suite and fixture files, limits, read errors |
| BEN036 | Metadata |

## Exit codes and output

`apex benchmark validate <path>` and `apex benchmark inspect <path>` use the same
exit codes as `apex skill validate`:

| Code | Meaning |
|------|---------|
| 0 | valid, or valid with warnings |
| 1 | invalid, or the suite cannot be read |
| 2 | usage error |

`--json` writes a report with `schema_version`, `path`, `status`, `findings`, and,
when parsing succeeded, `suite`. Findings include `rule_id`, `severity`, `path`,
`line` (when known), `field`, `message`, and `remediation`.

The task `timeout_seconds` ceiling (3600 seconds) is intentionally lower than the
local runner configuration `runner.timeout_seconds` ceiling (86400 seconds). Suite
authors cannot declare arbitrarily long runs; the runner configuration is an
operator ceiling for tasks that do not declare a timeout. A task timeout overrides
the configured runner timeout. See [execution-engine.md](execution-engine.md#timeout-policy).

## What validation does not promise

A valid suite is well formed. It is not shown to be correct, fair, solvable, or
safe to execute. Local preparation and deterministic evaluation are implemented in
Phase 4B; sandboxing and result scoring are not implemented. Execution is not a
security sandbox, and authorized command output is persisted without redaction.
