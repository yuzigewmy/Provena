#!/usr/bin/env bash
# Provena R0 Batteries-Included Runtime Bundler (macOS / Linux)
# Stages portable Node.js LTS, Claude Code CLI, Codex CLI, and CC-Switch into ./.provena/runtime/
# and initializes isolated ./.provena/{cc-switch,homes,runs} with SHA-256 locked manifest.json.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROVENA_DIR="${PROVENA_HOME:-$ROOT_DIR/.provena}"
RUNTIME_DIR="${PROVENA_RUNTIME_DIR:-$PROVENA_DIR/runtime}"
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) ARCH="$ARCH_RAW" ;;
esac

mkdir -p "$RUNTIME_DIR/node/bin" "$RUNTIME_DIR/claude-cli" "$RUNTIME_DIR/codex-cli" "$RUNTIME_DIR/cc-switch"
mkdir -p -m 700 "$PROVENA_DIR/cc-switch" "$PROVENA_DIR/homes/claude" "$PROVENA_DIR/homes/codex" "$PROVENA_DIR/homes/cc-switch" "$PROVENA_DIR/runs"

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

file_size() {
  wc -c < "$1" | tr -d '[:space:]'
}

echo "[R0] Staging Provena bundled runtime in $RUNTIME_DIR ($OS/$ARCH)..."

# 1. Portable Node binary
NODE_SRC="${PROVENA_BUNDLE_NODE_BIN:-$(command -v node || true)}"
NODE_REL=""
NODE_VER=""
if [[ -n "$NODE_SRC" && -x "$NODE_SRC" ]]; then
  cp -f "$NODE_SRC" "$RUNTIME_DIR/node/bin/node"
  chmod +x "$RUNTIME_DIR/node/bin/node"
  NODE_REL="node/bin/node"
  NODE_VER="$("$RUNTIME_DIR/node/bin/node" --version 2>/dev/null | tr -d 'v' || true)"
  echo "  [ok] node -> $NODE_REL ($NODE_VER)"
else
  echo "  [warn] node binary not found; set PROVENA_BUNDLE_NODE_BIN to bundle portable Node LTS."
fi

# 2. Claude Code CLI (native binary or npm package)
CLAUDE_SRC="${PROVENA_BUNDLE_CLAUDE_BIN:-$(command -v claude || true)}"
CLAUDE_REL=""
CLAUDE_VER=""
if [[ -n "$CLAUDE_SRC" && -e "$CLAUDE_SRC" ]]; then
  REAL_CLAUDE="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$CLAUDE_SRC")"
  if [[ "$REAL_CLAUDE" == *.js ]]; then
    cp -Rf "$(dirname "$REAL_CLAUDE")/." "$RUNTIME_DIR/claude-cli/"
    CLAUDE_REL="claude-cli/$(basename "$REAL_CLAUDE")"
  else
    cp -f "$REAL_CLAUDE" "$RUNTIME_DIR/claude-cli/claude"
    chmod +x "$RUNTIME_DIR/claude-cli/claude"
    CLAUDE_REL="claude-cli/claude"
  fi
  CLAUDE_VER="$("$CLAUDE_SRC" --version 2>/dev/null | head -n1 || true)"
  echo "  [ok] claude-cli -> $CLAUDE_REL ($CLAUDE_VER)"
elif [[ "${PROVENA_BUNDLE_INSTALL_NPM:-0}" == "1" ]] && command -v npm >/dev/null 2>&1; then
  npm --prefix "$RUNTIME_DIR/claude-cli" install --no-audit --no-fund "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION:-latest}"
  if [[ -f "$RUNTIME_DIR/claude-cli/node_modules/@anthropic-ai/claude-code/cli.js" ]]; then
    CLAUDE_REL="claude-cli/node_modules/@anthropic-ai/claude-code/cli.js"
    CLAUDE_VER="${CLAUDE_CODE_VERSION:-latest}"
    echo "  [ok] claude-cli installed via npm -> $CLAUDE_REL"
  fi
