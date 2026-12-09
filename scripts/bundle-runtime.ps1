# Provena R0 Batteries-Included Runtime Bundler (Windows PowerShell)
# Stages portable Node.js LTS, Claude Code CLI, Codex CLI, and CC-Switch into .\.provena\runtime\
# and initializes isolated .\.provena\{cc-switch,homes,runs} with SHA-256 locked manifest.json.
[CmdletBinding()]
param(
  [string]$RuntimeDir = "",
  [switch]$InstallNpmClaude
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

$Components = [ordered]@{}

# 1. Node.js
$NodeCmd = if ($env:PROVENA_BUNDLE_NODE_BIN) { $env:PROVENA_BUNDLE_NODE_BIN } else { (Get-Command node -ErrorAction SilentlyContinue | Select-Object -First 1).Source }
if ($NodeCmd -and (Test-Path -LiteralPath $NodeCmd)) {
  Copy-Item -Force -LiteralPath $NodeCmd -Destination (Join-Path $RuntimeDir "node\node.exe")
  $NodeVer = (& (Join-Path $RuntimeDir "node\node.exe") --version 2>$null).Trim().TrimStart("v")
  Add-ManifestEntry $Components "node" "node/node.exe" $NodeVer
}

# 2. Claude Code CLI
$ClaudeCmd = if ($env:PROVENA_BUNDLE_CLAUDE_BIN) { $env:PROVENA_BUNDLE_CLAUDE_BIN } else { (Get-Command claude -ErrorAction SilentlyContinue | Select-Object -First 1).Source }
if ($ClaudeCmd -and (Test-Path -LiteralPath $ClaudeCmd) -and $ClaudeCmd.EndsWith(".exe")) {
  Copy-Item -Force -LiteralPath $ClaudeCmd -Destination (Join-Path $RuntimeDir "claude-cli\claude.exe")
  $ClaudeVer = (& $ClaudeCmd --version 2>$null | Select-Object -First 1)
  Add-ManifestEntry $Components "claude-cli" "claude-cli/claude.exe" ($ClaudeVer -as [string])
} elseif ($InstallNpmClaude -and (Get-Command npm -ErrorAction SilentlyContinue)) {
  & npm --prefix (Join-Path $RuntimeDir "claude-cli") install --no-audit --no-fund "@anthropic-ai/claude-code@latest"
  Add-ManifestEntry $Components "claude-cli" "claude-cli/node_modules/@anthropic-ai/claude-code/cli.js" "latest"
}

# 3. Codex CLI
$CodexCmd = if ($env:PROVENA_BUNDLE_CODEX_BIN) { $env:PROVENA_BUNDLE_CODEX_BIN } else { (Get-Command codex -ErrorAction SilentlyContinue | Select-Object -First 1).Source }
if ($CodexCmd -and (Test-Path -LiteralPath $CodexCmd)) {
  Copy-Item -Force -LiteralPath $CodexCmd -Destination (Join-Path $RuntimeDir "codex-cli\codex.exe")
  $CodexVer = (& (Join-Path $RuntimeDir "codex-cli\codex.exe") --version 2>$null | Select-Object -First 1)
  Add-ManifestEntry $Components "codex-cli" "codex-cli/codex.exe" ($CodexVer -as [string])
}

# 4. Optional CC-Switch CLI
$CCSwitchCmd = if ($env:PROVENA_BUNDLE_CCSWITCH_BIN) { $env:PROVENA_BUNDLE_CCSWITCH_BIN } else { (Get-Command cc-switch -ErrorAction SilentlyContinue | Select-Object -First 1).Source }
if ($CCSwitchCmd -and (Test-Path -LiteralPath $CCSwitchCmd)) {
  Copy-Item -Force -LiteralPath $CCSwitchCmd -Destination (Join-Path $RuntimeDir "cc-switch\cc-switch.exe")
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
Write-Host "[R0] Wrote $ManifestPath with $($Components.Count) bundled component(s)."
