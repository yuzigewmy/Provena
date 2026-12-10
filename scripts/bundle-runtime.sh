#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUTPUT_DIR="${1:-${REPO_ROOT}/runtime}"
NODE_VERSION="${NODE_VERSION:-22.20.0}"
CLAUDE_VERSION="${CLAUDE_VERSION:-2.0.76}"
CODEX_VERSION="${CODEX_VERSION:-0.46.0}"
NPM_REGISTRY="${NPM_REGISTRY:-https://registry.npmjs.org}"

OS_RAW="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH_RAW="$(uname -m)"
case "${OS_RAW}" in
  darwin*) PLATFORM="darwin"; NODE_OS="darwin"; NPM_OS="darwin" ;;
  linux*)  PLATFORM="linux";  NODE_OS="linux";  NPM_OS="linux" ;;
  *) echo "Unsupported OS: ${OS_RAW}" >&2; exit 1 ;;
esac
case "${ARCH_RAW}" in
  x86_64|amd64) ARCH="amd64"; NODE_ARCH="x64"; TRIPLE_ARCH="x86_64" ;;
  arm64|aarch64) ARCH="arm64"; NODE_ARCH="arm64"; TRIPLE_ARCH="aarch64" ;;
  *) echo "Unsupported arch: ${ARCH_RAW}" >&2; exit 1 ;;
esac
PLATFORM_TAG="${NPM_OS}-${NODE_ARCH}"
if [[ "${PLATFORM}" == "darwin" ]]; then
  RUST_TRIPLE="${TRIPLE_ARCH}-apple-darwin"
else
  RUST_TRIPLE="${TRIPLE_ARCH}-unknown-linux-musl"
fi

mkdir -p "${OUTPUT_DIR}/node/bin" "${OUTPUT_DIR}/cc-switch"
OUTPUT_DIR="$(cd "${OUTPUT_DIR}" && pwd)"

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

file_size() {
  wc -c < "$1" | tr -d ' '
}

fetch_platform_tgz() {
  local url="$1"
  local dest="$2"
  rm -rf "${dest}"
  mkdir -p "${dest}"
  local tmp
  tmp="$(mktemp)"
  curl -fSL --retry 3 "${url}" -o "${tmp}"
  tar -xzf "${tmp}" -C "${dest}" --strip-components=1
  rm -f "${tmp}"
}

echo "[R0 1/5] Preparing portable Node.js runtime..."
BUNDLED_NODE="${OUTPUT_DIR}/node/bin/node"
if [[ "${DOWNLOAD_NODE:-0}" != "1" ]] && command -v node >/dev/null 2>&1; then
  cp -f "$(command -v node)" "${BUNDLED_NODE}"
  chmod +x "${BUNDLED_NODE}"
else
  TAR_URL="https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-${NODE_OS}-${NODE_ARCH}.tar.gz"
  TMP_TAR="$(mktemp)"
  curl -fSL --retry 3 "${TAR_URL}" -o "${TMP_TAR}"
  tar -xzf "${TMP_TAR}" -C "${OUTPUT_DIR}/node" --strip-components=1 "node-v${NODE_VERSION}-${NODE_OS}-${NODE_ARCH}/bin/node"
  rm -f "${TMP_TAR}"
  chmod +x "${BUNDLED_NODE}"
fi
NODE_VER="$("${BUNDLED_NODE}" --version | sed 's/^v//')"

echo "[R0 2/5] Bundling @anthropic-ai/claude-code@${CLAUDE_VERSION}..."
CLAUDE_TGZ="$(npm view "@anthropic-ai/claude-code@${CLAUDE_VERSION}" dist.tarball --registry "${NPM_REGISTRY}")"
CLAUDE_VER="$(npm view "@anthropic-ai/claude-code@${CLAUDE_VERSION}" version --registry "${NPM_REGISTRY}")"
fetch_platform_tgz "${CLAUDE_TGZ}" "${OUTPUT_DIR}/claude-cli"
if [[ -f "${OUTPUT_DIR}/claude-cli/cli.js" ]]; then
  CLAUDE_ENTRY="${OUTPUT_DIR}/claude-cli/cli.js"
  CLAUDE_RUNNER="node"
else
  CLAUDE_PKG="@anthropic-ai/claude-code-${PLATFORM_TAG}"
  CLAUDE_TGZ="$(npm view "${CLAUDE_PKG}@${CLAUDE_VER}" dist.tarball --registry "${NPM_REGISTRY}")"
  fetch_platform_tgz "${CLAUDE_TGZ}" "${OUTPUT_DIR}/claude-cli"
  CLAUDE_ENTRY="$(find "${OUTPUT_DIR}/claude-cli" -type f -name "claude" -size +1024k | head -n 1)"
  chmod +x "${CLAUDE_ENTRY}"
  CLAUDE_RUNNER=""