else
  echo "  [warn] claude CLI not found locally; pass PROVENA_BUNDLE_INSTALL_NPM=1 or PROVENA_BUNDLE_CLAUDE_BIN."
fi

# 3. Codex CLI native binary
CODEX_SRC="${PROVENA_BUNDLE_CODEX_BIN:-$(command -v codex || true)}"
CODEX_REL=""
CODEX_VER=""
if [[ -n "$CODEX_SRC" && -e "$CODEX_SRC" ]]; then
  REAL_CODEX="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$CODEX_SRC")"
  cp -f "$REAL_CODEX" "$RUNTIME_DIR/codex-cli/codex"
  chmod +x "$RUNTIME_DIR/codex-cli/codex"
  CODEX_REL="codex-cli/codex"
  CODEX_VER="$("$RUNTIME_DIR/codex-cli/codex" --version 2>/dev/null | head -n1 || true)"
  echo "  [ok] codex-cli -> $CODEX_REL ($CODEX_VER)"
else
  echo "  [warn] codex binary not found; set PROVENA_BUNDLE_CODEX_BIN to bundle."
fi

# 4. Optional CC-Switch CLI binary (Provena also embeds native Go SQLite CC-Switch control plane)
CCSWITCH_SRC="${PROVENA_BUNDLE_CCSWITCH_BIN:-$(command -v cc-switch || true)}"
CCSWITCH_REL=""
CCSWITCH_VER=""
if [[ -n "$CCSWITCH_SRC" && -e "$CCSWITCH_SRC" ]]; then
  REAL_CC="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$CCSWITCH_SRC")"
  cp -f "$REAL_CC" "$RUNTIME_DIR/cc-switch/cc-switch"
  chmod +x "$RUNTIME_DIR/cc-switch/cc-switch"
  CCSWITCH_REL="cc-switch/cc-switch"
  CCSWITCH_VER="$("$RUNTIME_DIR/cc-switch/cc-switch" --version 2>/dev/null | head -n1 || true)"
  echo "  [ok] cc-switch -> $CCSWITCH_REL ($CCSWITCH_VER)"
else
  echo "  [info] external cc-switch CLI not bundled; Provena's built-in Go CC-Switch SQLite engine will be used."
fi

# 5. Generate SHA-256 locked runtime/manifest.json
python3 - "$RUNTIME_DIR" "$OS" "$ARCH" \
  "$NODE_REL" "$NODE_VER" \
  "$CLAUDE_REL" "$CLAUDE_VER" \
  "$CODEX_REL" "$CODEX_VER" \
  "$CCSWITCH_REL" "$CCSWITCH_VER" <<'PY'
import datetime, hashlib, json, os, sys

rt_dir, platform_name, arch = sys.argv[1], sys.argv[2], sys.argv[3]
pairs = [
    ("node", sys.argv[4], sys.argv[5]),
    ("claude-cli", sys.argv[6], sys.argv[7]),
    ("codex-cli", sys.argv[8], sys.argv[9]),
    ("cc-switch", sys.argv[10], sys.argv[11]),
]
components = {}
for cid, rel, ver in pairs:
    if not rel:
        continue
    full = os.path.join(rt_dir, rel)
    if not os.path.isfile(full):
        continue
    h = hashlib.sha256()
    with open(full, "rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    components[cid] = {
        "id": cid,
        "version": ver.strip(),
        "relPath": rel,
        "sha256": h.hexdigest(),
        "size": os.path.getsize(full),
    }

manifest = {
    "schemaVersion": 1,
    "platform": platform_name,
    "arch": arch,
    "generatedAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "components": components,
}
out_path = os.path.join(rt_dir, "manifest.json")
with open(out_path, "w", encoding="utf-8") as f:
    json.dump(manifest, f, indent=2, ensure_ascii=False)
    f.write("\n")
print(f"[R0] Wrote {out_path} with {len(components)} bundled component(s).")
PY
