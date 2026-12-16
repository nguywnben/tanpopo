#!/usr/bin/env bash
# Copyright 2026 The Tanpopo Authors.
# Licensed under the Apache License, Version 2.0.
#
# Reproducible Tier-2 Wasm build for bundled official adapters
# (ADR-CAND-04 / FND-003): every adapter with src/adapter.c —
# anthropic, aws-bedrock, gemini — built with deterministic flags
# (file-prefix-map, --build-id=none, SOURCE_DATE_EPOCH=0) so two
# runs on the same toolchain produce bit-identical .wasm bytes.
#
# Toolchain pinning: set TANPOPO_WASM_BUILDER_IMAGE to a
# digest-pinned builder image (name@sha256:<64-hex>) to run clang
# inside that container; otherwise host clang is used and
# TANPOPO_EXPECTED_CLANG_VERSION (substring of `clang --version`)
# should pin the expected toolchain in CI.
# TANPOPO_WASM_OUT_ROOT redirects outputs (default: in-tree dist/).

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-0}"
OUT_ROOT="${TANPOPO_WASM_OUT_ROOT:-${ROOT_DIR}/extensions/official}"

ADAPTERS=("anthropic" "aws-bedrock" "gemini")

if [ -n "${TANPOPO_EXPECTED_CLANG_VERSION:-}" ]; then
  actual="$("${CLANG:-clang}" --version | head -n 1)"
  case "${actual}" in
    *"${TANPOPO_EXPECTED_CLANG_VERSION}"*) ;;
    *)
      echo "build-wasm: clang version mismatch: expected TANPOPO_EXPECTED_CLANG_VERSION=${TANPOPO_EXPECTED_CLANG_VERSION}, got: ${actual}" >&2
      exit 1
      ;;
  esac
fi

# compile_wasm <src> <out> — host or containerized pinned builder.
compile_wasm() {
  local src="$1" out="$2"
  mkdir -p "$(dirname "${out}")"
  local base_flags=(
    --target=wasm32 -mcpu=mvp -nostdlib -ffreestanding -O2 -Wall -Wextra -Werror
    -Wdate-time
    -Wl,--no-entry -Wl,--strip-all -Wl,--build-id=none
    -Wl,--initial-memory=262144
    -Wl,--max-memory=16777216 -Wl,-z,stack-size=65536
  )
  if [ -n "${TANPOPO_WASM_BUILDER_IMAGE:-}" ]; then
    builder_digest="${TANPOPO_WASM_BUILDER_IMAGE##*@sha256:}"
    case "${TANPOPO_WASM_BUILDER_IMAGE}" in
      *@sha256:*[0-9a-f]*) ;;
      *)
        echo "build-wasm: TANPOPO_WASM_BUILDER_IMAGE must be digest-pinned (name@sha256:<64-hex>)" >&2
        return 1
        ;;
    esac
    if [ "${#builder_digest}" -ne 64 ]; then
      echo "build-wasm: TANPOPO_WASM_BUILDER_IMAGE digest must be 64 hex characters" >&2
      return 1
    fi
    case "${builder_digest}" in
      *[!0-9a-f]*) echo "build-wasm: TANPOPO_WASM_BUILDER_IMAGE digest must be hex" >&2; return 1 ;;
    esac
    local runtime="${TANPOPO_CONTAINER_RUNTIME:-docker}"
    local src_rel="${src#"${ROOT_DIR}"/}"
    local out_rel="${out#"${ROOT_DIR}"/}"
    if [ "${out_rel}" = "${out}" ]; then
      echo "build-wasm: output ${out} is outside the repository tree; container build requires in-tree outputs" >&2
      return 1
    fi
    "${runtime}" run --rm --network=none \
      -v "${ROOT_DIR}:/workspace" -w /workspace \
      "${TANPOPO_WASM_BUILDER_IMAGE}" \
      clang --target=wasm32 -mcpu=mvp -nostdlib -ffreestanding -O2 -Wall -Wextra -Werror \
      -ffile-prefix-map=/workspace=. -Wdate-time \
      -Wl,--no-entry -Wl,--strip-all -Wl,--build-id=none \
      -Wl,--initial-memory=262144 \
      -Wl,--max-memory=16777216 -Wl,-z,stack-size=65536 \
      "${src_rel}" -o "${out_rel}"
  else
    "${CLANG:-clang}" "${base_flags[@]}" -ffile-prefix-map="${ROOT_DIR}=." "${src}" -o "${out}"
  fi
}

for name in "${ADAPTERS[@]}"; do
  src="${ROOT_DIR}/extensions/official/${name}/src/adapter.c"
  out="${OUT_ROOT}/${name}/dist/adapter.wasm"
  if [ ! -f "${src}" ]; then
    echo "build-wasm: missing source for adapter ${name}: ${src}" >&2
    exit 1
  fi
  compile_wasm "${src}" "${out}"
  sha256sum "${out}"
done
