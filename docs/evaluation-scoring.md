# Evaluation, scoring, and comparison

## Status semantics

Evaluation reports use explicit evidence statuses:

- `passed`: the deterministic assertion or command expectation succeeded.
- `failed`: the assertion ran and did not match.
- `skipped`: a check was not run because of an explicitly skipped path or stop policy.
- `error`: the evaluator or check could not produce evidence.
- `unavailable`: evidence or a measurement is absent and cannot be inferred.

Skipped and unavailable checks are never counted as passed. A task with an evaluator error is incomplete (`error`), not a successful or failed assertion result.

## Check weights

Each check may declare an integer `weight` from `0` to `1,000,000`. Omitting it or using `0` preserves the compatibility default of weight `1`; `0` never deletes a check. Negative, NaN, infinite, and out-of-range weights are rejected by benchmark validation.

A task score is:

```text
earned weight / available denominator weight * 100
```

Passed checks earn their weight. Failed checks contribute weight to the denominator but earn zero. Skipped and unavailable checks contribute neither weight nor the denominator. Evaluator-error checks contribute their weight to the denominator and force task status `error`.

## Aggregate formulas

- Average task score: arithmetic mean of available task scores.
- Check pass rate: passed checks / (passed + failed + skipped + unavailable + evaluation-error checks) × 100.
- Task success rate: passed tasks / completed tasks × 100.
- Category success rate: passed category tasks / category tasks × 100.

If a denominator is zero, the corresponding percentage is unavailable rather than zero.

## Measurements

Provider-reported token counts and cost come only from verified Agent adapter data. APEX never estimates tokens or cost from text length. Locally measured evaluation and Agent durations use process timers and are persisted with source provenance.

A missing value is stored as `{ "available": false }` and never as numeric zero. A measured zero cost or zero token count remains `{ "available": true, "value": 0 }`.

## Comparison fairness

A controlled baseline/Skill comparison requires separate runs with:

- the same benchmark ID and version;
- the same fixture manifest hash;
- the same Agent identity and version;
- the same resolved/requested model identity when known;
- complete evaluations; and
- explicit mounted Skill evidence for both sides.

A comparison with different IDs, hashes, models, missing runs/evaluations, incomplete execution, or missing Skill evidence is marked invalid. It may still report its missing-data findings, but it must not produce a performance improvement claim.

## Comparison differences

- Score difference = Skill-enabled score - baseline score.
- Success-rate difference = Skill-enabled success rate - baseline success rate.
- Runtime difference = Skill-enabled duration - baseline duration.
- Token/cost differences use the same Skill-minus-baseline sign convention.

Positive score/success differences indicate improvement in the measured side. Negative duration differences indicate the Skill-enabled run was faster. One pair or a low sample count does not establish statistical significance.

## Reports and schema compatibility

New `evaluation.json` and `comparison.json` artifacts use schema version 2. v1 files are legacy/unsupported for strict new reads and are not silently migrated or reinterpreted. v1 compatibility is read-only only where a safe migration is not required; strict readers return an explicit legacy/unsupported schema error.

`evaluation.json` is the versioned per-run evidence artifact. `hash.sha256` covers its exact persisted bytes. Markdown and JSON reports are derived views and contain no raw command stdout/stderr or environment values.

A v2 evaluation includes `task_id`, `definition_hash`, `structural_hash`, and `evidence_hash`. The structural hash covers benchmark/task/check/fixture/definition configuration and excludes timestamps, run IDs, durations, and measurements. The evidence hash covers statuses, summaries, measurements, findings, submission evidence, and mounted Skill evidence. Runtime-evidence changes produce a different evidence hash; configuration changes produce a different structural hash.

A controlled comparison requires the same benchmark identity/version, task ID, definition hash, fixture hash, Agent identity/version, and available model identity. The baseline must not mount the target Skill. The treatment must mount exactly one target Skill with the exact content hash; additional Skills are invalid under the default experiment policy.
