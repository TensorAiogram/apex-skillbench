# Phase 5C.8 Feasibility Prototypes

**Status:** EXPERIMENTAL / UNPRIVILEGED / NOT CONNECTED TO PRODUCTION

This package contains bounded prototypes for Phase 5C.7 findings. It is not imported by CLI, Runner, Workspace, Agent, strict execution or production orchestration code.

## Scope

- Deterministic TPM/SQLite/external-effect protocol models.
- Snapshot backend and descriptor feasibility models.
- Pure systemd/cgroup ownership state models.
- Canonical CBOR/COSE profile validation helpers and test vectors.
- UID/GID collision audit and network atomicity models.
- Linux-only unprivileged descriptor tests.

No prototype can perform privileged systemd, cgroup, mount, nftables, user/group, TPM or host operations.
