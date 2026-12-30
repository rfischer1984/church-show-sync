# Checks a Church Show Sync that was installed on this Windows computer, and writes a report.
# It stops and starts that server, ends it once like a crash, and makes one backup. It changes no
# settings and touches nothing else. Run it in a PowerShell opened with Run as administrator.
$ErrorActionPreference = 'Stop'
$report = New-Object Collections.Generic.List[string]
$site = 'http://127.0.0.1:8099'
$data = Join-Path $env:ProgramData 'Church Show Sync'
$folder = Join-Path $env:ProgramFiles 'Church Show Sync'
$program = Join-Path $folder 'suite-sync.exe'
$service = 'ChurchShowSync'

function Add($line) { $report.Add($line); Write-Host $line }
function Private($text) {
    $text = $text -replace '[\w.+-]+@[\w.-]+', '(email)' -replace '([0-9A-Z]{4}-){2}[0-9A-Z]{4}', '(code)'
    $text = $text -replace '\b\d{1,3}(\.\d{1,3}){3}\b', '(address)'
    if ($env:COMPUTERNAME) { $text = $text -replace [regex]::Escape($env:COMPUTERNAME), '(computer)' }
    if ($env:USERNAME) { $text = $text -replace [regex]::Escape($env:USERNAME), '(person)' }
    $text
}
# Each check gives $true, or words that say what's wrong.
function Check($what, [scriptblock]$test) {
    try { $r = & $test } catch { $r = $_.Exception.Message }
    if ($r -is [bool] -and $r) { Add "PASS  $what" } else { Add "FAIL  $what : $(Private "$r")" }
}
function Health($seconds) {
    $until = (Get-Date).AddSeconds($seconds)
    do { try { return Invoke-RestMethod "$site/health" -TimeoutSec 3 } catch { Start-Sleep -Milliseconds 300 } } while ((Get-Date) -lt $until)
    $null
}
function Info { Get-CimInstance Win32_Service -Filter "Name='$service'" }

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Host 'Open PowerShell with Run as administrator, and run this again.' -ForegroundColor Yellow
    return
}
$windows = Get-CimInstance Win32_OperatingSystem
Add "Church Show Sync check, $(Get-Date -Format 'yyyy-MM-dd HH:mm')"
Add "$($windows.Caption) $($windows.Version), PowerShell $($PSVersionTable.PSVersion)"

Add ''; Add 'The server'
Check 'It answers' { $h = Health 10; if ($h) { $true } else { 'no answer on port 8099' } }
$h = Health 1; if ($h) { Add "      Version $($h.version)" }
Check 'The service runs, starts with Windows, and has its own account' {
    $s = Info
    if (-not $s) { 'the service is not there' }
    elseif ($s.State -eq 'Running' -and $s.StartMode -eq 'Auto' -and $s.StartName -eq "NT SERVICE\$service") { $true }
    else { "$($s.State), $($s.StartMode), $($s.StartName)" }
}
Check 'Windows starts it again after a crash or an error' {
    if ((sc.exe qfailure $service | Out-String) -notmatch '(?s)RESTART.*RESTART.*RESTART') { 'not after a crash' }
    elseif ((sc.exe qfailureflag $service | Out-String) -notmatch 'TRUE|WAHR|VRAI|1') { 'not after an error' } else { $true }
}
Check 'Windows gives it time when shutting down' {
    $t = (Get-ItemProperty "HKLM:\SYSTEM\CurrentControlSet\Services\$service").PreshutdownTimeout
    if ($t -eq 20000) { $true } else { "it's $t" }
}
$s = Info
if ($s -and $s.ProcessId) {
    $after = [int]((Get-Process -Id $s.ProcessId).StartTime - $windows.LastBootUpTime).TotalSeconds
    Add "      Windows started $($windows.LastBootUpTime.ToString('yyyy-MM-dd HH:mm')). The server started $after seconds after that."
}

Add ''; Add 'Who can open what'
Check 'Only the server and administrators can open the data folder' {
    $acl = Get-Acl $data
    $sid = [Security.Principal.SecurityIdentifier]
    $own = ([Security.Principal.NTAccount]"NT SERVICE\$service").Translate($sid).Value
    $ok = 'S-1-5-18', 'S-1-5-32-544', $own
    $others = @($acl.Access | ForEach-Object { $_.IdentityReference.Translate($sid).Value } | Where-Object { $ok -notcontains $_ })
    if (-not $acl.AreAccessRulesProtected) { 'it takes rights from ProgramData' }
    elseif ($others) { "also $($others -join ', ')" } else { $true }
}
Check 'The admin page opens only on this computer' {
    $on = @((Get-NetTCPConnection -State Listen -LocalPort 8099).LocalAddress | Sort-Object -Unique)
    if ("$on" -eq '127.0.0.1') { $true } else { "it listens on $on" }
}
Check 'The firewall lets in private and domain networks only' {
    $rules = @(Get-NetFirewallRule -DisplayName 'Church Show Sync, *')
    $wrong = @($rules | Where-Object { 'Private', 'Domain' -notcontains "$($_.Profile)" -or "$($_.Enabled)" -ne 'True' })
    if ($rules.Count -eq 2 -and -not $wrong) { $true } else { "$($rules.Count) rules, $($wrong.Count) wrong" }
}
$kinds = @(Get-NetConnectionProfile | ForEach-Object { "$($_.NetworkCategory)" })
Add "      This computer's networks are: $($kinds -join ', ')"
# The ones with a router are where other computers are. A public one keeps them out.
$routed = @(Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue | Select-Object -ExpandProperty InterfaceIndex -Unique)
$church = @(Get-NetConnectionProfile | Where-Object { $routed -contains $_.InterfaceIndex } | ForEach-Object { "$($_.NetworkCategory)" })
Add "      With a router: $($church -join ', ')"
if ($church -and -not ($church | Where-Object { $_ -ne 'Public' })) { Add '      NOTE  Windows keeps other computers out, because that network is Public. The admin page should say so too.' }

