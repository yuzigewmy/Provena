param(
    [string]$OutputDir = "",
    [string]$NodeVersion = "22.20.0",
    [string]$ClaudeVersion = "2.0.76",
    [string]$CodexVersion = "0.46.0",
    [string]$NpmRegistry = "https://registry.npmmirror.com",
    [switch]$DownloadNode
)

$ErrorActionPreference = "Stop"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $OutputDir = Join-Path $RepoRoot "runtime"
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $localGo = Join-Path $HOME ".local\go\bin"
    if (Test-Path (Join-Path $localGo "go.exe")) {
        $env:Path = "$localGo;$env:Path"
    }
}

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$nodeArch = if ($arch -eq "arm64") { "arm64" } else { "x64" }
$platformTag = "win32-$nodeArch"
$rustTriple = if ($arch -eq "arm64") { "aarch64-pc-windows-msvc" } else { "x86_64-pc-windows-msvc" }
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)

New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
$OutputDir = (Resolve-Path $OutputDir).Path

Add-Type -AssemblyName System.Net.Http
Add-Type -ReferencedAssemblies "System.Net.Http" -TypeDefinition @"
using System;
using System.IO;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Threading;
using System.Threading.Tasks;

public static class FastRangeDownloader {
    public static void Download(string url, string outputPath, int concurrency, bool bypassProxy) {
        ServicePointManager.SecurityProtocol = SecurityProtocolType.Tls12;
        ServicePointManager.DefaultConnectionLimit = Math.Max(128, concurrency * 4);
        ServicePointManager.Expect100Continue = false;

        var handler = new HttpClientHandler {
            AllowAutoRedirect = true,
            UseProxy = !bypassProxy
        };
        using (var client = new HttpClient(handler)) {
            client.Timeout = TimeSpan.FromMinutes(10);
            long totalBytes = -1;
            string finalUrl = url;
            using (var probe = new HttpRequestMessage(HttpMethod.Get, url)) {
                probe.Headers.Range = new RangeHeaderValue(0, 0);
                using (var resp = client.SendAsync(probe, HttpCompletionOption.ResponseHeadersRead).GetAwaiter().GetResult()) {
                    resp.EnsureSuccessStatusCode();
                    finalUrl = resp.RequestMessage.RequestUri.ToString();
                    var sp = ServicePointManager.FindServicePoint(resp.RequestMessage.RequestUri);
                    if (sp != null) sp.ConnectionLimit = Math.Max(128, concurrency * 4);
                    if (resp.StatusCode == HttpStatusCode.PartialContent && resp.Content.Headers.ContentRange != null && resp.Content.Headers.ContentRange.Length.HasValue) {
                        totalBytes = resp.Content.Headers.ContentRange.Length.Value;
                    }
                }
            }
            if (totalBytes <= 512 * 1024 || concurrency <= 1) {
                using (var resp = client.GetAsync(finalUrl, HttpCompletionOption.ResponseHeadersRead).GetAwaiter().GetResult()) {
                    resp.EnsureSuccessStatusCode();
                    using (var fs = new FileStream(outputPath, FileMode.Create, FileAccess.Write, FileShare.None)) {
                        resp.Content.CopyToAsync(fs).GetAwaiter().GetResult();
                    }
                }
                return;
            }
            using (var prealloc = new FileStream(outputPath, FileMode.Create, FileAccess.Write, FileShare.ReadWrite)) {
                prealloc.SetLength(totalBytes);
            }
            long chunkSize = (totalBytes + concurrency - 1) / concurrency;
            long completedChunks = 0;
            var tasks = new Task[concurrency];
            for (int i = 0; i < concurrency; i++) {
                long start = i * chunkSize;
                long end = Math.Min(totalBytes - 1, start + chunkSize - 1);
                if (start > end) {
                    tasks[i] = Task.CompletedTask;
                    continue;
                }
                tasks[i] = Task.Run(async () => {
                    for (int attempt = 0; attempt < 4; attempt++) {
                        try {
                            using (var req = new HttpRequestMessage(HttpMethod.Get, finalUrl)) {
                                req.Headers.Range = new RangeHeaderValue(start, end);
                                using (var resp = await client.SendAsync(req, HttpCompletionOption.ResponseHeadersRead)) {
                                    resp.EnsureSuccessStatusCode();
                                    using (var stream = await resp.Content.ReadAsStreamAsync())
                                    using (var fs = new FileStream(outputPath, FileMode.Open, FileAccess.Write, FileShare.ReadWrite, 65536)) {
                                        fs.Seek(start, SeekOrigin.Begin);
                                        byte[] buf = new byte[65536];
                                        long remaining = end - start + 1;
                                        while (remaining > 0) {
                                            int toRead = (int)Math.Min(buf.Length, remaining);
                                            int read = await stream.ReadAsync(buf, 0, toRead);
                                            if (read <= 0) throw new EndOfStreamException();
                                            await fs.WriteAsync(buf, 0, read);
                                            remaining -= read;
                                        }
                                    }
                                }
                            }
                            long done = Interlocked.Increment(ref completedChunks);
                            if (done % 8 == 0 || done == concurrency) {
                                Console.WriteLine(string.Format("     [{0}/{1} chunks complete]", done, concurrency));
                            }
                            return;
                        } catch {
                            if (attempt == 3) throw;
                        }
                        await Task.Delay(400 * (attempt + 1));
                    }
                });
            }
            Task.WaitAll(tasks);
        }
    }
}
"@

