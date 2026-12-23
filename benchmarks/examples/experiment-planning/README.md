# Phase 5B experiment planning example

This directory contains a planning-only experiment YAML example.

It may be validated without executing an Agent or provider, but its placeholder
hashes are not real benchmark or Skill evidence. Replace them with exact suite,
task, fixture, prompt, and Skill hashes before a future execution phase.

The example uses paired control/treatment conditions with `block_size: 2`. That
means randomization shuffles complete control/treatment pairs in blocks of two
consecutive pairs; a pair is never split across a block.

Phase 5B does not execute this experiment, contact providers, or perform
statistical analysis. The full format and integrity rules are documented in
`docs/experiment-format.md`.
