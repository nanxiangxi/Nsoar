# Nsoar 安装脚本（Windows / PowerShell）
#
# 用法:
#   powershell -c "irm https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.ps1 | iex"
#
# 环境变量:
#   NSOAR_VERSION   指定版本（默认取最新 release）
#   NSOAR_HOME      安装目录（默认 %USERPROFILE%\.nsoar）
$ErrorActionPreference = "Stop"

$repo = "nanxiangxi/Nsoar"
$version = $env:NSOAR_VERSION
if (-not $version) {
    $rel = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -Headers @{ "User-Agent" = "nsoar-install" }
    $version = $rel.tag_name.TrimStart("v")
}
if (-not $version) {
    throw "无法获取最新版本，请用 NSOAR_VERSION 指定版本"
}

$arch = [System.Runtime.InteropServices.RuntimeInformation]::ProcessArchitecture
$archName = switch ("$arch") {
    "X64"   { "amd64" }
    "Arm64" { "arm64" }
    default { throw "不支持的架构: $arch" }
}

$asset = "nsoar-v$version-windows-$archName.zip"
$url = "https://github.com/$repo/releases/download/v$version/$asset"
$homeDir = if ($env:NSOAR_HOME) { $env:NSOAR_HOME } else { Join-Path $env:USERPROFILE ".nsoar" } }

Write-Host "下载 $asset ..."
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("nsoar-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $zip = Join-Path $tmp $asset
    Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
    Write-Host "解压到 $homeDir ..."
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
    Write-Host "已把 $binDir 加入用户 PATH（新开终端生效）"
}

$nsoar = Join-Path $binDir "nsoar.exe"
if (Test-Path $nsoar) {
    & $nsoar version
}
Write-Host "Nsoar $version 安装完成: $homeDir"
