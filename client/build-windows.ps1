# Build a standalone Windows GUI executable with embedded icons and manifest.
# See docs/client-windows-tray.md. Only remove resources created by this script.
# Keep this script ASCII for the default file decoder in Windows PowerShell 5.1.
param([string]$OutputDirectory = "bin/windows-amd64")

$ErrorActionPreference = 'Stop'
$clientRoot = $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($OutputDirectory)) { throw 'OutputDirectory must not be empty' }
$resourcePath = Join-Path $clientRoot 'agent/cmd/client/rsrc_windows_amd64.syso'
if (Test-Path -LiteralPath $resourcePath) { throw "Resource file already exists; refusing to overwrite: $resourcePath" }
$resourceCreated = $false
$previousEnvironment = @{}
foreach ($name in @('GOOS', 'GOARCH', 'CGO_ENABLED', 'GOCACHE')) { $previousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
Push-Location $clientRoot
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOCACHE = Join-Path $clientRoot '.cache/go-build'
    $outputPath = [IO.Path]::GetFullPath((Join-Path $clientRoot $OutputDirectory))
    New-Item -ItemType Directory -Force -Path $outputPath | Out-Null
    $resourceCreated = $true
    go run ./agent/tools/resources -out $resourcePath
    if ($LASTEXITCODE -ne 0) { throw 'Windows icon/manifest generation failed' }
    $executable = Join-Path $outputPath 'BiliHistoryTracker.exe'
    go build -trimpath -ldflags '-H=windowsgui -s -w' -o $executable ./agent/cmd/client
    if ($LASTEXITCODE -ne 0) { throw 'Windows desktop build failed' }
    go run ./agent/tools/resources -verify $executable
    if ($LASTEXITCODE -ne 0) { throw 'Windows GUI/architecture/resource/DLL verification failed' }
    Write-Output "Built: $executable"
    Get-FileHash -Algorithm SHA256 -LiteralPath $executable | Select-Object Hash, Path
}
finally {
    if ($resourceCreated -and (Test-Path -LiteralPath $resourcePath)) { Remove-Item -LiteralPath $resourcePath }
    Pop-Location
    foreach ($name in $previousEnvironment.Keys) { [Environment]::SetEnvironmentVariable($name, $previousEnvironment[$name], 'Process') }
}
