#!/usr/bin/env bash
# Provena R0 Batteries-Included Isolated Runtime Bundler (macOS / Linux)
# Independently stages standalone Node.js LTS, native @anthropic-ai/claude-code, and native @openai/codex
# into ./.provena/runtime/ (never relying on or linking against host claude/codex installations)
# and writes SHA-256 locked ./.provena/runtime/manifest.json.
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

STAGE_TMP="$(mktemp -d "${TMPDIR:-/tmp}/provena-bundle-XXXXXX")"
trap 'rm -rf "$STAGE_TMP"' EXIT

echo "[R0] Staging independent Provena runtime into $RUNTIME_DIR ($OS/$ARCH)..."

# 1. Standalone Portable Node binary (resolve real process.execPath to avoid mise/asdf/volta shims!)
NODE_SRC="${PROVENA_BUNDLE_NODE_BIN:-}"
if [[ -z "$NODE_SRC" ]] && command -v node >/dev/null 2>&1; then
  NODE_SRC="$(node -p 'process.execPath' 2>/dev/null || true)"
fi
NODE_REL=""
NODE_VER=""
if [[ -n "$NODE_SRC" && -x "$NODE_SRC" ]]; then
  cp -f "$NODE_SRC" "$RUNTIME_DIR/node/bin/node"
  chmod +x "$RUNTIME_DIR/node/bin/node"
  NODE_REL="node/bin/node"
  NODE_VER="$(env -i PATH=/usr/bin:/bin "$RUNTIME_DIR/node/bin/node" --version 2>/dev/null | tr -d 'v' || true)"
  echo "  [ok] standalone node -> $NODE_REL ($NODE_VER)"
else
  echo "  [error] node runtime not found; install Node LTS or set PROVENA_BUNDLE_NODE_BIN." >&2
  exit 1
fi

# 2. Independent @anthropic-ai/claude-code -> native binary preferred, JS fallback
CLAUDE_REL=""
CLAUDE_VER=""
if [[ -n "${PROVENA_BUNDLE_CLAUDE_BIN:-}" && -e "${PROVENA_BUNDLE_CLAUDE_BIN}" ]]; then
  cp -f "$PROVENA_BUNDLE_CLAUDE_BIN" "$RUNTIME_DIR/claude-cli/claude"
  chmod +x "$RUNTIME_DIR/claude-cli/claude"
  CLAUDE_REL="claude-cli/claude"
else
  echo "  [install] installing independent @anthropic-ai/claude-code@${CLAUDE_CODE_VERSION:-latest} ..."
  mkdir -p "$STAGE_TMP/claude"
  npm --prefix "$STAGE_TMP/claude" install --no-audit --no-fund --ignore-scripts "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION:-latest}"
  NATIVE_CLAUDE="$(find "$STAGE_TMP/claude/node_modules/@anthropic-ai" -maxdepth 3 -type f -name 'claude' 2>/dev/null | head -n1 || true)"
  if [[ -n "$NATIVE_CLAUDE" && -f "$NATIVE_CLAUDE" ]]; then
    rm -rf "$RUNTIME_DIR/claude-cli/node_modules" "$RUNTIME_DIR/claude-cli/package.json" "$RUNTIME_DIR/claude-cli/package-lock.json"
    cp -f "$NATIVE_CLAUDE" "$RUNTIME_DIR/claude-cli/claude"
    chmod +x "$RUNTIME_DIR/claude-cli/claude"
    CLAUDE_REL="claude-cli/claude"
  elif [[ -f "$STAGE_TMP/claude/node_modules/@anthropic-ai/claude-code/cli.js" ]]; then
    rm -rf "$RUNTIME_DIR/claude-cli/node_modules"
    cp -Rf "$STAGE_TMP/claude/." "$RUNTIME_DIR/claude-cli/"
    CLAUDE_REL="claude-cli/node_modules/@anthropic-ai/claude-code/cli.js"
  else
    echo "  [error] failed to locate native claude binary or cli.js after npm install" >&2
    exit 1
  fi
fi
if [[ "$CLAUDE_REL" == *.js ]]; then
  CLAUDE_VER="$(env -i PATH=/usr/bin:/bin HOME="$PROVENA_DIR/homes/claude" CLAUDE_CONFIG_DIR="$PROVENA_DIR/homes/claude" "$RUNTIME_DIR/node/bin/node" "$RUNTIME_DIR/$CLAUDE_REL" --version 2>/dev/null | head -n1 || true)"
else
  CLAUDE_VER="$(env -i PATH=/usr/bin:/bin HOME="$PROVENA_DIR/homes/claude" CLAUDE_CONFIG_DIR="$PROVENA_DIR/homes/claude" "$RUNTIME_DIR/$CLAUDE_REL" --version 2>/dev/null | head -n1 || true)"
fi
echo "  [ok] independent claude-cli -> $CLAUDE_REL ($CLAUDE_VER)"

# 3. Independent @openai/codex -> native binary preferred, JS fallback
CODEX_REL=""
CODEX_VER=""
if [[ -n "${PROVENA_BUNDLE_CODEX_BIN:-}" && -e "${PROVENA_BUNDLE_CODEX_BIN}" ]]; then
  cp -f "$PROVENA_BUNDLE_CODEX_BIN" "$RUNTIME_DIR/codex-cli/codex"
  chmod +x "$RUNTIME_DIR/codex-cli/codex"
  CODEX_REL="codex-cli/codex"
else
  echo "  [install] installing independent @openai/codex@${CODEX_CLI_VERSION:-latest} ..."
  mkdir -p "$STAGE_TMP/codex"
  npm --prefix "$STAGE_TMP/codex" install --no-audit --no-fund --ignore-scripts "@openai/codex@${CODEX_CLI_VERSION:-latest}"
  NATIVE_CODEX="$(find "$STAGE_TMP/codex/node_modules/@openai" -type f -name 'codex' 2>/dev/null | head -n1 || true)"
  if [[ -n "$NATIVE_CODEX" && -f "$NATIVE_CODEX" ]]; then
    # Preserve the full vendor triple layout (bin/codex, bin/codex-code-mode-host, codex-path/rg, codex-package.json)
    # so codex-cli's built-in file/shell tool host starts cleanly without any external dependencies.
    VENDOR_TRIPLE_DIR="$(cd "$(dirname "$NATIVE_CODEX")/.." && pwd)"
    rm -rf "$RUNTIME_DIR/codex-cli"
    mkdir -p "$RUNTIME_DIR/codex-cli/bin"
    cp -f "$NATIVE_CODEX" "$RUNTIME_DIR/codex-cli/bin/codex"
    chmod +x "$RUNTIME_DIR/codex-cli/bin/codex"
    if [[ -f "$VENDOR_TRIPLE_DIR/bin/codex-code-mode-host" ]]; then
      cp -f "$VENDOR_TRIPLE_DIR/bin/codex-code-mode-host" "$RUNTIME_DIR/codex-cli/bin/codex-code-mode-host"
      chmod +x "$RUNTIME_DIR/codex-cli/bin/codex-code-mode-host"
    fi
    if [[ -d "$VENDOR_TRIPLE_DIR/codex-path" ]]; then
      cp -Rf "$VENDOR_TRIPLE_DIR/codex-path" "$RUNTIME_DIR/codex-cli/codex-path"
      chmod +x "$RUNTIME_DIR/codex-cli/codex-path/"* 2>/dev/null || true
    fi
    if [[ -f "$VENDOR_TRIPLE_DIR/codex-package.json" ]]; then
      cp -f "$VENDOR_TRIPLE_DIR/codex-package.json" "$RUNTIME_DIR/codex-cli/codex-package.json"
    fi
    CODEX_REL="codex-cli/bin/codex"
  elif [[ -f "$STAGE_TMP/codex/node_modules/@openai/codex/bin/codex.js" ]]; then
    rm -rf "$RUNTIME_DIR/codex-cli/node_modules"
    cp -Rf "$STAGE_TMP/codex/." "$RUNTIME_DIR/codex-cli/"
    CODEX_REL="codex-cli/node_modules/@openai/codex/bin/codex.js"
  else
    echo "  [error] failed to locate native codex binary or codex.js after npm install" >&2
    exit 1
  fi
fi
if [[ "$CODEX_REL" == *.js ]]; then
  CODEX_VER="$(env -i PATH=/usr/bin:/bin HOME="$PROVENA_DIR/homes/codex" CODEX_HOME="$PROVENA_DIR/homes/codex" "$RUNTIME_DIR/node/bin/node" "$RUNTIME_DIR/$CODEX_REL" --version 2>/dev/null | head -n1 || true)"
else
  CODEX_VER="$(env -i PATH=/usr/bin:/bin HOME="$PROVENA_DIR/homes/codex" CODEX_HOME="$PROVENA_DIR/homes/codex" "$RUNTIME_DIR/$CODEX_REL" --version 2>/dev/null | head -n1 || true)"
fi
echo "  [ok] independent codex-cli -> $CODEX_REL ($CODEX_VER)"

# 4. CC-Switch: Provena embeds a full native Go SQLite CC-Switch engine inside .provena/cc-switch/
CCSWITCH_REL=""
CCSWITCH_VER=""
if [[ -n "${PROVENA_BUNDLE_CCSWITCH_BIN:-}" && -e "${PROVENA_BUNDLE_CCSWITCH_BIN}" ]]; then
  cp -f "$PROVENA_BUNDLE_CCSWITCH_BIN" "$RUNTIME_DIR/cc-switch/cc-switch"
  chmod +x "$RUNTIME_DIR/cc-switch/cc-switch"
  CCSWITCH_REL="cc-switch/cc-switch"
  CCSWITCH_VER="$("$RUNTIME_DIR/cc-switch/cc-switch" --version 2>/dev/null | head -n1 || true)"
  echo "  [ok] cc-switch -> $CCSWITCH_REL ($CCSWITCH_VER)"
else
  echo "  [ok] cc-switch -> Provena built-in Go SQLite control plane (.provena/cc-switch/cc-switch.db)"
fi

# 5. Generate SHA-256 locked .provena/runtime/manifest.json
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
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    components[cid] = {
        "id": cid,
        "version": ver.strip(),
        "relPath": rel.replace("\\", "/"),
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
out = os.path.join(rt_dir, "manifest.json")
with open(out, "w", encoding="utf-8") as f:
    json.dump(manifest, f, indent=2, ensure_ascii=False)
    f.write("\n")
print(f"[R0] Wrote {out} with {len(components)} SHA-256 locked component(s).")
PY