function Get-FileDigestAndSize([string]$FilePath) {
    $item = Get-Item -LiteralPath $FilePath
    $hash = (Get-FileHash -LiteralPath $FilePath -Algorithm SHA256).Hash.ToLowerInvariant()
    return @{
        sha256 = $hash
        bytes  = [int64]$item.Length
    }
}

function Get-RelativeRuntimePath([string]$FullPath) {
    $rel = $FullPath.Substring($OutputDir.Length).TrimStart('\', '/')
    return ($rel -replace '\\', '/')
}

function Get-NpmPackageMeta([string]$Spec) {
    $regArgs = @("view", $Spec, "version", "dist.tarball", "optionalDependencies", "--json")
    if (-not [string]::IsNullOrWhiteSpace($NpmRegistry)) {
        $regArgs += @("--registry", $NpmRegistry)
    }
    $raw = (& npm.cmd @regArgs | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($raw)) {
        throw "Failed to query npm metadata for $Spec"
    }
    return ($raw | ConvertFrom-Json)
}

function Install-PlatformTarball([string]$TarballUrl, [string]$DestDir) {
    if (Test-Path $DestDir) {
        Remove-Item -Recurse -Force $DestDir
    }
    New-Item -ItemType Directory -Force -Path $DestDir | Out-Null
    $tmpTgz = Join-Path ([System.IO.Path]::GetTempPath()) ("provena-pkg-" + [Guid]::NewGuid().ToString("N") + ".tgz")
    $bypass = $TarballUrl -match "npmmirror\.com"
    try {
        Write-Host "  -> Downloading (32 parallel streams, direct=$bypass) $TarballUrl ..."
        [FastRangeDownloader]::Download($TarballUrl, $tmpTgz, 32, $bypass)
        & tar.exe -xzf $tmpTgz -C $DestDir --strip-components=1
        if ($LASTEXITCODE -ne 0) {
            throw "tar extraction failed for $tmpTgz"
        }
    } finally {
        Remove-Item -Force $tmpTgz -ErrorAction SilentlyContinue
    }
}

Write-Host "[R0 1/5] Preparing portable Node.js runtime..."
$nodeDir = Join-Path $OutputDir "node"
New-Item -ItemType Directory -Force -Path $nodeDir | Out-Null
$bundledNodeExe = Join-Path $nodeDir "node.exe"

$hostNode = Get-Command node -ErrorAction SilentlyContinue
if (-not $DownloadNode -and $hostNode -and (Test-Path $hostNode.Source)) {
    Copy-Item -LiteralPath $hostNode.Source -Destination $bundledNodeExe -Force
} else {
    $zipUrl = "https://nodejs.org/dist/v$NodeVersion/node-v$NodeVersion-win-$nodeArch.zip"
    $tmpZip = Join-Path ([System.IO.Path]::GetTempPath()) "provena-node-$NodeVersion.zip"
    $tmpExtract = Join-Path ([System.IO.Path]::GetTempPath()) "provena-node-extract-$PID"
    [FastRangeDownloader]::Download($zipUrl, $tmpZip, 16, $false)
    if (Test-Path $tmpExtract) { Remove-Item -Recurse -Force $tmpExtract }
    Expand-Archive -LiteralPath $tmpZip -DestinationPath $tmpExtract -Force
    $extractedExe = Get-ChildItem -Path $tmpExtract -Recurse -Filter "node.exe" | Select-Object -First 1
    if (-not $extractedExe) { throw "Failed to locate node.exe in downloaded archive" }
    Copy-Item -LiteralPath $extractedExe.FullName -Destination $bundledNodeExe -Force
    Remove-Item -Force $tmpZip -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $tmpExtract -ErrorAction SilentlyContinue
}
$resolvedNodeVer = ((& $bundledNodeExe --version).Trim() -replace '^v', '')
Write-Host "  -> node ready: v$resolvedNodeVer"

Write-Host "[R0 2/5] Bundling @anthropic-ai/claude-code@$ClaudeVersion..."
$claudeMeta = Get-NpmPackageMeta "@anthropic-ai/claude-code@$ClaudeVersion"
$claudeVer = [string]$claudeMeta.version
$claudeDir = Join-Path $OutputDir "claude-cli"
$claudeRunner = ""
$claudeEntryFull = ""

if ($claudeMeta.optionalDependencies -and $claudeMeta.optionalDependencies."@anthropic-ai/claude-code-$platformTag") {
    $platInfo = Get-NpmPackageMeta "@anthropic-ai/claude-code-$platformTag@$claudeVer"
    Install-PlatformTarball -TarballUrl ([string]$platInfo.'dist.tarball') -DestDir $claudeDir
    $claudeBin = Get-ChildItem -Path $claudeDir -Recurse -Filter "claude.exe" | Where-Object { $_.Length -gt 1048576 } | Select-Object -First 1
    if (-not $claudeBin) { throw "claude.exe not found in extracted package" }
    $claudeEntryFull = $claudeBin.FullName
} else {
    Install-PlatformTarball -TarballUrl ([string]$claudeMeta.'dist.tarball') -DestDir $claudeDir
    $cliJs = Join-Path $claudeDir "cli.js"
    if (-not (Test-Path $cliJs)) { throw "cli.js not found in extracted @anthropic-ai/claude-code@$claudeVer" }
    $claudeEntryFull = $cliJs
    $claudeRunner = "node"
}
Write-Host "  -> claude-cli ready: v$claudeVer ($(Get-RelativeRuntimePath $claudeEntryFull))"

Write-Host "[R0 3/5] Bundling @openai/codex@$CodexVersion ($platformTag)..."
$codexMeta = Get-NpmPackageMeta "@openai/codex@$CodexVersion"
$codexVer = [string]$codexMeta.version
$codexDir = Join-Path $OutputDir "codex-cli"
$codexTarball = [string]$codexMeta.'dist.tarball'
if ($codexMeta.optionalDependencies -and $codexMeta.optionalDependencies."@openai/codex-$platformTag") {
    $platMeta = Get-NpmPackageMeta "@openai/codex@$codexVer-$platformTag"
    $codexTarball = [string]$platMeta.'dist.tarball'
}
Install-PlatformTarball -TarballUrl $codexTarball -DestDir $codexDir

# Keep only current platform's vendor binary inside runtime/codex-cli to eliminate cross-OS bloat.
$vendorRoot = Join-Path $codexDir "vendor"
if (Test-Path $vendorRoot) {
    Get-ChildItem -Path $vendorRoot -Directory | Where-Object { $_.Name -ne $rustTriple } | ForEach-Object {
        Remove-Item -Recurse -Force $_.FullName
    }
}
$codexBin = Get-ChildItem -Path $codexDir -Recurse -Filter "codex.exe" | Where-Object { $_.Length -gt 1048576 } | Select-Object -First 1
$codexRunner = ""
if ($codexBin) {
    $codexEntryFull = $codexBin.FullName
} else {
    $codexJs = Join-Path $codexDir "bin\codex.js"
    if (-not (Test-Path $codexJs)) { throw "codex binary or bin/codex.js not found in $codexDir" }
    $codexEntryFull = $codexJs
    $codexRunner = "node"
}
Write-Host "  -> codex-cli ready: v$codexVer ($(Get-RelativeRuntimePath $codexEntryFull))"

Write-Host "[R0 4/5] Building bundled cc-switch CLI..."
$ccSwitchDir = Join-Path $OutputDir "cc-switch"
New-Item -ItemType Directory -Force -Path $ccSwitchDir | Out-Null
$ccSwitchExe = Join-Path $ccSwitchDir "cc-switch.exe"
Push-Location $RepoRoot
try {
    & go build -trimpath -ldflags="-s -w" -o $ccSwitchExe ./cmd/cc-switch
    if ($LASTEXITCODE -ne 0) { throw "go build ./cmd/cc-switch failed" }
} finally {
    Pop-Location
}
$ccSwitchVerOut = (& $ccSwitchExe --version).Trim()
$ccSwitchVer = if ($ccSwitchVerOut -match 'v?(\d+\.\d+\.\d+)') { $Matches[1] } else { "1.2.0" }
Write-Host "  -> cc-switch ready: v$ccSwitchVer"

Write-Host "[R0 5/5] Writing runtime/manifest.json with SHA-256 digests..."
$nodeDigest = Get-FileDigestAndSize $bundledNodeExe
$claudeDigest = Get-FileDigestAndSize $claudeEntryFull
$codexDigest = Get-FileDigestAndSize $codexEntryFull
$ccsDigest = Get-FileDigestAndSize $ccSwitchExe

$manifest = [ordered]@{
    schemaVersion = 1
    generatedAt   = [DateTime]::UtcNow.ToString("yyyy-MM-ddTHH:mm:ssZ")
    platform      = "windows"
    arch          = $arch
    components    = [ordered]@{
        "node" = [ordered]@{
            id          = "node"
            version     = $resolvedNodeVer
            entry       = (Get-RelativeRuntimePath $bundledNodeExe)
            sha256      = $nodeDigest.sha256
            bytes       = $nodeDigest.bytes
            packageName = "nodejs"
        }
        "claude-cli" = [ordered]@{
            id          = "claude-cli"
            version     = $claudeVer
            entry       = (Get-RelativeRuntimePath $claudeEntryFull)
            runner      = $claudeRunner
            sha256      = $claudeDigest.sha256
            bytes       = $claudeDigest.bytes
            packageName = "@anthropic-ai/claude-code"
        }
        "codex-cli" = [ordered]@{
            id          = "codex-cli"
            version     = $codexVer
            entry       = (Get-RelativeRuntimePath $codexEntryFull)
            runner      = $codexRunner
            sha256      = $codexDigest.sha256
            bytes       = $codexDigest.bytes
            packageName = "@openai/codex"
        }
        "cc-switch" = [ordered]@{
            id          = "cc-switch"
            version     = $ccSwitchVer
            entry       = (Get-RelativeRuntimePath $ccSwitchExe)
            sha256      = $ccsDigest.sha256
            bytes       = $ccsDigest.bytes
            packageName = "provena-cc-switch"
        }
    }
}

$manifestJson = $manifest | ConvertTo-Json -Depth 6
$manifestPath = Join-Path $OutputDir "manifest.json"
[System.IO.File]::WriteAllText($manifestPath, $manifestJson + "`n", $utf8NoBom)
Write-Host "Done! Manifest written to $manifestPath"
