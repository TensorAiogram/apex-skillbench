#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-0.1.0}"
OUT_DIR="${2:-dist/apex-${VERSION}}"
GO_VERSION="1.24.4"

if [[ "${VERSION}" == "" ]]; then
  echo "release version must not be empty" >&2
  exit 2
fi

mkdir -p "${OUT_DIR}"

ldflags="-s -w -X github.com/apex-skillbench/apex-skillbench/internal/app.Version=${VERSION}"

build_target() {
  local goos="$1"
  local goarch="$2"
  local suffix="$3"
  local output="${OUT_DIR}/apex-${VERSION}-${goos}-${goarch}${suffix}"

  echo "building ${goos}/${goarch}"
  CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" go build \
    -trimpath \
    -ldflags "${ldflags}" \
    -o "${output}" \
    ./cmd/apex
}

build_target linux amd64 ""
build_target windows amd64 ".exe"
build_target darwin amd64 ""
build_target darwin arm64 ""

(cd "${OUT_DIR}" && sha256sum apex-* > SHA256SUMS)

if ! (cd "${OUT_DIR}" && sha256sum -c SHA256SUMS); then
  echo "release checksum verification failed" >&2
  exit 1
fi

printf 'release artifacts: %s\n' "${OUT_DIR}"
printf 'requested Go version: %s\n' "${GO_VERSION}"
