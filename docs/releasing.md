# Releasing APEX-SkillBench

This repository prepares source-release artifacts but does not publish, tag, push, or create GitHub releases automatically.

## Supported build targets

The release script builds:

- `linux/amd64`
- `windows/amd64`
- `darwin/amd64`
- `darwin/arm64`

Linux amd64 has native runtime verification. Windows amd64 and Darwin cross-builds compile successfully but have not received native runtime verification. Do not claim them as runtime-supported until that validation is performed.

## Local release build

Install Go 1.24.4 or a compatible toolchain declared in `go.mod`, then run:

```sh
./scripts/release-build.sh 0.1.0
```

Artifacts are written to `dist/apex-0.1.0/`. The script uses `CGO_ENABLED=0`, `-trimpath`, `-s -w`, and an embedded `internal/app.Version` value. It also creates `SHA256SUMS` and verifies it before exiting.

To build a plain local development binary:

```sh
make build
./bin/apex version
```

## Verify checksums

Run this in the artifact directory:

```sh
cd dist/apex-0.1.0
sha256sum -c SHA256SUMS
```

Every listed binary must report `OK`. Verify the checksum file itself through the same channel as the downloaded release artifacts; do not treat a checksum published by an untrusted source as independent verification.

## Download and run a release binary

Download the artifact for your platform and its `SHA256SUMS` file, verify the checksum, then run:

Linux or macOS:

```sh
chmod 755 apex-0.1.0-<goos>-<goarch>
./apex-0.1.0-<goos>-<goarch> version
./apex-0.1.0-<goos>-<goarch> --help
```

Windows:

```powershell
.\apex-0.1.0-windows-amd64.exe version
.\apex-0.1.0-windows-amd64.exe --help
```

Release binaries are read-only in operation unless the user invokes an explicitly authorized benchmark execution or Agent command. Command and Agent execution are not OS sandboxes.

## Manual GitHub release

After maintainers review the generated artifacts:

1. Confirm `CHANGELOG.md` matches the tag and source state.
2. Create a normal GitHub release manually.
3. Set the initial tag to `v0.1.0` only after the source commit is accepted.
4. Upload the four binaries and `SHA256SUMS` from `dist/apex-0.1.0/`.
5. Paste the `0.1.0` changelog entry into the release notes.
6. Publish only after reviewing artifacts and checksums.

Do not use the repository workflow alone to create tags or releases. The workflow uploads artifacts for manual review only.
