# Zephyr HiFi Kit Windows server bootstrap.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
#
# Optional, because `irm ... | iex` cannot pass arguments:
#   $env:ZEPHYR_VERSION = '1.21.22'
#   powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
# Or run from a saved copy:
#   powershell -NoProfile -ExecutionPolicy Bypass -File .\install.ps1 -Version 1.21.22 -DryRun
#
# Downloads the published Windows setup.exe from GitHub Releases, verifies it
# against the release SHA256SUMS and runs the existing Inno Setup installer
# (per-user into %LOCALAPPDATA%\Zephyr-HiFi-Kit\server, start-at-sign-in shortcut,
# no Windows service), then starts the server in the foreground via start.ps1.
#
# This file is ASCII-only on purpose: Windows PowerShell 5.1 mis-decodes non-ASCII
# text fetched without a charset header.

$ErrorActionPreference = 'Stop'

& {
    param([object[]]$ScriptArgs)

    $Repo = 'Eyebright/Zephyr-HiFi-Kit'
    $Releases = "https://github.com/$Repo/releases"
    $ApiLatest = "https://api.github.com/repos/$Repo/releases/latest"
    $DefaultPort = 8080

    $RequestedVersion = ''
    $DryRun = $false
    $NoStart = $false

    function Write-Step([string]$Message) { Write-Host "[zephyr-install] $Message" }
    function Fail([string]$Message) { throw "[zephyr-install] error: $Message" }

    function Show-Usage {
        Write-Host @'
Usage:
  powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
  $env:ZEPHYR_VERSION = '1.21.22'; powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
  powershell -NoProfile -ExecutionPolicy Bypass -File .\install.ps1 [-Version <ver>] [-DryRun] [-NoStart]

Options (file mode; piped mode takes the version from ZEPHYR_VERSION):
  -Version <ver>, --version <ver>   Release version, e.g. 1.21.22 or v1.21.22 (default: latest release)
  -DryRun, --dry-run                Print version, asset and URLs only; download and install nothing
  -NoStart, --no-start              Install only; do not start the server in the foreground
  -Help, -h, --help                 Show this help

Requirements: Windows x64 (Arm64 Windows 11 runs the x64 build via emulation; 32-bit Windows is
not supported). Installs per-user with the release setup.exe into
%LOCALAPPDATA%\Zephyr-HiFi-Kit\server; the release ships no Windows service and no audio-edition
Windows server build.
'@
    }

    $i = 0
    while ($null -ne $ScriptArgs -and $i -lt $ScriptArgs.Count) {
        $arg = [string]$ScriptArgs[$i]
        if ($arg -eq '--version' -or $arg -eq '-Version') {
            if ($i + 1 -ge $ScriptArgs.Count) { Fail '-Version requires a version, e.g. 1.21.22' }
            $RequestedVersion = [string]$ScriptArgs[$i + 1]
            if ([string]::IsNullOrWhiteSpace($RequestedVersion)) { Fail '-Version requires a version, e.g. 1.21.22' }
            $i += 2
            continue
        }
        if ($arg -like '--version=*' -or $arg -like '-Version=*') {
            $RequestedVersion = $arg.Substring($arg.IndexOf('=') + 1)
            if ([string]::IsNullOrWhiteSpace($RequestedVersion)) { Fail '-Version requires a version, e.g. 1.21.22' }
            $i += 1
            continue
        }
        if ($arg -eq '--dry-run' -or $arg -eq '-DryRun') { $DryRun = $true; $i += 1; continue }
        if ($arg -eq '--no-start' -or $arg -eq '-NoStart') { $NoStart = $true; $i += 1; continue }
        if ($arg -eq '-h' -or $arg -eq '--help' -or $arg -eq '-Help') { Show-Usage; return }
        if ($arg -eq '--audio' -or $arg -eq '-Audio') {
            Fail 'the Windows release only ships the management edition; --audio is Linux-only'
        }
        Fail "unknown argument: $arg (use -Help for usage)"
    }

    if ([string]::IsNullOrWhiteSpace($RequestedVersion) -and $env:ZEPHYR_VERSION) {
        $RequestedVersion = $env:ZEPHYR_VERSION
    }

    $isWindowsOs = ($env:OS -eq 'Windows_NT')
    if (-not $isWindowsOs) {
        try { $isWindowsOs = ([Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT) } catch { }
    }
    if (-not $isWindowsOs) { Fail 'this script is for Windows only; on Linux use https://zephyr.hk/install.sh' }

    $arch = ''
    try {
        $arch = [string][System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture
    } catch { }
    if (-not $arch) {
        $pa = $env:PROCESSOR_ARCHITEW6432
        if (-not $pa) { $pa = $env:PROCESSOR_ARCHITECTURE }
        if ($pa) {
            switch ($pa.ToUpperInvariant()) {
                'AMD64' { $arch = 'X64' }
                'ARM64' { $arch = 'Arm64' }
                default { $arch = $pa }
            }
        }
    }
    switch ($arch) {
        'X64' { }
        'Amd64' { }
        'Arm64' {
            Write-Step 'warning: Arm64 Windows detected; installing the x64 build, which runs under Windows emulation'
        }
        default {
            Fail "unsupported architecture: $arch (Windows server builds are x64 only; 32-bit Windows is not supported)"
        }
    }

    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    } catch { }
    $ProgressPreference = 'SilentlyContinue'

    function Get-WebText([string]$Url) {
        $params = @{
            Uri = $Url
            Headers = @{ 'User-Agent' = 'zephyr-hifi-install'; 'Accept' = 'application/vnd.github+json' }
            MaximumRedirection = 10
            UseBasicParsing = $true
        }
        if ($PSVersionTable.PSVersion.Major -ge 6) { $params.Remove('UseBasicParsing') }
        $response = Invoke-WebRequest @params
        $text = $response.Content
        if ($text -is [byte[]]) { $text = [System.Text.Encoding]::UTF8.GetString($text) }
        return [string]$text
    }

    function Save-WebFile([string]$Url, [string]$Path) {
        $params = @{
            Uri = $Url
            OutFile = $Path
            Headers = @{ 'User-Agent' = 'zephyr-hifi-install' }
            MaximumRedirection = 10
            UseBasicParsing = $true
        }
        if ($PSVersionTable.PSVersion.Major -ge 6) { $params.Remove('UseBasicParsing') }
        Invoke-WebRequest @params
    }

    function Resolve-LatestTag {
        $release = (Get-WebText $ApiLatest) | ConvertFrom-Json
        if ($null -eq $release -or [string]::IsNullOrWhiteSpace([string]$release.tag_name)) { return '' }
        return [string]$release.tag_name
    }

    function Test-ValidVersion([string]$Value) {
        if ([string]::IsNullOrWhiteSpace($Value)) { return $false }
        if ($Value.Contains('..')) { return $false }
        return ($Value -match '^[A-Za-z0-9._-]+$')
    }

    if (-not [string]::IsNullOrWhiteSpace($RequestedVersion)) {
        $raw = $RequestedVersion.Trim()
        if ($raw.StartsWith('v') -or $raw.StartsWith('V')) { $raw = $raw.Substring(1) }
        if (-not (Test-ValidVersion $raw)) { Fail "invalid version: $RequestedVersion" }
        $Version = $raw
        $Tag = "v$Version"
    } else {
        $tag = ''
        try { $tag = Resolve-LatestTag } catch { $tag = '' }
        if (-not (Test-ValidVersion $tag)) {
            Fail 'could not resolve the latest release; set ZEPHYR_VERSION or pass -Version, e.g. 1.21.22'
        }
        $Version = $tag
        if ($Version.StartsWith('v') -or $Version.StartsWith('V')) { $Version = $Version.Substring(1) }
        if (-not (Test-ValidVersion $Version)) { Fail "invalid latest release tag: $tag" }
        $Tag = $tag
    }

    $Asset = "Zephyr-HiFi-Kit-server-$Version-windows-amd64-setup.exe"
    $AssetUrl = "$Releases/download/$Tag/$Asset"
    $SumsUrl = "$Releases/download/$Tag/SHA256SUMS"

    $LocalData = [Environment]::GetFolderPath('LocalApplicationData')
    if ([string]::IsNullOrWhiteSpace($LocalData)) { $LocalData = $env:LOCALAPPDATA }
    if ([string]::IsNullOrWhiteSpace($LocalData)) { Fail 'LOCALAPPDATA is unavailable' }
    $InstallDir = Join-Path $LocalData 'Zephyr-HiFi-Kit\server'
    $DataDir = Join-Path $LocalData 'Zephyr-HiFi-Kit\data'
    $ServerExe = Join-Path $InstallDir 'Zephyr-HiFi-Kit-server.exe'
    $StartScript = Join-Path $InstallDir 'start.ps1'

    if ($DryRun) {
        Write-Step "version: $Version (tag $Tag, Windows amd64)"
        Write-Step "asset: $Asset"
        Write-Step "download: $AssetUrl"
        Write-Step "checksums: $SumsUrl"
        Write-Step "install dir: $InstallDir"
        Write-Step 'dry run complete: nothing downloaded, nothing changed'
        return
    }

    $TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("zephyr-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $TempDir -Force | Out-Null
    try {
        $SumsPath = Join-Path $TempDir 'SHA256SUMS'
        $AssetPath = Join-Path $TempDir $Asset
        Write-Step "downloading $Asset ($Version)"
        try {
            Save-WebFile $SumsUrl $SumsPath
            Save-WebFile $AssetUrl $AssetPath
        } catch {
            Fail "download failed: $($_.Exception.Message)"
        }

        $Expected = ''
        foreach ($line in Get-Content -LiteralPath $SumsPath) {
            $m = [regex]::Match($line, '^\s*([0-9A-Fa-f]{64})\s+\*?(.+?)\s*$')
            if (-not $m.Success) { continue }
            $name = $m.Groups[2].Value
            if ($name.StartsWith('./')) { $name = $name.Substring(2) }
            if ($name -ieq $Asset) { $Expected = $m.Groups[1].Value.ToLowerInvariant(); break }
        }
        if (-not $Expected) { Fail "SHA256SUMS does not list $Asset" }
        $Actual = (Get-FileHash -LiteralPath $AssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($Actual -ne $Expected) { Fail "SHA256 mismatch for $Asset" }
        Write-Step "SHA256 verified: $Asset"

        try { Unblock-File -LiteralPath $AssetPath -ErrorAction SilentlyContinue } catch { }

        Write-Step 'running setup.exe (per-user, silent)'
        $setupArgs = @(
            '/VERYSILENT'
            '/SUPPRESSMSGBOXES'
            '/NORESTART'
            '/SP-'
            '/TASKS=autostart'
            "/DIR=`"$InstallDir`""
        )
        $proc = Start-Process -FilePath $AssetPath -ArgumentList $setupArgs -Wait -PassThru
        $code = $proc.ExitCode
        if ($code -ne 0 -and $code -ne 1641 -and $code -ne 3010) {
            Fail "setup.exe exited with code $code"
        }
        if (-not (Test-Path -LiteralPath $ServerExe -PathType Leaf)) { Fail "server executable missing after install: $ServerExe" }
        if (-not (Test-Path -LiteralPath $StartScript -PathType Leaf)) { Fail "start.ps1 missing after install: $StartScript" }
        Write-Step "installed to $InstallDir"
        Write-Step "data directory: $DataDir"
    } finally {
        Remove-Item -LiteralPath $TempDir -Recurse -Force -ErrorAction SilentlyContinue
    }

    if ($NoStart) {
        Write-Step 'start skipped (-NoStart)'
        Write-Step "start later: powershell -NoProfile -ExecutionPolicy Bypass -File `"$StartScript`""
        Write-Step "console: http://localhost:$DefaultPort/"
        return
    }

    Write-Step "starting server in the foreground (Ctrl+C to stop): http://localhost:$DefaultPort/"
    Write-Step 'autostart at sign-in was enabled by the installer; no Windows service is registered.'
    & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $StartScript
    if ($LASTEXITCODE -ne 0) { Fail "server exited with code $LASTEXITCODE" }
} -ScriptArgs @(if ($null -ne $args) { $args } else { @() })
