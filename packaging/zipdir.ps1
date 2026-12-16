param([string]$Src, [string]$Dst)
# Build a zip archive from directory Src at path Dst.
# Entry names use forward slashes so the archive extracts on any platform.
Add-Type -AssemblyName System.IO.Compression.FileSystem
if (Test-Path $Dst) { Remove-Item -Force $Dst }
$srcFull = (Resolve-Path $Src).Path.TrimEnd('\')
$zip = [System.IO.Compression.ZipFile]::Open($Dst, 'Create')
try {
    Get-ChildItem -Path $srcFull -Recurse -File | ForEach-Object {
        $rel = $_.FullName.Substring($srcFull.Length + 1).Replace('\', '/')
        [System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $_.FullName, $rel, 'Optimal') | Out-Null
    }
} finally {
    $zip.Dispose()
}