Add ''; Add 'Local Connections'
Check 'It listens on port 47811' { if (Get-NetTCPConnection -State Listen -LocalPort 47811 -ErrorAction SilentlyContinue) { $true } else { 'nothing listens there' } }
Check "It answers on this computer's network address" {
    $mine = @(Get-NetIPAddress -AddressFamily IPv4 | Where-Object { $_.IPAddress -match '^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)' -and $_.AddressState -eq 'Preferred' })
    if (-not $mine) { return 'this computer has no private network address' }
    $said = @()
    foreach ($a in $mine) {
        $ErrorActionPreference = 'Continue'
        $out = & curl.exe -sSk -m 8 "https://$($a.IPAddress):47811/v1/hello" 2>&1 | Out-String
        if ($LASTEXITCODE -eq 0 -and $out -match '"version"') { return $true }
        $said += $out.Trim()
    }
    $said -join '; '
}

Add ''; Add 'Setup and shortcut'
$setup = try { Invoke-RestMethod "$site/v1/setup" -TimeoutSec 5 } catch { $null }
$code = Test-Path (Join-Path $data 'setup-code.txt')
if ($setup -and $setup.needed) {
    Add '      No admin account has been made yet. Open Church Show Sync in the Start menu to make it.'
    Check 'The Setup Code file is there' { if ($code) { $true } else { 'it is missing' } }
} else {
    Check 'The Setup Code file is gone, because there is an account' { if ($code) { 'it is still there' } else { $true } }
}
Check 'The Start menu has the shortcut, and its program is there' {
    $links = Join-Path $env:ProgramData 'Microsoft\Windows\Start Menu\Programs\Church Show Sync.lnk'
    if (-not (Test-Path $links)) { 'no shortcut' } elseif (-not (Test-Path (Join-Path $folder 'Church Show Sync.exe'))) { 'no program' } else { $true }
}

Add ''; Add 'Working'
Check 'A backup from the command line' {
    $ErrorActionPreference = 'Continue'
    $out = & $program backup 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0 -and $out -match 'Saved') { $true } else { $out }
}
Check 'Stopping and starting' {
    $t = Get-Date; Stop-Service $service; $stop = ((Get-Date) - $t).TotalSeconds
    $t = Get-Date; Start-Service $service
    if (-not (Health 30)) { return 'it did not come back' }
    Add ('      Stopping took {0:n1} s, starting {1:n1} s' -f $stop, ((Get-Date) - $t).TotalSeconds); $true
}
Check 'It comes back by itself after a crash' {
    $was = (Info).ProcessId; Stop-Process -Id $was -Force; Start-Sleep 2
    if ((Health 30) -and (Info).ProcessId -ne $was) { $true } else { 'it did not come back in 30 seconds' }
}

Add ''; Add 'This computer'
Add "      Church Show is running: $([bool](Get-Process -Name 'Church Show', 'present' -ErrorAction SilentlyContinue))"
$sleep = powercfg /query SCHEME_CURRENT SUB_SLEEP STANDBYIDLE | Select-String '0x[0-9a-f]{8}' | Select-Object -First 5 | ForEach-Object { $_.Matches[0].Value }
if ($sleep.Count -ge 2) { $ac = [Convert]::ToInt32($sleep[-2], 16) / 60; Add "      Sleep when plugged in: $(if ($ac) { "after $ac minutes" } else { 'never' })" }

Add ''; Add 'Problems in the log'
$bad = @(Get-Content (Join-Path $data 'logs\server.log') -ErrorAction SilentlyContinue | Where-Object { $_ -match 'level=(WARN|ERROR)' } | Select-Object -Last 15)
if ($bad) { $bad | ForEach-Object { Add "      $(Private $_)" } } else { Add '      None' }
$crash = Get-Item (Join-Path $data 'logs\crash.log') -ErrorAction SilentlyContinue
if ($crash -and $crash.Length) { Add "      crash.log has $($crash.Length) bytes" }
$events = try { @(Get-WinEvent -FilterHashtable @{ LogName = 'Application'; ProviderName = 'Church Show Sync' } -MaxEvents 5 -ErrorAction Stop) } catch { @() }
foreach ($e in $events) { Add "      Event $($e.TimeCreated.ToString('MM-dd HH:mm')): $(Private $e.Message)" }

$failed = @($report | Where-Object { $_ -like 'FAIL*' }).Count
Add ''; Add "$(@($report | Where-Object { $_ -like 'PASS*' }).Count) passed, $failed failed"
$file = Join-Path ([Environment]::GetFolderPath('Desktop')) 'Church Show Sync check.txt'
try { $report | Set-Content $file -Encoding UTF8; Write-Host "`nThe report is on your desktop: $file" } catch { Write-Host "`nCouldn't save the report: $_" }
try { $report -join "`r`n" | Set-Clipboard; Write-Host 'It is also copied. Paste it to Claude.' } catch { }