fi

echo "[R0 3/5] Bundling @openai/codex@${CODEX_VERSION}..."
CODEX_VER="$(npm view "@openai/codex@${CODEX_VERSION}" version --registry "${NPM_REGISTRY}")"
CODEX_HAS_OPT="$(npm view "@openai/codex@${CODEX_VERSION}" "optionalDependencies.@openai/codex-${PLATFORM_TAG}" --registry "${NPM_REGISTRY}" 2>/dev/null || true)"
if [[ -n "${CODEX_HAS_OPT}" ]]; then
  CODEX_TGZ="$(npm view "@openai/codex@${CODEX_VER}-${PLATFORM_TAG}" dist.tarball --registry "${NPM_REGISTRY}")"
else
  CODEX_TGZ="$(npm view "@openai/codex@${CODEX_VER}" dist.tarball --registry "${NPM_REGISTRY}")"
fi
fetch_platform_tgz "${CODEX_TGZ}" "${OUTPUT_DIR}/codex-cli"
if [[ -d "${OUTPUT_DIR}/codex-cli/vendor" ]]; then
  find "${OUTPUT_DIR}/codex-cli/vendor" -mindepth 1 -maxdepth 1 -type d ! -name "${RUST_TRIPLE}" -exec rm -rf {} +
fi
CODEX_ENTRY="$(find "${OUTPUT_DIR}/codex-cli" -type f -name "codex" -size +1024k | head -n 1 || true)"
if [[ -n "${CODEX_ENTRY}" ]]; then
  chmod +x "${CODEX_ENTRY}"
  CODEX_RUNNER=""
else
  CODEX_ENTRY="${OUTPUT_DIR}/codex-cli/bin/codex.js"
  CODEX_RUNNER="node"
fi

echo "[R0 4/5] Building bundled cc-switch CLI..."
CCSWITCH_BIN="${OUTPUT_DIR}/cc-switch/cc-switch"
(cd "${REPO_ROOT}" && go build -trimpath -ldflags="-s -w" -o "${CCSWITCH_BIN}" ./cmd/cc-switch)
chmod +x "${CCSWITCH_BIN}"

rel_path() { echo "${1#${OUTPUT_DIR}/}"; }

echo "[R0 5/5] Writing runtime/manifest.json..."
cat > "${OUTPUT_DIR}/manifest.json" <<EOF
{
  "schemaVersion": 1,
  "generatedAt": "$(date -u +"%Y-%m-%dT%H:%M:%SZ")",
  "platform": "${PLATFORM}",
  "arch": "${ARCH}",
  "components": {
    "node": {
      "id": "node",
      "version": "${NODE_VER}",
      "entry": "$(rel_path "${BUNDLED_NODE}")",
      "sha256": "$(sha256_file "${BUNDLED_NODE}")",
      "bytes": $(file_size "${BUNDLED_NODE}"),
      "packageName": "nodejs"
    },
    "claude-cli": {
      "id": "claude-cli",
      "version": "${CLAUDE_VER}",
      "entry": "$(rel_path "${CLAUDE_ENTRY}")",
      "runner": "${CLAUDE_RUNNER}",
      "sha256": "$(sha256_file "${CLAUDE_ENTRY}")",
      "bytes": $(file_size "${CLAUDE_ENTRY}"),
      "packageName": "@anthropic-ai/claude-code"
    },
    "codex-cli": {
      "id": "codex-cli",
      "version": "${CODEX_VER}",
      "entry": "$(rel_path "${CODEX_ENTRY}")",
      "runner": "${CODEX_RUNNER}",
      "sha256": "$(sha256_file "${CODEX_ENTRY}")",
      "bytes": $(file_size "${CODEX_ENTRY}"),
      "packageName": "@openai/codex"
    },
    "cc-switch": {
      "id": "cc-switch",
      "version": "1.2.0",
      "entry": "$(rel_path "${CCSWITCH_BIN}")",
      "sha256": "$(sha256_file "${CCSWITCH_BIN}")",
      "bytes": $(file_size "${CCSWITCH_BIN}"),
      "packageName": "provena-cc-switch"
    }
  }
}
EOF
echo "Done! Manifest written to ${OUTPUT_DIR}/manifest.json"
