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
    # WiX 5 is the last one without a yearly agreement. The sums are nuget.org's own, so nobody can
    # put something else in the installer.
    $packages = Join-Path $work 'packages'; New-Item -ItemType Directory $packages | Out-Null
    $sums = [ordered]@{
        'wix'                          = 'z+fu1deTcaV+TRCo4+6HrJ48Sdnj+yeQjjMStTI3GW7NxFEPaknYCdxrf0qEvgdXrjYdjLnkZKCsNSqTTOo2OA=='
        'wixtoolset.ui.wixext'         = 'XaZi5p36bpveznFL7yAaVQhf19/WYMMbkKo1qSI1dDlmF7fvzH/25dlTpEvRC6lQO6DkOudG/tNc9RZXXoPJ+A=='
        'wixtoolset.firewall.wixext'   = '9V2R+r92UTtoJuafsy7tqITadR5XqbfK1ZNiNDvcMzslPXnpHO3Te1FLpX/VzI39JKqrd4+LLOjmwSu3NcVKnA=='
        'wixtoolset.util.wixext'       = 'ykiHMz3z9Uly1KuipvHQhm4cNtbM6JgA353IayqrdTTLnHEgO6Uai9w2T/1IaXdgxjrQ6PjfEaiQ4kYMedN43w=='
    }
    $extensions = @()
    foreach ($name in $sums.Keys) {
        $file = Join-Path $packages "$name.5.0.2.nupkg"
        Invoke-WebRequest "https://api.nuget.org/v3-flatcontainer/$name/5.0.2/$name.5.0.2.nupkg" -OutFile $file
        $sum = [Convert]::ToBase64String([Security.Cryptography.SHA512]::HashData([IO.File]::ReadAllBytes($file)))
        if ($sum -ne $sums[$name]) { throw "$name isn't the package it should be: $sum" }
        if ($name -ne 'wix') {
            [IO.Compression.ZipFile]::ExtractToDirectory($file, (Join-Path $work $name))
            $dll = Get-ChildItem (Join-Path $work $name) -Recurse -Filter "$name.dll" | Select-Object -First 1
            if (-not $dll) { throw "there's no $name.dll in its package" }
            $extensions += '-ext', $dll.FullName
        }
    }
    $wix = Join-Path $work 'wix-tool'
    '<configuration><packageSources><clear /><add key="here" value="packages" /></packageSources></configuration>' | Set-Content (Join-Path $work 'nuget.config')
    dotnet tool install wix --version 5.0.2 --tool-path $wix --configfile (Join-Path $work 'nuget.config') | Out-Host
    $full = [IO.Path]::GetFullPath($Out, (Get-Location).Path)
    $source = Join-Path (Get-Location) 'tools/windows/installer.wxs'
    Push-Location $work
    & "$wix/wix.exe" build $source -arch x64 @extensions -d "Version=$Version" -d "Payload=$payload" -pdbtype none -o $full | Out-Host
    Pop-Location
    Write-Host "Built $full, version $Version"
} finally { Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue }
