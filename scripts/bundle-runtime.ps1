# Provena R0 Batteries-Included Isolated Runtime Bundler (Windows PowerShell)
# Independently stages standalone Node.js LTS, native @anthropic-ai/claude-code, and native @openai/codex
# into .\.provena\runtime\ (never relying on host claude/codex installations)
# and writes SHA-256 locked .\.provena\runtime\manifest.json.
[CmdletBinding()]
param(
  [string]$RuntimeDir = ""
)

$ErrorActionPreference = "Stop"
$RootDir = Split-Path -Parent $PSScriptRoot
$ProvenaDir = if ($env:PROVENA_HOME) { $env:PROVENA_HOME } else { Join-Path $RootDir ".provena" }
if ([string]::IsNullOrWhiteSpace($RuntimeDir)) {
  $RuntimeDir = if ($env:PROVENA_RUNTIME_DIR) { $env:PROVENA_RUNTIME_DIR } else { Join-Path $ProvenaDir "runtime" }
}

foreach ($sub in @("node", "claude-cli", "codex-cli", "cc-switch")) {
  New-Item -ItemType Directory -Force -Path (Join-Path $RuntimeDir $sub) | Out-Null
}
foreach ($iso in @("cc-switch", "homes\claude", "homes\codex", "homes\cc-switch", "runs")) {
  New-Item -ItemType Directory -Force -Path (Join-Path $ProvenaDir $iso) | Out-Null
}

