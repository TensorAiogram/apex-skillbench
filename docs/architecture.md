# Architecture overview

APEX-SkillBench is a Go CLI for validating benchmark suites, preparing and evaluating local runs, inspecting persisted evidence, and maintaining planning-only experiment manifests. It does not provide remote execution or OS isolation.

```mermaid
flowchart LR
    CLI["CLI entry point"] --> Benchmark["Benchmark commands"]
    CLI --> Skill["Skill validation"]
    CLI --> Experiment["Planning-only experiments"]

    Benchmark --> Suite["Suite parser and validator"]
    Benchmark --> Runner["Local runner"]
    Runner --> Workspace["Fixture workspace"]
    Runner --> RunStore[".apex/runs versioned artifacts"]

    Runner --> Checks["File and authorized command checks"]
    Runner --> Adapter["Agent adapter boundary"]
    Adapter --> OpenCode["OpenCode CLI adapter"]

    RunStore --> Evaluation["Strict evaluation loader"]
    RunStore --> Inspection["Runs, summaries, diffs and trends"]
    RunStore --> Comparisons[".apex/comparisons artifacts"]
```

## Components

- **CLI:** `cmd/apex` enters `internal/cli`, which dispatches top-level commands and renders human or JSON output.
- **Skill subsystem:** validates Skill directories, frontmatter, paths, symlinks and content hashes without executing Skill scripts.
- **Benchmark subsystem:** validates suite definitions, prepares immutable workspaces, snapshots task definitions, and creates versioned run metadata.
- **Runner:** performs local deterministic checks, explicitly authorized command checks and Agent-adapter execution. It writes bounded trace and result artifacts and uses platform-specific locking for mutation operations.
- **Evaluation:** loads and validates strict evaluation reports, hashes, task results and compatible metric measurements.
- **Inspection:** reads run and comparison artifacts without mutating them. Inventory, summary, diff and trend commands preserve unavailable values and separate incompatible metric configurations.
- **OpenCode adapter:** is the only implemented Agent adapter. It is not an OS sandbox and requires explicit execution authorization.
- **Experiment subsystem:** validates and persists planning-only experiment plans. It does not execute benchmarks, Agents or providers.

## Persisted run flow

1. `benchmark prepare` validates the suite and creates `.apex/runs/<run-id>/workspace/` plus a task snapshot.
2. Agent tasks may create a separate `submission/` workspace and run the explicitly authorized adapter once.
3. `benchmark evaluate` verifies metadata and workspace state, runs checks, and persists `results.json`, evaluation and trace artifacts.
4. `benchmark compare` creates strict comparison artifacts under `.apex/comparisons/<comparison-id>/`.
5. Inspection commands load and validate these artifacts and return factual summaries or evidence differences.

For detailed storage and execution behavior, see:

- [Execution engine](execution-engine.md)
- [Benchmark format](benchmark-format.md)
- [Skill format](skill-format.md)
- [Security model](security-model.md)
- [Releasing](releasing.md)
