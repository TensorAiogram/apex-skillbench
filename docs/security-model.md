# Security model

This document states what APEX-SkillBench does and does not protect against. It
must be kept accurate as the project changes. Anything not listed under
"Implemented" is not a guarantee.

## Scope

APEX is designed to run AI agent skills against benchmark tasks. A skill is
untrusted input: it may come from anyone, and its instructions or scripts may be
hostile. The threat model is that a skill directory or its contents try to
exfiltrate data, damage the host, read files outside their directory, or make
misleading claims about themselves.

## Implemented in Phase 3 (skill loading and validation)

- **No execution.** Loading and validating a Skill never runs any file inside it.
  Scripts are read as data only. A test verifies that a script in `scripts/` is
  not executed.
- **No symlink following.** The directory walk uses the file system's link
  metadata. Symlink targets are never read.
- **Escape detection.** Symlinks with absolute targets, symlinks whose target
  lies outside the Skill directory (checked both lexically and after resolving
  the full chain), and broken symlinks are reported as errors.
- **Resource limits.** File sizes, file count, nesting depth and frontmatter
  lengths are bounded (see [skill-format.md](skill-format.md#limits)). Reads of
  `SKILL.md` never load more than the limit plus one byte.
- **Special files rejected.** Devices, sockets and named pipes are reported and
  never opened.
- **Unsafe names rejected.** File names and symlink targets containing control
  characters or backslashes are reported and excluded from hashing.
- **Integrity fingerprint.** The content hash changes when any hashed byte or
  name changes. It lets two parties confirm they hold the same content.

## Not implemented

- **No sandbox.** APEX does not isolate anything. Phase 3 never runs skill code,
  so there is nothing to contain yet. Execution will come later, and the local
  runner will not be a secure sandbox (see the next section).
- **No malware or secret scanning.** Validation does not inspect the content of
  scripts or documents for malicious or sensitive material.
- **No prompt-injection detection.** Instructions in `SKILL.md` are not analysed
  for attempts to subvert an agent.
- **No signatures or provenance.** The content hash identifies bytes; it does
  not prove who wrote them.
- **No permission enforcement.** The `allowed-tools` field is recorded and shown.
  APEX does not enforce it.
- **No atomicity guarantee.** A directory changed while APEX reads it can produce
  a report that mixes old and new content. The result is a best-effort snapshot.
- **Windows is not supported for symlink tests.** Symlink behaviour on Windows is
  untested.

## Future execution (not yet implemented)

When benchmark execution exists, the planned local runner will:

- start explicitly configured commands with argument arrays, never through a shell
  built from untrusted input;
- run each task in a fresh temporary workspace copied from fixtures;
- apply timeouts and capture output with size limits;
- pass no environment secrets by default.

**This is not a security sandbox.** A local process can still read and write
anything the current user can access, use the network, and consume resources.
Users must review untrusted skills and benchmarks before running them. A stronger
isolation backend is planned behind the sandbox interface.

## Reporting vulnerabilities

See [../SECURITY.md](../SECURITY.md).
