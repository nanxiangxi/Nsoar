# Nsoar install script (Windows / PowerShell)
#
# Usage:
#   powershell -c "irm https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.ps1 | iex"
#
# Environment variables:
#   NSOAR_VERSION   version to install (default: latest release)
#   NSOAR_HOME      install directory (default: %USERPROFILE%\.nsoar)
#
# This file is ASCII-only on purpose: Windows PowerShell 5.1 parses BOM-less
# script files as ANSI, so non-ASCII text here would break when run from disk.
$ErrorActionPreference = "Stop"

$repo = "nanxiangxi/Nsoar"
$version = $env:NSOAR_VERSION
if (-not $version) {
    try {
        $rel = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -Headers @{ "User-Agent" = "nsoar-install" }
        $version = $rel.tag_name.TrimStart("v")
    } catch {
        $version = $null
    }
}
if (-not $version) {
    # The anonymous GitHub API is rate limited on shared IPs; fall back to the
    # /releases/latest redirect, which does not use the API.
    try {
        $req = [System.Net.HttpWebRequest]::Create("https://github.com/$repo/releases/latest")
        $req.AllowAutoRedirect = $false
        $req.UserAgent = "nsoar-install"
        $req.Timeout = 30000
        $resp = $req.GetResponse()
        try { $loc = $resp.Headers["Location"] } finally { $resp.Close() }
        if ($loc -match '/tag/([^/?#]+)') { $version = $Matches[1].TrimStart("v") }
    } catch {
        $version = $null
    }
}
if (-not $version) {
    throw "Could not resolve the latest version; set NSOAR_VERSION explicitly."
}

$arch = [System.Runtime.InteropServices.RuntimeInformation]::ProcessArchitecture
$archName = switch ("$arch") {
    "X64"   { "amd64" }
    "Arm64" { "arm64" }
    default { throw "Unsupported architecture: $arch" }
}

$asset = "nsoar-v$version-windows-$archName.zip"
$url = "https://github.com/$repo/releases/download/v$version/$asset"
$homeDir = if ($env:NSOAR_HOME) { $env:NSOAR_HOME } else { Join-Path $env:USERPROFILE ".nsoar" }

Write-Host "Downloading $asset ..."
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("nsoar-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $zip = Join-Path $tmp $asset
    Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
    Write-Host "Extracting to $homeDir ..."
    New-Item -ItemType Directory -Path $homeDir -Force | Out-Null
    Expand-Archive -Path $zip -DestinationPath $homeDir -Force
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}

$binDir = Join-Path $homeDir "bin"
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (($userPath -split ";") -notcontains $binDir) {
    $newPath = if ($userPath) { $userPath.TrimEnd(";") + ";" + $binDir } else { $binDir }
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    Write-Host "Added $binDir to the user PATH (open a new terminal to pick it up)."
}

$nsoar = Join-Path $binDir "nsoar.exe"

function Test-NsoarToolchain {
    param([string]$exe)
    # native stderr + $ErrorActionPreference=Stop would turn a failed verify
    # into a terminating error; flip to Continue for this call only.
    $old = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        & $exe toolchain verify *> $null
        return ($LASTEXITCODE -eq 0)
    } finally {
        $ErrorActionPreference = $old
    }
}

$toolchainOk = $false
if (Test-Path $nsoar) {
    & $nsoar version
    $toolchainOk = Test-NsoarToolchain $nsoar
}

function Find-LlvmMingwRoot {
    # winget's portable zip is extracted under Packages\; find the dir whose
    # bin\clang.exe exists and return its root (the toolchain root).
    $base = Join-Path $env:LOCALAPPDATA "Microsoft\WinGet\Packages"
    if (-not (Test-Path $base)) { return $null }
    foreach ($d in (Get-ChildItem -Path $base -Directory -Filter "MartinStorsjo.LLVM-MinGW.UCRT*" -ErrorAction SilentlyContinue)) {
        $clang = Get-ChildItem -Path $d.FullName -Recurse -Filter "clang.exe" -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($clang) { return $clang.Directory.Parent.FullName }
    }
    return $null
}

if (-not $toolchainOk) {
    # No usable LLVM yet: try to install llvm-mingw via winget (self-contained,
    # no Visual Studio needed). If a suitable toolchain already exists above,
    # this branch is skipped and nothing is installed again.
    $root = Find-LlvmMingwRoot
    if (-not $root -and (Get-Command winget -ErrorAction SilentlyContinue)) {
        Write-Host "No usable LLVM toolchain found; installing llvm-mingw via winget ..."
        $old = $ErrorActionPreference
        $ErrorActionPreference = "Continue"
        try {
            & winget install --id MartinStorsjo.LLVM-MinGW.UCRT --exact --silent --accept-package-agreements --accept-source-agreements *> $null
        } catch { } finally {
            $ErrorActionPreference = $old
        }
        $root = Find-LlvmMingwRoot
    }
    if ($root) {
        [Environment]::SetEnvironmentVariable("NSOAR_TOOLCHAIN", $root, "User")
        $env:NSOAR_TOOLCHAIN = $root
        $toolchainOk = Test-NsoarToolchain $nsoar
        if ($toolchainOk) {
            Write-Host "LLVM toolchain ready: $root"
        }
    }
}
if (-not $toolchainOk) {
    Write-Host "Note: no usable LLVM toolchain (clang / lld / llvm-ar) was found."
    Write-Host "      Compiling user programs needs LLVM:"
    Write-Host "        - install an LLVM release (https://github.com/llvm/llvm-project/releases) and the VS Build Tools;"
    Write-Host "        - or use llvm-mingw and point the NSOAR_TOOLCHAIN env var at its root;"
    Write-Host "        - or run: nsoar toolchain bundle --from <LLVM root>  (copies to <install root>\llvm\)"
    Write-Host "      Run 'nsoar doctor' after installing LLVM to re-check the setup."
}
Write-Host "Nsoar $version installed: $homeDir"