$StageTmp = Join-Path ([System.IO.Path]::GetTempPath()) ("provena-bundle-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $StageTmp | Out-Null

function Add-ManifestEntry($Components, $Id, $RelPath, $Version) {
  $FullPath = Join-Path $RuntimeDir $RelPath
  if (Test-Path -LiteralPath $FullPath -PathType Leaf) {
    $Hash = (Get-FileHash -LiteralPath $FullPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $Size = (Get-Item -LiteralPath $FullPath).Length
    $Components[$Id] = [ordered]@{
      id      = $Id
      version = $Version
      relPath = ($RelPath -replace "\\", "/")
      sha256  = $Hash
      size    = $Size
    }
  }
}

try {
  $Components = [ordered]@{}

  # 1. Standalone Node.js binary (resolve process.execPath to avoid shims)
  $NodeCmd = if ($env:PROVENA_BUNDLE_NODE_BIN) { $env:PROVENA_BUNDLE_NODE_BIN } else { (& node -p "process.execPath" 2>$null).Trim() }
  if (-not $NodeCmd -or -not (Test-Path -LiteralPath $NodeCmd)) {
    throw "Node.js not found; install Node LTS or set PROVENA_BUNDLE_NODE_BIN."
  }
  $BundledNode = Join-Path $RuntimeDir "node\node.exe"
  Copy-Item -Force -LiteralPath $NodeCmd -Destination $BundledNode
  $NodeVer = (& $BundledNode --version 2>$null).Trim().TrimStart("v")
  Add-ManifestEntry $Components "node" "node/node.exe" $NodeVer

  # 2. Independent @anthropic-ai/claude-code (native binary preferred)
  if ($env:PROVENA_BUNDLE_CLAUDE_BIN -and (Test-Path -LiteralPath $env:PROVENA_BUNDLE_CLAUDE_BIN)) {
    Copy-Item -Force -LiteralPath $env:PROVENA_BUNDLE_CLAUDE_BIN -Destination (Join-Path $RuntimeDir "claude-cli\claude.exe")
    $ClaudeVer = (& (Join-Path $RuntimeDir "claude-cli\claude.exe") --version 2>$null | Select-Object -First 1)
    Add-ManifestEntry $Components "claude-cli" "claude-cli/claude.exe" ($ClaudeVer -as [string])
  } else {
    $ClaudeStage = Join-Path $StageTmp "claude"
    New-Item -ItemType Directory -Force -Path $ClaudeStage | Out-Null
    $ClaudeVerReq = if ($env:CLAUDE_CODE_VERSION) { $env:CLAUDE_CODE_VERSION } else { "latest" }
    & npm --prefix $ClaudeStage install --no-audit --no-fund --ignore-scripts "@anthropic-ai/claude-code@$ClaudeVerReq"
    $NativeClaude = Get-ChildItem -Path (Join-Path $ClaudeStage "node_modules\@anthropic-ai") -Recurse -Filter "claude.exe" -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($NativeClaude) {
      Copy-Item -Force -LiteralPath $NativeClaude.FullName -Destination (Join-Path $RuntimeDir "claude-cli\claude.exe")
      $ClaudeVer = (& (Join-Path $RuntimeDir "claude-cli\claude.exe") --version 2>$null | Select-Object -First 1)
      Add-ManifestEntry $Components "claude-cli" "claude-cli/claude.exe" ($ClaudeVer -as [string])
    } else {
      Copy-Item -Recurse -Force -Path (Join-Path $ClaudeStage "*") -Destination (Join-Path $RuntimeDir "claude-cli")
      $ClaudeJs = Join-Path $RuntimeDir "claude-cli\node_modules\@anthropic-ai\claude-code\cli.js"
      $ClaudeVer = (& $BundledNode $ClaudeJs --version 2>$null | Select-Object -First 1)
      Add-ManifestEntry $Components "claude-cli" "claude-cli/node_modules/@anthropic-ai/claude-code/cli.js" ($ClaudeVer -as [string])
    }
  }

  # 3. Independent @openai/codex (native binary preferred)
  if ($env:PROVENA_BUNDLE_CODEX_BIN -and (Test-Path -LiteralPath $env:PROVENA_BUNDLE_CODEX_BIN)) {
    Copy-Item -Force -LiteralPath $env:PROVENA_BUNDLE_CODEX_BIN -Destination (Join-Path $RuntimeDir "codex-cli\codex.exe")
    $CodexVer = (& (Join-Path $RuntimeDir "codex-cli\codex.exe") --version 2>$null | Select-Object -First 1)
    Add-ManifestEntry $Components "codex-cli" "codex-cli/codex.exe" ($CodexVer -as [string])
  } else {
    $CodexStage = Join-Path $StageTmp "codex"
    New-Item -ItemType Directory -Force -Path $CodexStage | Out-Null
    $CodexVerReq = if ($env:CODEX_CLI_VERSION) { $env:CODEX_CLI_VERSION } else { "latest" }
    & npm --prefix $CodexStage install --no-audit --no-fund --ignore-scripts "@openai/codex@$CodexVerReq"
    $NativeCodex = Get-ChildItem -Path (Join-Path $CodexStage "node_modules\@openai") -Recurse -Filter "codex.exe" -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($NativeCodex) {
      $VendorDir = Split-Path -Parent (Split-Path -Parent $NativeCodex.FullName)
      $CodexBinDir = Join-Path $RuntimeDir "codex-cli\bin"
      New-Item -ItemType Directory -Force -Path $CodexBinDir | Out-Null
      Copy-Item -Force -LiteralPath $NativeCodex.FullName -Destination (Join-Path $CodexBinDir "codex.exe")
      $ModeHost = Join-Path $VendorDir "bin\codex-code-mode-host.exe"
      if (Test-Path -LiteralPath $ModeHost) { Copy-Item -Force -LiteralPath $ModeHost -Destination (Join-Path $CodexBinDir "codex-code-mode-host.exe") }
      $CodexPathDir = Join-Path $VendorDir "codex-path"
      if (Test-Path -LiteralPath $CodexPathDir) { Copy-Item -Recurse -Force -LiteralPath $CodexPathDir -Destination (Join-Path $RuntimeDir "codex-cli\codex-path") }
      $CodexPkg = Join-Path $VendorDir "codex-package.json"
      if (Test-Path -LiteralPath $CodexPkg) { Copy-Item -Force -LiteralPath $CodexPkg -Destination (Join-Path $RuntimeDir "codex-cli\codex-package.json") }
      $CodexVer = (& (Join-Path $CodexBinDir "codex.exe") --version 2>$null | Select-Object -First 1)
      Add-ManifestEntry $Components "codex-cli" "codex-cli/bin/codex.exe" ($CodexVer -as [string])
    } else {
      Copy-Item -Recurse -Force -Path (Join-Path $CodexStage "*") -Destination (Join-Path $RuntimeDir "codex-cli")
      $CodexJs = Join-Path $RuntimeDir "codex-cli\node_modules\@openai\codex\bin\codex.js"
      $CodexVer = (& $BundledNode $CodexJs --version 2>$null | Select-Object -First 1)
      Add-ManifestEntry $Components "codex-cli" "codex-cli/node_modules/@openai/codex/bin/codex.js" ($CodexVer -as [string])
    }
  }

  # 4. Optional external CC-Switch CLI (Provena embeds native Go SQLite CC-Switch in .provena/cc-switch/)
  if ($env:PROVENA_BUNDLE_CCSWITCH_BIN -and (Test-Path -LiteralPath $env:PROVENA_BUNDLE_CCSWITCH_BIN)) {
    Copy-Item -Force -LiteralPath $env:PROVENA_BUNDLE_CCSWITCH_BIN -Destination (Join-Path $RuntimeDir "cc-switch\cc-switch.exe")
    $CCVer = (& (Join-Path $RuntimeDir "cc-switch\cc-switch.exe") --version 2>$null | Select-Object -First 1)
    Add-ManifestEntry $Components "cc-switch" "cc-switch/cc-switch.exe" ($CCVer -as [string])
  }

  $Arch = if ([Environment]::Is64BitOperatingSystem) { "amd64" } else { "386" }
  $Manifest = [ordered]@{
    schemaVersion = 1
    platform      = "windows"
    arch          = $Arch
    generatedAt   = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    components    = $Components
  }
  $ManifestPath = Join-Path $RuntimeDir "manifest.json"
  $Manifest | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $ManifestPath -Encoding UTF8
  Write-Host "[R0] Wrote $ManifestPath with $($Components.Count) SHA-256 locked component(s)."
} finally {
  Remove-Item -Recurse -Force -LiteralPath $StageTmp -ErrorAction SilentlyContinue
}
