# Builds the Windows installer from this source. Needs Windows, Go and .NET.
# Usage: tools/windows/build-installer.ps1 -Out <file.msi> [-Version <number for a try>]
param([Parameter(Mandatory)][string]$Out, [string]$Version)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
Set-Location (Join-Path $PSScriptRoot '../..')
# Windows Installer has no letters in a version, so 0.27.0a is 0.27.0.
if (-not $Version) { $Version = (go run ./tools/version) -replace '[a-z]+$', '' }
$work = Join-Path ([IO.Path]::GetTempPath()) "church-show-sync-$([guid]::NewGuid())"
$payload = Join-Path $work 'payload'
New-Item -ItemType Directory $payload | Out-Null
try {
    $env:CGO_ENABLED = '0'; $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
    go build -trimpath -ldflags '-s -w' -o (Join-Path $payload 'suite-sync.exe') ./cmd/suite-sync
    go build -trimpath -ldflags '-s -w -H windowsgui' -o (Join-Path $payload 'Church Show Sync.exe') ./cmd/church-show-sync
    Copy-Item tools/windows/logo.ico $payload
    # WiX 5 is the last one without a yearly agreement. Move the two numbers on together.
    $wix = Join-Path $work 'wix'
    dotnet tool install wix --version 5.0.2 --tool-path $wix | Out-Host
    Push-Location $work
    foreach ($e in 'WixToolset.UI.wixext', 'WixToolset.Firewall.wixext') { & "$wix/wix.exe" extension add "$e/5.0.2" | Out-Host }
    Pop-Location
    $full = [IO.Path]::GetFullPath($Out, (Get-Location).Path)
    $source = Join-Path (Get-Location) 'tools/windows/installer.wxs'
    Push-Location $work
    & "$wix/wix.exe" build $source -arch x64 -ext WixToolset.UI.wixext -ext WixToolset.Firewall.wixext -d "Version=$Version" -d "Payload=$payload" -pdbtype none -o $full | Out-Host
    Pop-Location
    Write-Host "Built $full, version $Version"
} finally { Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue }
