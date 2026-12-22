# Skill format

APEX-SkillBench reads Agent Skills in the format used by the Agent Skills
convention: a directory whose entry point is `SKILL.md`, a YAML frontmatter block,
and a Markdown body. This document defines what APEX accepts, what it warns about,
what it rejects, and how it fingerprints a Skill.

Validation checks format and structure only. A passing result does not show that
a Skill is safe to run. See [security-model.md](security-model.md).

## Directory layout

```text
my-skill/
├── SKILL.md        required
├── references/     optional, any nested structure within the limits below
├── scripts/        optional; APEX never executes anything in here
└── assets/         optional
```

The directory name must equal the `name` field in `SKILL.md`.

## SKILL.md

`SKILL.md` must:

- be UTF-8 text (a leading byte order mark is accepted; CRLF line endings are accepted);
- begin with a frontmatter block delimited by `---` lines on their own;
- contain valid YAML inside the frontmatter, whose top level is a mapping.

Everything after the closing `---` line is the Markdown body.

### Frontmatter fields

| Field           | Required | Type              | Rules                                                                     |
|-----------------|----------|-------------------|---------------------------------------------------------------------------|
| `name`          | yes      | string            | 1 to 64 bytes; ASCII lowercase letters, digits and single hyphens; no leading or trailing hyphen; must equal the directory name |
| `description`   | yes      | string            | non-empty after trimming; at most 1024 characters                          |
| `license`       | no       | string            | any string; not validated beyond its type                                  |
| `compatibility` | no       | string            | at most 500 characters                                                     |
| `allowed-tools` | no       | string            | any string; stored and shown, not enforced                                 |
| `metadata`      | no       | mapping of string to string | keys and values must be quoted or plain strings; numbers, booleans and nested mappings are rejected |

Numbers and booleans are rejected for string fields because YAML parses them as
non-strings. Quote the value to keep it as text, for example `version: "1.2.0"`.

### Unknown fields

Top-level keys outside the list above produce a **warning** (`FM006`), not an
error. The Skill still loads and remains usable. APEX does not use unknown fields.
They are listed in `apex skill inspect` output.

### Body

- An empty body produces a warning (`BODY001`).
- A body longer than 500 lines produces a warning (`BODY002`). This is a
  recommendation for keeping the instructions focused, not a hard limit.

## Limits

| Limit                              | Value        | Rule    |
|------------------------------------|--------------|---------|
| `SKILL.md` size                    | 256 KiB      | DIR009  |
| Any other regular file             | 5 MiB        | DIR009  |
| Files and symlinks in one Skill    | 500          | DIR010  |
| Nesting depth (path segments)      | 8            | DIR011  |
| `name` length                      | 64 bytes     | NAME003 |
| `description` length               | 1024 characters | DESC004 |
| `compatibility` length             | 500 characters | COMP002 |
| Recommended body length            | 500 lines    | BODY002 (warning) |

## Symbolic links

- Symlinks are never followed during the walk, and their targets are never read.
- A symlink whose target is an absolute path is an error (`DIR007`).
- A symlink whose target lies outside the Skill directory is an error (`DIR005`),
  including when the target does not exist.
- A symlink whose target does not exist or cannot be resolved is an error
  (`DIR006`).
- A symlink that resolves inside the Skill directory is a warning (`DIR008`).
  It is recorded as a link, not as the file it points to.
- `SKILL.md` must be a regular file. A symlinked `SKILL.md` is an error (`DIR003`).

Devices, sockets, named pipes and other special files are errors (`DIR004`).
File names containing control characters or backslashes are errors (`DIR012`)
and are excluded from the content hash.

## Findings

Every finding has these fields:

| Field         | Meaning                                                        |
|---------------|----------------------------------------------------------------|
| `rule_id`     | stable identifier, listed below                                |
| `severity`    | `error`, `warning` or `info`                                   |
| `path`        | path relative to the Skill root, using forward slashes         |
| `line`        | line number in `SKILL.md` when known; omitted otherwise        |
| `message`     | what is wrong                                                  |
| `remediation` | what to change                                                 |

Report status:

- `valid`: no errors and no warnings.
- `valid_with_warnings`: no errors, at least one warning.
- `invalid`: at least one error.

Rule IDs are stable. They are never renumbered; retired rules are not reused.

| Prefix | Area |
|--------|------|
| `DIR`  | directory, files, symlinks, limits |
| `FM`   | frontmatter syntax and encoding |
| `NAME` | `name` field |
| `DESC` | `description` field |
| `COMP`, `META`, `LIC`, `TOOLS` | optional fields |
| `BODY` | APEX policy warnings on the body |

## Content hash

`apex skill inspect` reports a SHA-256 content hash. The algorithm is:

1. Collect every file and symlink under the Skill root, recursively, without
   following symlinks. Include `SKILL.md`. Exclude directories and special
   entries (which are reported as errors and not hashed).
2. Hash each regular file's bytes with SHA-256.
3. Build a manifest:

   ```text
   apex-skill-content v1
   file <relative-path> <sha256-of-file-bytes>
   symlink <relative-path> <raw-link-target>
   ```

   Lines are sorted by relative path in byte order. Paths use forward slashes,
   regardless of platform.
4. The content hash is the lowercase hexadecimal SHA-256 of the manifest.

The hash does not depend on file modes, owners, timestamps, directory names above
the Skill root, or the absolute location of the Skill. The same content in two
locations, on two machines, yields the same hash. Any change to a file's bytes,
the set of file names, or a symlink target changes the hash.

The hash identifies content. It is not a signature, and it does not prove who
created the content.

## Intentional restrictions

These are deliberate APEX policies, not gaps:

- **ASCII-only names.** The Agent Skills format allows some Unicode in `name`.
  APEX restricts names to ASCII so they are safe on every file system.
- **Name must match the directory.** This keeps a Skill's identity unambiguous.
- **Symlinks are not followed.** Following them would allow a Skill to read files
  outside its directory.
- **No automatic execution.** Scripts are never run during loading or validation.
- **Unknown fields warn, they do not fail.** This keeps newer Skills loadable.

## Compatibility

The validator's output format is versioned by `schema_version` in JSON reports
(currently `1`). Rule IDs and their meanings are part of that contract.
